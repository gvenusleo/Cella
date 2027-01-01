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
	hookedCtrl *app.Controller
}

// NewRenderer 创建可注册至 ui.ViewRegistry 的 Markdown 编辑器视图渲染器。
func NewRenderer() cellaUI.DocViewRenderer {
	r := &Renderer{
		sessions: make(map[sessionKey]*editorSession),
	}
	return r.render
}

func (r *Renderer) pruneClosedSessions(ctrl *app.Controller) {
	if ctrl == nil {
		return
	}
	if gen := ctrl.VaultGen(); gen != r.vaultGen {
		r.vaultGen = gen
		for _, st := range r.sessions {
			st.close()
		}
		clear(r.sessions)
		return
	}
	ws := ctrl.Workspace()
	for k, st := range r.sessions {
		if !ctrl.HasSession(k.sessID) || (ws != nil && ws.FindPane(k.paneID) == nil) {
			st.close()
			delete(r.sessions, k)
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
		st = newEditorSession(gen, sess, postFn)
		r.sessions[key] = st
	} else {
		st.postFn = postFn
		st.syncFromSession(sess, gen)
	}
	return st
}

func (r *Renderer) render(proj *cellaUI.Projection, paneID workspace.PaneID, docPath string) {
	c := ui.Current()
	st := r.sessionFor(paneID, proj.Ctrl, docPath, c.Post)
	if st == nil {
		return
	}
	st.sourceMode = proj.SourceMode.Peek()

	binding := &editorBinding{
		proj: &cellaProjAdapter{proj: proj, ctrl: proj.Ctrl},
		st:   st,
		ctx:  c,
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
		st.repaintFn = nil
	})

	// 普通 ui.Box 挂载 TextInputClient（严禁混用 .Measure，两者共享 MyGo 内部 widget 槽位）。
	ui.Box().
		Ref(&binding.canvasEl).
		TextInputClient(client).
		Role(ui.RoleTextField).
		Label("Markdown 编辑器").
		Multiline(true).
		ReadOnly(proj.ActiveDocLocked).
		AccessText(binding.fillAccessText).
		OnFocus(func(focused bool) {
			st.focused = focused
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

	// 监听共享 Buffer 变更、模式切换与外观设置，增量刷新会话并触发单次重绘。
	ui.Watch(func() [7]uint64 {
		var modeBit, lockBit uint64
		if proj.SourceMode.Get() {
			modeBit = 1
		}
		if proj.ActiveDocLocked.Get() {
			lockBit = 1
		}
		return [7]uint64{
			proj.ActiveDocSyncSeq.Get(),
			modeBit,
			lockBit,
			uint64(proj.ReadingWidth.Get()),
			hashString64(string(proj.ThemeMode.Get())),
			hashString64(proj.ProseFont.Get()),
			hashString64(proj.MonoFont.Get()),
		}
	}, func(_, _ [7]uint64) {
		sess := proj.Ctrl.Session(st.docPath)
		if sess != nil {
			st.syncFromSession(sess, proj.Ctrl.VaultGen())
		}
		nextSource := proj.SourceMode.Peek()
		if st.sourceMode != nextSource {
			st.sourceMode = nextSource
			st.laidValid = false
			st.hasGoalX = false
			binding.ensureLayoutNow(true)
			if st.active {
				st.scrollCaretIntoView()
			}
		}
		binding.repaint()
	})
}
