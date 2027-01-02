package view

import (
	"strings"

	"cella/internal/app"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/core/workspace"
	"cella/internal/ext/markdown"
	cellaUI "cella/internal/ui"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// cellaProjAdapter 隔离渲染器与 ui.Projection 的读取接口，便于保持依赖清晰。
type cellaProjAdapter struct {
	proj *cellaUI.Projection
	ctrl *app.Controller
}

func (a *cellaProjAdapter) appearance(c *ui.Context) (pal theme.Palette, proseFont, monoFont string, readingWidth int) {
	return theme.Of(c.Theme()), a.proj.ProseFont.Peek(), a.proj.MonoFont.Peek(), a.proj.ReadingWidth.Peek()
}

// Renderer 管理跨标签切换保活的 Markdown 编辑器会话与 MyGo 1.0 原生画布视图。
type Renderer struct {
	vaultGen   uint64
	sessions   map[sessionKey]*editorSession
	images     *imageStore
	hookedCtrl *app.Controller
}

// NewRenderer 创建可注册至 ui.ViewRegistry 的 Markdown 编辑器视图渲染器。
func NewRenderer() cellaUI.DocViewRenderer {
	r := &Renderer{
		sessions: make(map[sessionKey]*editorSession),
		images:   newImageStore(),
	}
	return r.render
}

func (r *Renderer) pruneClosedSessions(ctrl *app.Controller) {
	if ctrl == nil {
		return
	}
	gen := ctrl.VaultGen()
	if gen != r.vaultGen {
		r.vaultGen = gen
		for _, st := range r.sessions {
			st.close()
		}
		clear(r.sessions)
		nextAssetSeq, _, _ := ctrl.AssetChangesSince(0)
		r.images.reset(gen, ctrl.TreeVersion(), nextAssetSeq)
		return
	}
	r.images.syncAssetChanges(ctrl, r.sessions)
	ws := ctrl.Workspace()
	for k, st := range r.sessions {
		alive := ctrl.HasSession(k.sessID)
		var matchedSess *app.DocSession
		if alive && ws != nil {
			pane := ws.FindPane(k.paneID)
			if pane == nil {
				alive = false
			} else {
				for _, tab := range pane.Tabs {
					if s := ctrl.Session(tab.DocPath); s != nil && s.ID == k.sessID {
						matchedSess = s
						break
					}
				}
				if matchedSess == nil {
					alive = false
				}
			}
		}
		if !alive {
			st.close()
			delete(r.sessions, k)
			continue
		}
		// 对当前未挂载（后台标签或窄窗暂隐窗格）的保活会话保持增量同步，
		// 确保同文档另一窗格连续编辑超过 maxRecentTxs 步时仍能精确逐笔平移光标而不溢出。
		if matchedSess != nil && matchedSess.Buf != nil && st.repaintFn == nil {
			if st.buf != matchedSess.Buf || st.docPath != matchedSess.DocPath ||
				st.lastTxSeq != matchedSess.LastTxSeq || st.lastBufRev != matchedSess.Buf.Revision() {
				st.syncFromSession(matchedSess, gen)
			}
		}
	}
}

func (r *Renderer) sessionFor(paneID workspace.PaneID, ctrl *app.Controller, docPath string, postFn func(func())) *editorSession {
	if r.hookedCtrl != ctrl {
		r.hookedCtrl = ctrl
		ctrl.OnChange(func() {
			r.pruneClosedSessions(ctrl)
		})
	}
	r.pruneClosedSessions(ctrl)
	gen := ctrl.VaultGen()
	sess := ctrl.Session(docPath)
	if sess == nil || sess.Buf == nil {
		return nil
	}
	key := sessionKey{paneID: paneID, sessID: sess.ID}
	st, ok := r.sessions[key]
	if !ok {
		st = newEditorSession(paneID, gen, ctrl, r.images, sess, postFn)
		r.sessions[key] = st
	} else {
		st.ctrl = ctrl
		st.images = r.images
		st.postFn = postFn
		st.syncFromSession(sess, gen)
	}
	return st
}

func (r *Renderer) render(proj *cellaUI.Projection, paneID workspace.PaneID, docPath string) {
	c := ui.Current()
	pp := proj.Pane(paneID)
	if pp == nil {
		return
	}
	st := r.sessionFor(paneID, proj.Ctrl, docPath, c.Post)
	if st == nil {
		return
	}
	st.sourceMode = pp.SourceMode.Peek()

	tableBarSig := ui.NewSignal(tableToolbarState{})
	wikiSuggestSig := ui.NewSignalFunc(wikiSuggestState{}, equalWikiSuggest)
	binding := &editorBinding{
		proj:           &cellaProjAdapter{proj: proj, ctrl: proj.Ctrl},
		st:             st,
		ctx:            c,
		tableBarSig:    tableBarSig,
		wikiSuggestSig: wikiSuggestSig,
	}
	st.repaintFn = binding.repaint
	client := &imeClient{b: binding}

	// 向控制器注册活动输入提交钩子：在正常关闭窗口、关标签、切库、保存或重命名/删除前先提交未上屏组字。
	unregisterCommitter := proj.Ctrl.RegisterInputCommitter(func() {
		if st.composing {
			binding.commitComposingAsIs(false)
		}
	})
	ui.OnCleanup(func() {
		unregisterCommitter()
		if st.images != nil {
			st.images.clearSessionVisible(st)
		}
		st.repaintFn = nil
		st.focused = false
		st.pointerIn = false
		st.dragging = false
		st.scrollDrag = false
		st.tableBarDrag = false
		st.hoverOnCodeCard = false
		st.hoverOnScrollbar = false
		st.hoverOnFMToggle = false
		st.hoverTableKey = -1
	})

	// 帧后钩子（MyGo 1.0 原生 ui.AfterFrame）：纯只读 Draw 之外同步光标字节位置、表格悬浮工具栏并按需调度视口内图片解码。
	ui.AfterFrame(func() {
		if pp.CursorByte.Peek() != st.sel.Head {
			pp.CursorByte.Set(st.sel.Head)
		}
		binding.syncTableToolbar()
		binding.scheduleVisibleImages()
	})

	// 当工作区活动窗格切换离开本窗格（如 ⌘D 拆分出新窗格）时主动释放旧窗格焦点与光标，防止双窗格焦点分裂。
	ui.Watch(proj.ActivePaneID.Get, func(activePane, _ workspace.PaneID) {
		if activePane != paneID && st.focused {
			st.focused = false
			if st.composing {
				binding.commitComposingAsIs(false)
			}
			if binding.canvasEl.Valid() && binding.canvasEl.Focused() {
				c.Blur()
			}
			binding.repaint()
		}
	})

	// 相对定位裁剪容器承载画布与表格悬浮操作条（兄弟节点布局确保工具栏绝不越过分屏边界或截胡画布悬停）。
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.Position(s.Relative),
		s.Overflow(s.Clip),
	).Children(func() {
		// 普通 ui.Box 挂载 TextInputClient（严禁混用 .Measure，两者共享 MyGo 内部 widget 槽位）。
		ui.Box().
			Ref(&binding.canvasEl).
			TextInputClient(client).
			Role(ui.RoleTextField).
			Label("Markdown 编辑器").
			Multiline(true).
			ReadOnly(pp.DocLocked).
			AccessText(binding.fillAccessText).
			OnFocus(func(focused bool) {
				st.focused = focused
				if focused && proj.ActivePaneID.Peek() != paneID {
					proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: paneID})
				}
				if !focused {
					binding.touchInput(true)
					if st.composing {
						binding.commitComposingAsIs(false)
					}
				}
				binding.repaint()
			}).
			OnHover(func(in bool) {
				st.pointerIn = in
				if !in {
					if st.hoverOnCodeCard || st.hoverOnScrollbar || st.hoverOnFMToggle || st.hoverTableKey != -1 {
						st.hoverOnCodeCard = false
						st.hoverOnScrollbar = false
						st.hoverOnFMToggle = false
						st.hoverTableKey = -1
						binding.repaint()
					}
				}
			}).
			OnPointerMove(binding.handleHoverMove).
			OnPointer(binding.handlePointer).
			OnKey(binding.handleKey).
			OnScroll(binding.handleScroll).
			Draw(func(p *ui.Painter, box ui.Rect) {
				pal := theme.Of(p.Theme())
				st.paint(p, box, pal, proj.ProseFont.Peek(), proj.MonoFont.Peek(), proj.ReadingWidth.Peek())
			}).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.MinHeight(0),
				s.Background(s.Transparent),
			)

		renderTableToolbar(c, binding, tableBarSig)
		renderWikiSuggest(c, binding, wikiSuggestSig)
	})

	// 监听页内查找高亮变化（按 FindMatchesSeq 精确感知匹配内容更新，纯重绘不失效块级文本整形缓存）。
	st.findMatches = pp.FindMatches.Peek()
	st.findCurrent = pp.FindCurrentIdx.Peek()
	ui.Watch(func() [3]uint64 {
		if !pp.FindOpen.Get() {
			return [3]uint64{0, 0, 0}
		}
		return [3]uint64{1, pp.FindMatchesSeq.Get(), uint64(pp.FindCurrentIdx.Get())}
	}, func(_, _ [3]uint64) {
		if pp.FindOpen.Peek() {
			st.findMatches = pp.FindMatches.Peek()
			st.findCurrent = pp.FindCurrentIdx.Peek()
		} else {
			st.findMatches = nil
			st.findCurrent = 0
		}
		binding.repaint()
	})

	// 查找步进时将当前匹配滚动入视口（若命中位于折叠语法内则将光标落至匹配起点自动揭露）。
	ui.Watch(pp.FindScrollSeq.Get, func(seq, prev uint64) {
		if seq == prev || !pp.FindOpen.Peek() {
			return
		}
		ms := pp.FindMatches.Peek()
		idx := pp.FindCurrentIdx.Peek()
		if idx < 0 || idx >= len(ms) || st.buf == nil {
			return
		}
		m := ms[idx]
		pos := st.buf.SnapToRuneBoundary(min(max(m.Start, 0), st.buf.Len()), false)
		st.sel = text.Caret(pos)
		st.active = true
		st.laidValid = false
		binding.ensureLayoutNow(false)
		st.scrollCaretToBand(0.28)
		binding.repaint()
	})

	// 查找条关闭（Esc / ×）时立即归还编辑器焦点。
	ui.Watch(pp.FindRestoreFocus.Get, func(seq, prev uint64) {
		if seq != prev && binding.canvasEl.Valid() {
			binding.canvasEl.Focus()
		}
	})

	// 监听来自全文检索、反链、大纲与锚点链接的精准跳转请求。
	applyJumpIfMatched := func(jt cellaUI.DocJumpTarget) {
		if jt.Seq == 0 || jt.Seq == st.lastJumpSeq || jt.DocPath != st.docPath || st.buf == nil {
			return
		}
		if jt.PaneID != 0 && jt.PaneID != paneID {
			return
		}
		st.lastJumpSeq = jt.Seq
		proj.PendingJump.Set(cellaUI.DocJumpTarget{})
		if st.parseInFlight && st.doc == nil {
			st.pendingJump = jt
			st.pendingJumpActive = true
		} else {
			st.pendingJumpActive = false
		}
		target := resolveJumpOffset(st, jt)
		st.sel = text.Caret(target)
		st.active = true
		st.laidValid = false
		binding.ensureLayoutNow(false)
		st.scrollCaretToBand(0.22)
		if binding.canvasEl.Valid() {
			binding.canvasEl.Focus()
		}
		binding.repaint()
	}
	ui.AfterFrame(func() {
		applyJumpIfMatched(proj.PendingJump.Peek())
	})
	ui.Watch(proj.PendingJump.Get, func(cur, _ cellaUI.DocJumpTarget) {
		applyJumpIfMatched(cur)
	})

	// 监听共享 Buffer 变更、本窗格独立模式切换、索引解析代际与外观设置，增量刷新会话并触发单次重绘。
	ui.Watch(func() [8]uint64 {
		var modeBit, lockBit uint64
		if pp.SourceMode.Get() {
			modeBit = 1
		}
		if pp.DocLocked.Get() {
			lockBit = 1
		}
		return [8]uint64{
			pp.DocSyncSeq.Get(),
			modeBit,
			lockBit,
			uint64(proj.ReadingWidth.Get()),
			hashString64(string(proj.ThemeMode.Get())),
			hashString64(proj.ProseFont.Get()),
			hashString64(proj.MonoFont.Get()),
			proj.IndexResolveGen.Get(),
		}
	}, func(_, _ [8]uint64) {
		sess := proj.Ctrl.Session(st.docPath)
		localEdited := false
		if sess != nil {
			_, localEdited = st.syncFromSession(sess, proj.Ctrl.VaultGen())
		}
		if idxResGen := proj.IndexResolveGen.Peek(); idxResGen != st.lastIndexResolveGen {
			st.lastIndexResolveGen = idxResGen
			st.resolveGen++
			st.laidValid = false
		}
		nextSource := pp.SourceMode.Peek()
		if st.sourceMode != nextSource {
			st.sourceMode = nextSource
			st.laidValid = false
			st.hasGoalX = false
			binding.ensureLayoutNow(true)
			if st.active {
				st.scrollCaretIntoView()
			}
		} else if localEdited && st.active {
			binding.ensureLayoutNow(true)
			st.scrollCaretIntoView()
		}
		binding.repaint()
	})
}

// resolveJumpOffset 将跳转请求映射为当前 Buffer 内的合法 UTF-8 字节偏移：
// 优先匹配标题锚点；其次在 BlockStart 附近局部查找搜索词以应对文档已编辑；否则安全钳制至目标偏移。
func resolveJumpOffset(st *editorSession, jt cellaUI.DocJumpTarget) int {
	if st == nil || st.buf == nil {
		return 0
	}
	src := st.buf.String()
	if jt.Anchor != "" && st.ctrl != nil && st.ctrl.Index() != nil {
		headings := st.ctrl.Index().Headings(st.docPath)
		if off, ok := index.MatchHeadingOffset(headings, jt.Anchor); ok {
			return st.buf.SnapToRuneBoundary(min(max(off, 0), st.buf.Len()), false)
		}
		// 若索引尚无记录，从当前解析快照直接回退匹配标题。
		if st.doc != nil {
			wantSlug := index.NormalizeHeadingSlug(jt.Anchor)
			for _, blk := range st.doc.Blocks {
				if blk.Kind != markdown.BlockHeading {
					continue
				}
				txt := strings.TrimSpace(blk.Inline.Text)
				if strings.EqualFold(txt, jt.Anchor) || (wantSlug != "" && index.NormalizeHeadingSlug(txt) == wantSlug) {
					return st.buf.SnapToRuneBoundary(min(max(blk.Start, 0), st.buf.Len()), false)
				}
			}
		}
	}
	base := min(max(jt.ByteOffset, 0), len(src))
	if jt.Query != "" {
		// 优先在命中块自身起点向后 [base, base+2048] 定位，避免前一段落的同词截胡；
		// 仅当块内未命中（如文档头部轻微删改前移）再回退 [base-64, base+2048] 与全文。
		winE := st.buf.SnapToRuneBoundary(min(len(src), base+2048), false)
		if pos, _, ok := index.FindSubstringFold(src[base:winE], jt.Query); ok {
			return st.buf.SnapToRuneBoundary(base+pos, false)
		}
		winS := st.buf.SnapToRuneBoundary(max(0, base-64), false)
		if winS < base {
			if pos, _, ok := index.FindSubstringFold(src[winS:winE], jt.Query); ok {
				return st.buf.SnapToRuneBoundary(winS+pos, false)
			}
		}
		if pos, _, ok := index.FindSubstringFold(src, jt.Query); ok {
			return st.buf.SnapToRuneBoundary(pos, false)
		}
	}
	return st.buf.SnapToRuneBoundary(base, false)
}
