package ui

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/vault"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pickerMatch struct {
	DocPath string
	Name    string
	Dir     string
	Score   int
}

// renderQuickOpenPicker 渲染 Winc 风格的 ⌘P 快速打开浮层（居中偏上 560 DIP 卡片，键盘驱动）。
func renderQuickOpenPicker(proj *Projection, winSize ui.Reader[ui.Size]) {
	c := ui.Current()

	matches := ui.NewMemoFunc(func() []pickerMatch {
		roots := proj.TreeRoots.Get()
		query := strings.TrimSpace(proj.PickerQuery.Get())
		return collectPickerMatches(roots, query)
	}, slices.Equal)

	ui.Watch(proj.PickerQuery.Get, func(_, _ string) {
		proj.PickerSelected.Set(0)
	})

	ui.Watch(proj.PickerOpen.Get, func(open, _ bool) {
		if open {
			proj.PickerSelected.Set(0)
		}
	})

	ui.Dialog(proj.PickerOpen, func(panel ui.Element) {
		panel.Style(
			s.Padding(0),
			s.Radius(theme.RadiusPopup),
			s.Overflow(s.Clip),
			s.Dynamic(func() s.Attr {
				ws := winSize.Get()
				w := theme.PickerMaxW
				maxH := float32(420)
				var lift float32
				if ws.Width > 0 {
					w = min(w, max(280, ws.Width-theme.OverlayEdgeMargin*2))
				}
				if ws.Height > 0 {
					maxH = min(maxH, max(180, ws.Height-theme.OverlayEdgeMargin*2))
				}
				if ws.Height > 440 {
					lift = min(220, (ws.Height-440)*0.65)
				}
				p := paletteOf(c)
				return s.Of(
					s.Width(w),
					s.MaxHeight(maxH),
					s.Margin(0, 0, lift, 0),
					s.Background(p.Popup),
					s.BorderWidth(1),
					s.BorderColor(p.PopupBorder),
					s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: p.Shadow}),
				)
			}),
		)

		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			// 顶部 38 DIP 无边框搜索输入行。
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(38),
				s.Padding(0, 12),
				s.Gap(8),
				s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0),
				s.Dynamic(func() s.Attr {
					return s.BorderColor(paletteOf(c).Separator)
				}),
			).Children(func() {
				ui.Icon(theme.IconSearch.StaticSVG()).Style(
					s.Width(14),
					s.Height(14),
					s.NoShrink(true),
					s.Dynamic(func() s.Attr { return s.TextColor(paletteOf(c).TextDim) }),
				)
				ui.TextInput(proj.PickerQuery).
					Placeholder("输入笔记名称或路径快速打开…").
					OnSubmit(func() {
						list := matches.Peek()
						idx := proj.PickerSelected.Peek()
						if idx >= 0 && idx < len(list) {
							proj.PickerOpen.Set(false)
							proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: list[idx].DocPath})
						}
					}).
					Label("快速打开搜索").
					FocusRing(false).
					AutoFocus().
					OnKey(func(ev ui.KeyEvent) bool {
						if ev.Key == ui.KeyEscape {
							proj.PickerOpen.Set(false)
							return true
						}
						list := matches.Peek()
						if len(list) == 0 {
							return false
						}
						switch ev.Key {
						case ui.KeyDown:
							proj.PickerSelected.Set((proj.PickerSelected.Peek() + 1) % len(list))
							return true
						case ui.KeyUp:
							cur := proj.PickerSelected.Peek()
							proj.PickerSelected.Set((cur - 1 + len(list)) % len(list))
							return true
						}
						return false
					}).
					Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Height(28),
						s.Padding(0),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.FontSize(theme.FontUIRegular),
						s.TextColor(s.Palette.Text),
					)
				ui.Text("Esc").Style(
					s.FontSize(theme.FontUISmall),
					s.TextColor(s.Palette.TextMuted),
					s.NoShrink(true),
				)
			})

			// 匹配列表（最大展示 10 条，滚轮可滚，行高 32 DIP）。
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.MaxHeight(340),
				s.Padding(6, 6),
			).Children(func() {
				ui.Show(func() bool { return len(matches.Get()) > 0 }, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						ui.Dynamic(func() {
							list := matches.Get()
							for idx, item := range list {
								ui.ButtonBase().
									Label(item.DocPath).
									OnClick(func() {
										proj.PickerOpen.Set(false)
										proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: item.DocPath})
									}).
									Style(
										s.Width(s.Fill),
										s.Height(30),
										s.Padding(0, 10),
										s.Gap(8),
										s.Radius(theme.RadiusRow),
										s.Align(s.Center),
										s.Justify(s.SpaceBetween),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
										s.Dynamic(func() s.Attr {
											p := paletteOf(c)
											if proj.PickerSelected.Get() == idx {
												return s.Of(s.Background(p.Selected), s.Hover(s.Background(p.Selected)))
											}
											return s.Attr{}
										}),
									).
									Children(func() {
										ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
											renderFileKindIcon(item.Name, 13)
											ui.Text(item.Name).Style(
												s.FontSize(theme.FontUIRegular),
												s.TextColor(s.Palette.Text),
												s.SingleLine(true),
											)
										})
										if item.Dir != "" {
											ui.Text(item.Dir).Style(
												s.FontSize(theme.FontUISmall),
												s.TextColor(s.Palette.TextMuted),
												s.SingleLine(true),
												s.NoShrink(true),
											)
										}
									})
							}
						})
					})
				}, func() {
					ui.Box().Style(s.Width(s.Fill), s.Padding(18, 12), s.Align(s.Center)).Children(func() {
						ui.Text("未找到匹配的笔记").Style(
							s.FontSize(theme.FontUIRegular),
							s.TextColor(s.Palette.TextMuted),
						)
					})
				})
			})
		})
	})
}

func collectPickerMatches(roots []*vault.Node, rawQuery string) []pickerMatch {
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	var out []pickerMatch
	var walk func([]*vault.Node)
	walk = func(nodes []*vault.Node) {
		for _, n := range nodes {
			if n.IsDir {
				walk(n.Children)
				continue
			}
			dir := path.Dir(n.Path)
			if dir == "." {
				dir = ""
			}
			if q == "" {
				out = append(out, pickerMatch{DocPath: n.Path, Name: n.Name, Dir: dir})
				continue
			}
			lowerName := strings.ToLower(n.Name)
			lowerPath := strings.ToLower(n.Path)
			score := 0
			switch {
			case strings.HasPrefix(lowerName, q):
				score = 3
			case strings.Contains(lowerName, q):
				score = 2
			case strings.Contains(lowerPath, q):
				score = 1
			case fuzzySubseq(lowerPath, q):
				score = 1
			}
			if score > 0 {
				out = append(out, pickerMatch{DocPath: n.Path, Name: n.Name, Dir: dir, Score: score})
			}
		}
	}
	walk(roots)
	// 按匹配度降序稳定排序（相同分数保持文件树字母序），上限 60 条保证交互流畅。
	slices.SortStableFunc(out, func(a, b pickerMatch) int {
		return cmp.Compare(b.Score, a.Score)
	})
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

func fuzzySubseq(text, query string) bool {
	if query == "" {
		return true
	}
	qr := []rune(query)
	qi := 0
	for _, r := range text {
		if r == qr[qi] {
			qi++
			if qi == len(qr) {
				return true
			}
		}
	}
	return false
}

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
	c := ui.Current()
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Height(28),
			s.MinWidth(68),
			s.Padding(0, 14),
			s.Radius(theme.RadiusRow),
			s.TextColor(s.Palette.Text),
			s.FontSize(theme.FontUIRegular),
			s.Hover(s.Background(s.Palette.SurfacePressed)),
			s.Dynamic(func() s.Attr {
				return s.Background(paletteOf(c).Hover)
			}),
		).
		Children(func() { ui.Text(label) })
}

func dialogPrimaryBtn(text, label string, onClick func()) {
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Height(28),
			s.MinWidth(68),
			s.Padding(0, 14),
			s.Radius(theme.RadiusRow),
			s.Background(s.Palette.Accent),
			s.TextColor(s.Palette.AccentText),
			s.FontSize(theme.FontUIRegular),
			s.Hover(s.Background(s.Palette.AccentHover)),
			s.Pressed(s.Background(s.Palette.AccentPressed)),
		).
		Children(func() { ui.Text(text) })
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
