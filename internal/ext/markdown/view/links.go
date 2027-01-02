package view

import (
	"path"
	"strings"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
	"github.com/egoist/mygo/ui"
)

// fragLink 记录单个已排版片段中可交互链接的可见文本字节区间与源码区间（仅含链接的片段分配）。
type fragLink struct {
	textStart int
	textEnd   int
	docStart  int
	docEnd    int
	target    string
	anchor    string
	wiki      bool
	embed     bool
}

// fmLinkHitArea 记录文档顶部只读 Frontmatter 属性区中的可单击链接热区。
type fmLinkHitArea struct {
	rect   ui.Rect
	target string
	anchor string
	wiki   bool
}

type linkTarget struct {
	target string
	anchor string
	wiki   bool
	embed  bool
}

func resolveInlineLink(env *layoutEnv, target, anchor string, wiki, embed bool) (index.ResolveResult, bool) {
	if env == nil || env.ctrl == nil || env.ctrl.Index() == nil {
		return index.ResolveResult{}, false
	}
	idx := env.ctrl.Index()
	// 首次全量磁盘索引尚未就绪前不下断链结论，防止冷启动瞬间误闪虚线（对齐 Winc links.rs）。
	if !idx.DiskReady() {
		return index.ResolveResult{}, false
	}
	return idx.ResolveLink(env.docPath, ext.ExtractedLink{
		Target: target,
		Anchor: anchor,
		Wiki:   wiki,
		Embed:  embed,
	}), true
}

func splitLinkDestAndAnchor(dest string) (target, anchor string) {
	if ext.IsExternalURL(dest) {
		return dest, ""
	}
	before, after, ok := strings.Cut(dest, "#")
	if !ok {
		return dest, ""
	}
	return before, after
}

// hitTestFrontmatterLink 检查视口坐标是否命中顶部只读 Frontmatter 属性区中的链接。
func (st *editorSession) hitTestFrontmatterLink(vx, vy float32) (linkTarget, bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return linkTarget{}, false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, fl := range ent.block.fmLinks {
			r := fl.rect
			r.Y += ent.y
			if vx >= r.X && vx <= r.X+r.W && docY >= r.Y && docY <= r.Y+r.H {
				return linkTarget{
					target: fl.target,
					anchor: fl.anchor,
					wiki:   fl.wiki,
				}, true
			}
		}
	}
	return linkTarget{}, false
}

// hitTestBodyLink 检查视口坐标是否命中正文或表格中的行内链接/双链。
func (st *editorSession) hitTestBodyLink(vx, vy float32) (linkTarget, bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return linkTarget{}, false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		blk := ent.block
		for fi := range blk.frags {
			fr := &blk.frags[fi]
			if len(fr.links) == 0 || fr.layout == nil {
				continue
			}
			localX := vx
			if sc, inSc := blk.scrollerForFrag(fi); inSc {
				if vx < sc.viewRect.X || vx > sc.viewRect.X+sc.viewRect.W {
					continue
				}
				localX += st.tableScrollOffset(sc)
			}
			topY := ent.y + fr.y
			if docY < topY || docY > topY+fr.h || localX < fr.x || localX > fr.x+fr.w {
				continue
			}
			relX := localX - fr.x
			relY := docY - topY
			for _, lk := range fr.links {
				r0 := byteToRuneIndex(fr.text, lk.textStart)
				r1 := byteToRuneIndex(fr.text, lk.textEnd)
				if r1 <= r0 {
					continue
				}
				for _, rc := range fr.layout.Selection(r0, r1) {
					if relX >= rc.X && relX <= rc.X+rc.W && relY >= rc.Y && relY <= rc.Y+rc.H {
						return linkTarget{
							target: lk.target,
							anchor: lk.anchor,
							wiki:   lk.wiki,
							embed:  lk.embed,
						}, true
					}
				}
			}
		}
	}
	return linkTarget{}, false
}

// linkAtCaret 查找当前光标所在位置是否落于某条正文或 Frontmatter 链接内部（供 ⌘↩ 键盘跳转使用）。
func (st *editorSession) linkAtCaret() (linkTarget, bool) {
	if st.buf == nil || !st.sel.Empty() {
		return linkTarget{}, false
	}
	caret := st.sel.Head
	// 优先基于已排版片段的精准链接表命中（所见即所得与活动 Reveal 态均可直接定位）。
	for _, ent := range st.laid {
		if caret < ent.block.docStart || caret > ent.block.docEnd {
			continue
		}
		for fi := range ent.block.frags {
			fr := &ent.block.frags[fi]
			if caret < fr.docStart || caret > fr.docEnd {
				continue
			}
			for _, lk := range fr.links {
				if caret >= lk.docStart && caret <= lk.docEnd {
					return linkTarget{
						target: lk.target,
						anchor: lk.anchor,
						wiki:   lk.wiki,
						embed:  lk.embed,
					}, true
				}
			}
		}
	}
	// 兜底：仅扫描当前单行（避免大文档全量 ExtractMarkdown），必要时再查已索引文档的链接表（覆盖引用式链接）。
	src := st.snapText()
	ls, le := lineBoundsAtByte(src, caret)
	relCaret := caret - ls
	if doc := markdown.ExtractMarkdown(src[ls:le], st.docPath); len(doc.Links) > 0 {
		for _, lk := range doc.Links {
			if relCaret >= lk.Start && relCaret <= lk.End {
				return linkTarget{
					target: lk.Target,
					anchor: lk.Anchor,
					wiki:   lk.Wiki,
					embed:  lk.Embed,
				}, true
			}
		}
	}
	if st.ctrl != nil && st.ctrl.Index() != nil {
		if doc, ok := st.ctrl.Index().Doc(st.docPath); ok {
			for _, lk := range doc.Links {
				if caret >= lk.Start && caret <= lk.End {
					return linkTarget{
						target: lk.Target,
						anchor: lk.Anchor,
						wiki:   lk.Wiki,
						embed:  lk.Embed,
					}, true
				}
			}
		}
	}
	return linkTarget{}, false
}

// activateLink 执行链接跳转：外链经协议白名单校验后交由系统浏览器、同文档锚点平滑滚入、
// 已有站内文档直接打开（锚点缺失轻提示）、未解析 Wiki 笔记走 Vault 独占建档。
func (b *editorBinding) activateLink(lk linkTarget) bool {
	st := b.st
	if st == nil || st.ctrl == nil {
		return false
	}
	idx := st.ctrl.Index()
	var res index.ResolveResult
	if idx != nil {
		res = idx.ResolveLink(st.docPath, ext.ExtractedLink{
			Target: lk.target,
			Anchor: lk.anchor,
			Wiki:   lk.wiki,
			Embed:  lk.embed,
		})
	} else if ext.IsExternalURL(lk.target) {
		res.IsExternal = true
	}

	switch {
	case res.IsExternal:
		if !ui.SafeToOpen(lk.target) {
			b.notifyLinkMessage("已阻止打开不受支持的外部链接协议")
			return true
		}
		if b.ctx != nil {
			b.ctx.OpenURL(lk.target)
		}
		return true

	case res.SameDoc && res.Anchor != "":
		if off, ok := st.findLocalHeadingOffset(res.Anchor); ok {
			st.sel = text.Caret(off)
			st.active = true
			st.laidValid = false
			b.ensureLayoutNow(false)
			st.scrollCaretToBand(0.22)
			b.repaint()
		} else {
			b.notifyLinkMessage("未找到标题：" + res.Anchor)
		}
		return true

	case res.Exists && res.TargetPath != "":
		if res.Anchor != "" && idx != nil {
			if _, hasDoc := idx.Doc(res.TargetPath); hasDoc || idx.DiskReady() {
				if _, ok := index.MatchHeadingOffset(idx.Headings(res.TargetPath), res.Anchor); !ok {
					b.notifyLinkMessage("已打开文档，但未找到标题：" + res.Anchor)
				}
			}
		}
		b.proj.proj.JumpToDoc(st.paneID, res.TargetPath, 0, res.Anchor, "")
		return true

	case res.UnresolvedWiki && !lk.embed:
		if st.locked {
			return false
		}
		if idx != nil && !idx.DiskReady() {
			b.notifyLinkMessage("索引构建中，请稍候")
			return true
		}
		createPath, err := index.ResolveWikiCreatePath(st.docPath, lk.target)
		if err != nil {
			b.notifyLinkMessage("链接路径无效，无法创建笔记")
			return true
		}
		stem := strings.TrimSuffix(path.Base(createPath), path.Ext(createPath))
		initial := "# " + stem + "\n\n"
		st.ctrl.Dispatch(app.CreateDocCmd{
			PaneID:       st.paneID,
			DocPath:      createPath,
			Initial:      initial,
			OpenIfExists: true,
		})
		return true

	case res.BrokenLocal:
		b.notifyLinkMessage("目标文件不存在：" + lk.target)
		return true
	}
	return false
}

func (b *editorBinding) notifyLinkMessage(msg string) {
	if b.ctx != nil && msg != "" {
		b.ctx.Toast(msg)
	}
}

func (st *editorSession) findLocalHeadingOffset(anchor string) (int, bool) {
	if st.ctrl != nil && st.ctrl.Index() != nil {
		if off, ok := index.MatchHeadingOffset(st.ctrl.Index().Headings(st.docPath), anchor); ok {
			return st.buf.SnapToRuneBoundary(min(max(off, 0), st.buf.Len()), false), true
		}
	}
	if st.doc != nil {
		wantSlug := index.NormalizeHeadingSlug(anchor)
		for _, blk := range st.doc.Blocks {
			if blk.Kind != markdown.BlockHeading {
				continue
			}
			txt := strings.TrimSpace(blk.Inline.Text)
			if strings.EqualFold(txt, anchor) || (wantSlug != "" && index.NormalizeHeadingSlug(txt) == wantSlug) {
				return st.buf.SnapToRuneBoundary(min(max(blk.Start, 0), st.buf.Len()), false), true
			}
		}
	}
	return 0, false
}
