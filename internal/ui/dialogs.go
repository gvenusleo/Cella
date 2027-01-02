package ui

import (
	"path"
	"strings"

	"cella/internal/app"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderRenameDialog(proj *Projection, winSize ui.Reader[ui.Size]) {
	c := ui.Current()
	ui.Dialog(proj.RenameOpen, func(panel ui.Element) {
		panel.Style(
			s.Padding(20),
			s.Gap(14),
			s.Radius(theme.RadiusPopup),
			s.Dynamic(func() s.Attr {
				w := float32(400)
				if ww := winSize.Get().Width; ww > 0 {
					w = min(w, max(280, ww-theme.OverlayEdgeMargin*2))
				}
				p := paletteOf(c)
				return s.Of(
					s.Width(w),
					s.Background(p.Popup),
					s.BorderWidth(1),
					s.BorderColor(p.PopupBorder),
					s.Shadow(s.BoxShadow{Y: 8, Blur: 26, Color: p.Shadow}),
				)
			}),
		)
		ui.Text("重命名 / 移动").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
		ui.TextInput(proj.RenameDraft).
			Placeholder("输入相对路径，如 notes/新名称.md").
			OnSubmit(func() {
				submitRename(proj)
			}).
			Label("新路径").
			AutoFocus().
			Style(s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
			dialogSoftBtn("取消", func() { proj.RenameOpen.Set(false) })
			dialogPrimaryBtn("确认", "确认重命名", func() { submitRename(proj) })
		})
	})
}

func submitRename(proj *Projection) {
	oldPath := proj.RenameOldPath.Peek()
	newPath := strings.TrimSpace(proj.RenameDraft.Peek())
	proj.RenameOpen.Set(false)
	if oldPath != "" && newPath != "" && oldPath != newPath {
		proj.Ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: oldPath, NewPath: newPath})
	}
}

func renderNewFolderDialog(proj *Projection, winSize ui.Reader[ui.Size]) {
	c := ui.Current()
	ui.Dialog(proj.NewFolderOpen, func(panel ui.Element) {
		panel.Style(
			s.Padding(20),
			s.Gap(14),
			s.Radius(theme.RadiusPopup),
			s.Dynamic(func() s.Attr {
				w := float32(380)
				if ww := winSize.Get().Width; ww > 0 {
					w = min(w, max(280, ww-theme.OverlayEdgeMargin*2))
				}
				p := paletteOf(c)
				return s.Of(
					s.Width(w),
					s.Background(p.Popup),
					s.BorderWidth(1),
					s.BorderColor(p.PopupBorder),
					s.Shadow(s.BoxShadow{Y: 8, Blur: 26, Color: p.Shadow}),
				)
			}),
		)
		ui.Text("新建文件夹").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
		ui.TextInput(proj.NewFolderDraft).
			Placeholder("输入文件夹名称").
			OnSubmit(func() {
				submitNewFolder(proj)
			}).
			Label("文件夹名称").
			AutoFocus().
			Style(s.Width(s.Fill))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
			dialogSoftBtn("取消", func() { proj.NewFolderOpen.Set(false) })
			dialogPrimaryBtn("创建", "创建文件夹", func() { submitNewFolder(proj) })
		})
	})
}

func dialogSoftBtn(label string, onClick func()) {
	ui.Button(label).
		OnClick(onClick).
		Style(
			s.Height(28),
			s.MinWidth(68),
			s.Padding(0, 14),
			s.Radius(theme.RadiusRow),
			s.FontSize(theme.FontUIRegular),
		)
}

func dialogPrimaryBtn(text, label string, onClick func()) {
	ui.PrimaryButton(text).
		Label(label).
		OnClick(onClick).
		Style(
			s.Height(28),
			s.MinWidth(68),
			s.Padding(0, 14),
			s.Radius(theme.RadiusRow),
			s.FontSize(theme.FontUIRegular),
		)
}

func submitNewFolder(proj *Projection) {
	name := strings.TrimSpace(proj.NewFolderDraft.Peek())
	parent := strings.TrimSpace(proj.NewFolderParent.Peek())
	proj.NewFolderOpen.Set(false)
	if name == "" {
		return
	}
	target := name
	if parent != "" {
		target = path.Join(parent, name)
	}
	proj.Ctrl.Dispatch(app.CreateFolderCmd{DirPath: target})
}

func renderPendingPrompt(proj *Projection) {
	// MyGo AlertDialog 按 Esc 关闭时仅将 PromptOpen 置 false 而不调用按钮 OnClick，
	// 此处统一补派 CancelPendingActionCmd，杜绝 pending 残留与弹窗复活。
	ui.Watch(proj.PromptOpen.Get, func(open, prev bool) {
		if prev && !open && proj.Ctrl.ActivePrompt() != nil {
			proj.Ctrl.Dispatch(app.CancelPendingActionCmd{})
		}
	})

	ui.AlertDialog(
		proj.PromptOpen,
		proj.PromptTitle,
		proj.PromptMsg,
		ui.AlertButton{
			Label: "取消",
			OnClick: func() {
				proj.Ctrl.Dispatch(app.CancelPendingActionCmd{})
			},
		},
		ui.AlertButton{
			Label:       "放弃未保存修改",
			Destructive: true,
			OnClick: func() {
				proj.Ctrl.Dispatch(app.ConfirmDiscardPendingCmd{})
			},
		},
	)
}
