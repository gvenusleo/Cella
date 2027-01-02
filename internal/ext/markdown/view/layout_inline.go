package view

import (
	"cmp"
	"net/url"
	"strings"

	"cella/internal/core/ext"
	"cella/internal/ext/markdown"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// buildProseFragment 将段落/标题叶子转换为预整形片段；活动或组字态执行主线程同步局部 Reveal。
func buildProseFragment(
	env *layoutEnv,
	start, end int,
	kind markdown.LeafKind,
	base markdown.Inline,
	baseSt s.Attr,
	fontSize, lineH float32,
	defCol s.Color,
	x, y, width float32,
) (laidFragment, []laidShape) {
	in := base
	isActive := env.active && env.caret >= start && env.caret <= end
	hasComp := env.composing && env.replaceStart <= end && env.replaceEnd >= start

	var gapFlag bool
	var gapOrigS, gapOrigE, gapPreS, gapPreE int
	if isActive || hasComp {
		in, gapFlag, gapOrigS, gapOrigE, gapPreS, gapPreE = revealLeafWithPreedit(env, start, end, kind)
	}

	spans, fragLinks := inlineToSpans(env, in, start, fontSize, defCol)
	imgObjs := prepareInlineImageObjects(env, in, spans, width, false)
	l := env.shaper(spans, baseSt, width)
	imgBoxes := buildInlineImageShapes(env, in, l, imgObjs, x, y)

	return laidFragment{
		x:              x,
		y:              y,
		w:              width,
		h:              max(lineH, l.Height),
		lineHeight:     lineH,
		layout:         l,
		spans:          spans,
		text:           in.Text,
		srcMap:         in.Map,
		docStart:       start,
		docEnd:         end,
		defColor:       defCol,
		links:          fragLinks,
		hasReplacedGap: gapFlag,
		gapOrigStart:   gapOrigS,
		gapOrigEnd:     gapOrigE,
		gapPreeditS:    gapPreS,
		gapPreeditE:    gapPreE,
	}, imgBoxes
}

// revealLeafWithPreedit 处理活动正文块的同步局部 Reveal，含替换选区期间的虚拟组字剥离。
func revealLeafWithPreedit(env *layoutEnv, start, end int, kind markdown.LeafKind) (markdown.Inline, bool, int, int, int, int) {
	if !env.composing || env.replaceStart >= env.replaceEnd {
		preedit := ""
		if env.composing && env.replaceStart >= start && env.replaceStart <= end {
			preedit = env.preedit
		}
		in := markdown.RevealProse(env.src, markdown.LeafRange{Kind: kind, Start: start, End: end}, markdown.RevealOptions{
			Caret:    env.caret,
			Preedit:  preedit,
			LinkDefs: env.linkDefs,
			Active:   env.active || preedit != "",
		})
		preS, preE := findPreeditByteRange(in)
		return in, false, 0, 0, preS, preE
	}

	// 替换选区组字态：在叶内虚拟移除被替换的原选区，原地插入 preedit，不触动底层 Buffer。
	ovS := max(start, env.replaceStart)
	ovE := min(end, env.replaceEnd)
	if ovS >= ovE {
		in := markdown.RevealProse(env.src, markdown.LeafRange{Kind: kind, Start: start, End: end}, markdown.RevealOptions{
			Caret:    env.caret,
			LinkDefs: env.linkDefs,
			Active:   env.active,
		})
		return in, false, 0, 0, 0, 0
	}
	virtualLeaf := safeSliceView(env.src, start, ovS) + safeSliceView(env.src, ovE, end)
	preedit := ""
	if env.replaceStart >= start && env.replaceStart <= end {
		preedit = env.preedit
	}
	in := markdown.RevealProse(virtualLeaf, markdown.LeafRange{Kind: kind, Start: 0, End: len(virtualLeaf)}, markdown.RevealOptions{
		Caret:    ovS - start,
		Preedit:  preedit,
		LinkDefs: env.linkDefs,
		Active:   true,
	})
	// 将 virtualLeaf 的块内 SourceMap 映射回原始 leaf 偏移（跳过 [ovS, ovE)）。
	preS, preE := findPreeditByteRange(in)
	removedLen := uint32(ovE - ovS)
	relCut := uint32(ovS - start)
	if preE > preS {
		for i := range in.Map {
			if int(in.Map[i].Text) >= preE && in.Map[i].Source >= relCut {
				in.Map[i].Source += removedLen
			}
		}
	} else {
		shifted := make(markdown.SourceMap, 0, len(in.Map)+1)
		for _, a := range in.Map {
			switch {
			case a.Source >= relCut:
				a.Source += removedLen
				shifted = append(shifted, a)
			case a.Len > 0 && a.Source+a.Len > relCut:
				leftLen := relCut - a.Source
				shifted = append(shifted, markdown.Anchor{Text: a.Text, Source: a.Source, Len: leftLen})
				shifted = append(shifted, markdown.Anchor{Text: a.Text + leftLen, Source: relCut + removedLen, Len: a.Len - leftLen})
			default:
				shifted = append(shifted, a)
			}
		}
		in.Map = shifted
	}
	return in, true, ovS, ovE, preS, preE
}

func findPreeditByteRange(in markdown.Inline) (int, int) {
	for _, r := range in.Runs {
		if r.Style&markdown.StylePreedit != 0 {
			return r.Start, r.End
		}
	}
	return 0, 0
}

// buildMonoLineFragment 构建代码块、Frontmatter、HTML 与纯源码视图单行片段（内联支持 IME 组字）。
func buildMonoLineFragment(
	env *layoutEnv,
	lineStart, lineEnd, contentOff int,
	rawLine string,
	baseSt s.Attr,
	defCol s.Color,
	x, y, width, lineH float32,
	isFence bool,
) laidFragment {
	prefixLen := max(0, contentOff-lineStart)
	var (
		txt        = rawLine
		spans      []ui.Span
		sm         markdown.SourceMap
		gapFlag    bool
		gapOrigS   int
		gapOrigE   int
		gapPreS    int
		gapPreE    int
		hasPreedit bool
	)

	if env.composing && env.replaceStart <= lineEnd && env.replaceEnd >= lineStart {
		ovS := max(contentOff, env.replaceStart)
		ovE := min(lineEnd, env.replaceEnd)
		relS := max(0, min(ovS-contentOff, len(rawLine)))
		relE := max(relS, min(ovE-contentOff, len(rawLine)))
		pre := ""
		if env.replaceStart >= lineStart && env.replaceStart <= lineEnd {
			pre = env.preedit
			hasPreedit = true
		}
		var b strings.Builder
		b.WriteString(rawLine[:relS])
		if relS > 0 {
			spans = append(spans, ui.Span{Text: rawLine[:relS], Style: s.TextColor(defCol)})
			sm.Push(0, uint32(prefixLen), uint32(relS))
		}
		gapPreS = b.Len()
		if pre != "" {
			b.WriteString(pre)
			spans = append(spans, ui.Span{
				Text: pre,
				Style: s.Of(
					s.TextColor(env.pal.Text),
					s.Underline(true),
					s.DecorationColor(env.pal.Accent),
				),
			})
			sm.Push(uint32(gapPreS), uint32(prefixLen+relS), 0)
		}
		gapPreE = b.Len()
		if relE < len(rawLine) {
			tail := rawLine[relE:]
			tStart := b.Len()
			b.WriteString(tail)
			spans = append(spans, ui.Span{Text: tail, Style: s.TextColor(defCol)})
			sm.Push(uint32(tStart), uint32(prefixLen+relE), uint32(len(tail)))
		}
		if len(sm) == 0 {
			sm.Push(0, uint32(prefixLen), 0)
		}
		txt = b.String()
		if ovS < ovE {
			gapFlag = true
			gapOrigS = ovS
			gapOrigE = ovE
		}
	} else {
		if rawLine != "" {
			spans = []ui.Span{{Text: rawLine, Style: s.TextColor(defCol)}}
		}
		sm.Push(0, uint32(prefixLen), uint32(len(rawLine)))
	}

	l := env.shaper(spans, baseSt, width)
	return laidFragment{
		x:              x,
		y:              y,
		w:              width,
		h:              max(lineH, l.Height),
		lineHeight:     lineH,
		layout:         l,
		spans:          spans,
		text:           txt,
		srcMap:         sm,
		docStart:       lineStart,
		docEnd:         lineEnd,
		defColor:       defCol,
		isFence:        isFence,
		isPreedit:      hasPreedit,
		hasReplacedGap: gapFlag,
		gapOrigStart:   gapOrigS,
		gapOrigEnd:     gapOrigE,
		gapPreeditS:    gapPreS,
		gapPreeditE:    gapPreE,
	}
}

// inlineToSpans 将 markdown.Inline 转换为只含常量 style.Attr 的 []ui.Span（严格遵守 MyGo 1.0 规范与 Winc 视觉层次），
// 同时收集可交互链接片段并按索引解析状态为未解析双链与损坏本地链接挂载 DottedUnderline。
func inlineToSpans(env *layoutEnv, in markdown.Inline, docStart int, baseSize float32, defCol s.Color) ([]ui.Span, []fragLink) {
	if len(in.Runs) == 0 {
		if in.Text == "" {
			return nil, nil
		}
		return []ui.Span{{Text: in.Text, Style: s.TextColor(defCol)}}, nil
	}
	pal := env.pal
	mono := cmp.Or(env.monoFont, "monospace")
	codeSize := max(12, baseSize*0.85)

	spans := make([]ui.Span, 0, len(in.Runs))
	var fragLinks []fragLink
	for _, run := range in.Runs {
		if run.Start >= run.End || run.End > len(in.Text) {
			continue
		}
		seg := in.Text[run.Start:run.End]
		st := run.Style
		var attrs []s.Attr

		// 对齐 Winc：语法记号采用比例字体 + TextMuted；已解析链接常态无下划线，未解析双链与断链挂独立虚线下划线。
		switch {
		case st&markdown.StyleSyntax != 0:
			attrs = append(attrs, s.TextColor(pal.TextMuted))
		case st&(markdown.StyleLink|markdown.StyleWikiLink|markdown.StyleEmbed) != 0 && !run.Object:
			isWiki := st&(markdown.StyleWikiLink|markdown.StyleEmbed) != 0
			isEmbed := st&markdown.StyleEmbed != 0
			target, anchor := run.Target, run.Anchor
			if !isWiki {
				target, anchor = splitLinkDestAndAnchor(run.Dest)
				if !ext.IsExternalURL(target) {
					if decoded, err := url.PathUnescape(target); err == nil {
						target = decoded
					}
				}
			}
			res, resolved := resolveInlineLink(env, target, anchor, isWiki, isEmbed)
			switch {
			case resolved && res.UnresolvedWiki:
				attrs = append(attrs,
					s.TextColor(pal.LinkUnresolved),
					s.DottedUnderline(true),
					s.DecorationColor(pal.LinkUnresolved.Alpha(0.65)),
				)
			case resolved && res.BrokenLocal:
				attrs = append(attrs,
					s.TextColor(pal.LinkBroken),
					s.DottedUnderline(true),
					s.DecorationColor(pal.LinkBroken.Alpha(0.70)),
				)
			default:
				attrs = append(attrs, s.TextColor(pal.Accent))
			}

			// 记录片段链接区间（合并同一链接的相邻样式 Run，支撑 ⌘+单击 与 ⌘↩ 跳转）。
			linkDocS := docStart + in.Map.SourceAt(run.Start)
			linkDocE := docStart + in.Map.SourceEndAt(run.End)
			if linkDocE < linkDocS {
				linkDocE = linkDocS
			}
			if n := len(fragLinks); n > 0 && fragLinks[n-1].textEnd == run.Start &&
				fragLinks[n-1].target == target && fragLinks[n-1].anchor == anchor && fragLinks[n-1].wiki == isWiki {
				fragLinks[n-1].textEnd = run.End
				fragLinks[n-1].docEnd = max(fragLinks[n-1].docEnd, linkDocE)
			} else {
				fragLinks = append(fragLinks, fragLink{
					textStart: run.Start,
					textEnd:   run.End,
					docStart:  linkDocS,
					docEnd:    linkDocE,
					target:    target,
					anchor:    anchor,
					wiki:      isWiki,
					embed:     isEmbed,
				})
			}
		case st&markdown.StyleFootnoteRef != 0:
			attrs = append(attrs, s.TextColor(pal.Accent))
		default:
			attrs = append(attrs, s.TextColor(defCol))
		}

		if st&markdown.StyleStrong != 0 {
			attrs = append(attrs, s.FontWeight(s.Semibold))
		}
		if st&markdown.StyleEmphasis != 0 {
			attrs = append(attrs, s.Italic(true))
		}
		if st&markdown.StyleStrike != 0 {
			attrs = append(attrs, s.Strikethrough(true))
		}
		if st&markdown.StylePreedit != 0 {
			attrs = append(attrs, s.Underline(true), s.DecorationColor(pal.Accent))
		}
		if st&markdown.StyleSup != 0 {
			attrs = append(attrs, s.FontSize(max(10, baseSize*0.72)), s.BaselineShift(baseSize*0.26))
		}
		if st&(markdown.StyleCode|markdown.StyleMath) != 0 {
			attrs = append(attrs,
				s.Font(mono),
				s.FontSize(codeSize),
				s.Background(pal.CodeInlineBg),
				s.Radius(4),
				s.Padding(1, 4, 1, 4),
			)
		}

		sp := ui.Span{
			Text:  seg,
			Style: s.Of(attrs...),
			Box:   run.Box,
		}
		spans = append(spans, sp)
	}
	return spans, fragLinks
}

func safeSliceView(src string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(src) {
		end = len(src)
	}
	if start >= end {
		return ""
	}
	return src[start:end]
}

// resolvedImgObj 记录单个行内 U+FFFC 图片对象在排版阶段的只读查询结果与收敛尺寸。
type resolvedImgObj struct {
	run    markdown.Run
	lookup imageLookup
	boxW   float32
	boxH   float32
}

// prepareInlineImageObjects 以纯只读方式查询行内图片逻辑尺寸并回填到 spans（供正文段落与表格单元格共用）。
func prepareInlineImageObjects(env *layoutEnv, in markdown.Inline, spans []ui.Span, maxW float32, compact bool) []resolvedImgObj {
	if len(in.Runs) == 0 || len(spans) == 0 {
		return nil
	}
	var imgObjs []resolvedImgObj
	spanIdx := 0
	for _, r := range in.Runs {
		if r.Start >= r.End || r.End > len(in.Text) {
			continue
		}
		if r.Object && spanIdx < len(spans) {
			var lk imageLookup
			if env.images != nil {
				lk = env.images.peekLayout(env.docPath, r.Dest)
			} else {
				lk = imageLookup{state: imageFailed, relPath: r.Dest, errReason: "图片加载不可用"}
			}
			var boxW, boxH float32
			switch {
			case lk.dispW > 0 && lk.dispH > 0:
				boxW, boxH = fitImageBox(lk.dispW, lk.dispH, maxW)
			case lk.state == imageLoading:
				if compact {
					boxW = min(maxW, 180)
					boxH = min(imageSlotH, max(44, boxW*0.6))
				} else {
					boxW, boxH = min(maxW, 320), imageSlotH
				}
			default:
				if compact {
					boxW, boxH = min(maxW, 200), 44
				} else {
					boxW, boxH = min(maxW, 360), 56
				}
			}
			spans[spanIdx].ObjectWidth = boxW
			spans[spanIdx].ObjectHeight = boxH
			imgObjs = append(imgObjs, resolvedImgObj{
				run:    r,
				lookup: lk,
				boxW:   boxW,
				boxH:   boxH,
			})
		}
		spanIdx++
	}
	return imgObjs
}

// buildInlineImageShapes 根据预整形布局字形基线坐标生成图片绘制形状（仅携带 relPath，不强持有位图指针）。
func buildInlineImageShapes(env *layoutEnv, in markdown.Inline, l *ui.TextLayout, imgObjs []resolvedImgObj, x, y float32) []laidShape {
	if len(imgObjs) == 0 {
		return nil
	}
	imgBoxes := make([]laidShape, 0, len(imgObjs))
	for _, obj := range imgObjs {
		rIdx := byteToRuneIndex(in.Text, obj.run.Start)
		rect := findObjectGlyphRect(l, rIdx, x, y, obj.boxW, obj.boxH)
		alt := strings.TrimSpace(obj.run.AltText)
		if alt == "" {
			alt = cmp.Or(obj.lookup.relPath, strings.TrimSpace(obj.run.Dest), "图片")
		}
		sub := obj.lookup.relPath
		if obj.lookup.errReason != "" {
			if sub != "" {
				sub = sub + " · " + obj.lookup.errReason
			} else {
				sub = obj.lookup.errReason
			}
		}
		imgBoxes = append(imgBoxes, laidShape{
			kind:       shapeImageBox,
			rect:       rect,
			radius:     imageCornerRadius,
			color:      env.pal.GroupBg,
			color2:     env.pal.Border,
			label:      alt,
			subLabel:   sub,
			relPath:    obj.lookup.relPath,
			imgState:   obj.lookup.state,
			imgMetaGen: obj.lookup.metaGen,
		})
	}
	return imgBoxes
}

// findObjectGlyphRect 从预整形布局中定位指定 rune 索引的 U+FFFC 对象字形矩形（对象站在基线 g.Y 之上）。
func findObjectGlyphRect(l *ui.TextLayout, runeIdx int, ox, oy, w, h float32) ui.Rect {
	if l != nil {
		for _, line := range l.Lines {
			for _, g := range line.Glyphs {
				if g.Object && g.Cluster == runeIdx {
					return ui.Rect{
						X: ox + g.X,
						Y: oy + g.Y - h,
						W: w,
						H: h,
					}
				}
			}
		}
		cx, cy, _ := l.CaretAt(ui.TextCaretPosition{Index: runeIdx, Affinity: ui.TextDownstream})
		return ui.Rect{X: ox + cx, Y: oy + cy, W: w, H: h}
	}
	return ui.Rect{X: ox, Y: oy, W: w, H: h}
}
