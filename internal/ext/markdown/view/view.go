package view

import (
	"cella/internal/app"
	"cella/internal/core/workspace"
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
	binding := &editorBinding{
		proj:        &cellaProjAdapter{proj: proj, ctrl: proj.Ctrl},
		st:          st,
		ctx:         c,
		tableBarSig: tableBarSig,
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

	// 帧后钩子（MyGo 1.0 原生 ui.AfterFrame）：纯只读 Draw 之外同步表格悬浮工具栏并按需调度视口内图片解码。
	ui.AfterFrame(func() {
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
				if !in && (st.hoverOnCodeCard || st.hoverOnScrollbar || st.hoverOnFMToggle || st.hoverTableKey != -1) {
					st.hoverOnCodeCard = false
					st.hoverOnScrollbar = false
					st.hoverOnFMToggle = false
					st.hoverTableKey = -1
					binding.repaint()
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
	})

	// 监听共享 Buffer 变更、本窗格独立模式切换与外观设置，增量刷新会话并触发单次重绘。
	ui.Watch(func() [7]uint64 {
		var modeBit, lockBit uint64
		if pp.SourceMode.Get() {
			modeBit = 1
		}
		if pp.DocLocked.Get() {
			lockBit = 1
		}
		return [7]uint64{
			pp.DocSyncSeq.Get(),
			modeBit,
			lockBit,
			uint64(proj.ReadingWidth.Get()),
			hashString64(string(proj.ThemeMode.Get())),
			hashString64(proj.ProseFont.Get()),
			hashString64(proj.MonoFont.Get()),
		}
	}, func(_, _ [7]uint64) {
		sess := proj.Ctrl.Session(st.docPath)
		localEdited := false
		if sess != nil {
			_, localEdited = st.syncFromSession(sess, proj.Ctrl.VaultGen())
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
