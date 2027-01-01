package ui

import (
	"path/filepath"

	"cella/internal/app"
	"cella/internal/core/config"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// bindWindowTheme 将当前窗口的 MyGo 根主题与 Vault 配色及系统深浅外观绑定。
// 使用窗口级 SetTheme/SetThemes 而非局部 ui.Themed，保证 Toast、弹层与全窗一致换肤。
func bindWindowTheme(c *ui.Context, proj *Projection) {
	apply := func(mode config.ThemeMode, uiFont string) {
		switch mode.ResolvedTheme() {
		case config.ThemeDay:
			c.SetTheme(theme.Day.ToUITheme(uiFont))
		case config.ThemePaper:
			c.SetTheme(theme.Paper.ToUITheme(uiFont))
		case config.ThemeNight:
			c.SetTheme(theme.Night.ToUITheme(uiFont))
		default:
			c.SetThemes(theme.Day.ToUITheme(uiFont), theme.Night.ToUITheme(uiFont))
		}
	}
	apply(proj.ThemeMode.Peek(), proj.UIFont.Peek())
	ui.Watch(func() [2]string {
		return [2]string{string(proj.ThemeMode.Get()), proj.UIFont.Get()}
	}, func(cur, _ [2]string) {
		apply(config.ThemeMode(cur[0]), cur[1])
	})
}

func paletteOf(c *ui.Context) theme.Palette {
	return theme.Of(c.Theme())
}

// NewShell 构建 Cella 顶层 MyGo 1.0 视图函数（挂载时构建一次，由信号驱动局部更新）。
func NewShell(proj *Projection) func() {
	return func() {
		c := ui.Current()
		winSize := c.Size()
		titleBar := c.TitleBar()

		bindWindowTheme(c, proj)

		// 窄窗下自动收敛侧栏显示，优先保障内容区不低于 CONTENT_MIN（docs/ui.md §2.3）。
		effectiveSidebarOpen := ui.NewMemo(func() bool {
			if !proj.VaultOpen.Get() || !proj.SidebarOpen.Get() {
				return false
			}
			w := winSize.Get().Width
			if w <= 0 {
				return true
			}
			need := proj.SidebarWidth.Get() + theme.ContentMin + theme.IslandMargin*2 + theme.IslandGap
			return w >= need
		})

		registerWindowShortcuts(proj)

		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Palette.Background),
		).Children(func() {
			ui.Show(proj.VaultOpen, func() {
				renderWorkspaceShell(proj, titleBar, winSize, effectiveSidebarOpen)
			}, func() {
				renderOnboarding(proj, titleBar)
			})

			renderQuickOpenPicker(proj, winSize)
			renderRenameDialog(proj, winSize)
			renderNewFolderDialog(proj, winSize)
			renderPendingPrompt(proj)
		})
	}
}

func openSettingsWindow(proj *Projection, tab string) {
	proj.Ctrl.Dispatch(app.SetSettingsOpenCmd{Open: true, Tab: tab})
	if proj.Actions.OpenSettingsWindow != nil {
		proj.Actions.OpenSettingsWindow(tab)
	}
}

func registerWindowShortcuts(proj *Projection) {
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
		if proj.VaultOpen.Peek() {
			proj.Ctrl.Dispatch(app.ToggleSidebarCmd{})
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeySlash, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.ToggleSourceMode()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		openSettingsWindow(proj, "")
	})
	ui.Shortcut(ui.Cmd, ui.KeyP, func() {
		if proj.VaultOpen.Peek() {
			proj.PickerQuery.Set("")
			proj.PickerOpen.Set(true)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if proj.VaultOpen.Peek() {
			next := proj.Ctrl.NextAvailableNotePath("")
			proj.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyS, func() {
		if proj.VaultOpen.Peek() {
			proj.Ctrl.Dispatch(app.SaveDocCmd{})
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyW, func() {
		if !proj.VaultOpen.Peek() {
			return
		}
		tabs := proj.Tabs.Peek()
		idx := proj.ActiveTabIdx.Peek()
		if idx >= 0 && idx < len(tabs) {
			proj.Ctrl.Dispatch(app.CloseTabCmd{
				PaneID: proj.ActivePaneID.Peek(),
				TabID:  tabs[idx].ID,
			})
		}
	})

	// ⌘⇧[ / ⌘⇧] 切换上一/下一标签。
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() {
		cycleTab(proj, -1)
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() {
		cycleTab(proj, 1)
	})

	// ⌘1–⌘9 快速定位第 N 个标签（⌘9 在标签数大于 9 时跳至最后一个）。
	numKeys := [9]ui.Key{
		ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5,
		ui.Key6, ui.Key7, ui.Key8, ui.Key9,
	}
	for i, k := range numKeys {
		ui.Shortcut(ui.Cmd, k, func() {
			if !proj.VaultOpen.Peek() {
				return
			}
			tabs := proj.Tabs.Peek()
			if len(tabs) == 0 {
				return
			}
			target := i
			if i == 8 && len(tabs) > 9 {
				target = len(tabs) - 1
			}
			if target >= len(tabs) {
				return
			}
			proj.Ctrl.Dispatch(app.ActivateTabCmd{
				PaneID: proj.ActivePaneID.Peek(),
				TabID:  tabs[target].ID,
			})
		})
	}
}

func cycleTab(proj *Projection, delta int) {
	if !proj.VaultOpen.Peek() {
		return
	}
	tabs := proj.Tabs.Peek()
	if len(tabs) < 2 {
		return
	}
	cur := proj.ActiveTabIdx.Peek()
	if cur < 0 {
		cur = 0
	}
	next := (cur + delta + len(tabs)) % len(tabs)
	proj.Ctrl.Dispatch(app.ActivateTabCmd{
		PaneID: proj.ActivePaneID.Peek(),
		TabID:  tabs[next].ID,
	})
}

func renderWorkspaceShell(
	proj *Projection,
	titleBar ui.Reader[ui.TitleBar],
	winSize ui.Reader[ui.Size],
	effectiveSidebarOpen *ui.Memo[bool],
) {
	// 顶层相对容器承载齐平双岛与左上角绝对定位的固定侧栏按钮。
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Position(s.Relative),
	).Children(func() {
		// 固定侧栏收放按钮：无论侧栏展开或收起，位置始终纹丝不动，垂直居中于 40 DIP 顶栏带。
		sidebarBtnHovered := ui.NewSignal(false)
		ui.ButtonBase().
			Label("切换侧栏").
			Tooltip("切换侧栏  "+ui.ShortcutText(ui.Cmd, ui.KeyBackslash)).
			OnHover(sidebarBtnHovered.Set).
			OnClick(func() {
				proj.Ctrl.Dispatch(app.ToggleSidebarCmd{})
			}).
			Style(
				s.Position(s.Absolute),
				s.ZIndex(10),
				s.Width(theme.SidebarBtnSize),
				s.Height(theme.SidebarBtnSize),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
				s.Dynamic(func() s.Attr {
					tb := titleBar.Get()
					left := sidebarButtonLeft(tb)
					top := theme.IslandMargin + (theme.TopBarHeight-theme.SidebarBtnSize)/2
					return s.Of(s.Left(left), s.Top(top))
				}),
			).
			Children(func() {
				theme.IconSidebar.View(theme.IconOptions{
					Size:       16,
					Color:      s.Palette.TextMuted,
					HoverColor: s.Palette.Text,
					Hovered:    sidebarBtnHovered,
				})
			})

		// 悬浮双岛主体：四周 6 DIP 窗框底色，两岛顶底严丝合缝，中间 6 DIP 间隙为可拖动调整宽度的分隔热区。
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(theme.IslandMargin),
			s.Align(s.Stretch),
		).Children(func() {
			ui.Show(effectiveSidebarOpen, func() {
				renderSidebarIsland(proj)
				renderSidebarSplitter(proj, winSize)
			})
			renderContentIsland(proj, titleBar, effectiveSidebarOpen)
		})
	})
}

// renderSidebarSplitter 将侧栏岛与内容岛之间 6 DIP 间隙渲染为可拖动分隔热区（docs/ui.md §5.1）。
func renderSidebarSplitter(proj *Projection, winSize ui.Reader[ui.Size]) {
	c := ui.Current()
	dragging := ui.NewSignal(false)
	var startX, startW float32

	ui.Box().
		Group().
		Label("调整侧栏宽度").
		OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				if ev.Clicks == 2 {
					dragging.Set(false)
					proj.Ctrl.Dispatch(app.SetSidebarWidthCmd{Width: theme.SidebarDefault})
					return
				}
				startX = ev.Window.X
				startW = proj.SidebarWidth.Peek()
				dragging.Set(true)
			case ui.PointerMove:
				if !dragging.Peek() {
					return
				}
				maxW := theme.SidebarMax
				if ws := winSize.Peek().Width; ws > 0 {
					avail := ws - theme.ContentMin - theme.IslandMargin*2 - theme.IslandGap
					maxW = min(maxW, max(theme.SidebarMin, avail))
				}
				next := min(maxW, max(theme.SidebarMin, startW+(ev.Window.X-startX)))
				proj.Ctrl.Dispatch(app.SetSidebarWidthCmd{Width: next})
			case ui.PointerRelease, ui.PointerCancel:
				dragging.Set(false)
			}
		}).
		Style(
			s.Width(theme.IslandGap),
			s.Height(s.Fill),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorResizeEW),
		).
		Children(func() {
			// 静止时隐形，悬停呈现柔和弱灰条，拖动时以强调色全不透明显示（避免 GroupHover 压过拖动高亮）。
			ui.Show(dragging, func() {
				ui.Box().Style(
					s.Width(2),
					s.Height(s.Fill),
					s.Margin(theme.RadiusIsland, 0),
					s.Radius(1),
					s.Background(s.Palette.Accent),
				)
			}, func() {
				ui.Box().Style(
					s.Width(2),
					s.Height(s.Fill),
					s.Margin(theme.RadiusIsland, 0),
					s.Radius(1),
					s.Opacity(0),
					s.GroupHover(s.Opacity(0.55)),
					s.Dynamic(func() s.Attr {
						return s.Background(paletteOf(c).TextDim)
					}),
				)
			})
		})
}

func sidebarButtonLeft(tb ui.TitleBar) float32 {
	if tb.Left > 0 {
		// 红绿灯右侧留出呼吸间距，使图标与红绿灯节奏呼应（参考 Winc）。
		return tb.Left + 12
	}
	return theme.IslandMargin + 10
}

func renderOnboarding(proj *Projection, titleBar ui.Reader[ui.TitleBar]) {
	c := ui.Current()
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Padding(24),
	).Children(func() {
		ui.Box().DragWindow().Style(
			s.Position(s.Absolute),
			s.Top(0),
			s.Left(0),
			s.Right(0),
			s.Dynamic(func() s.Attr {
				h := max(titleBar.Get().Height, theme.TopLeftChromeH)
				return s.Height(h)
			}),
		)

		ui.Column().Style(
			s.Width(420),
			s.MaxWidth(s.Percent(100)),
			s.Padding(28),
			s.Gap(18),
			s.Radius(theme.RadiusCard),
			s.Background(s.Palette.Surface),
			s.Dynamic(func() s.Attr {
				p := paletteOf(c)
				return s.Of(
					s.BorderWidth(1),
					s.BorderColor(p.PopupBorder),
					s.Shadow(s.BoxShadow{Y: 6, Blur: 22, Color: p.Shadow}),
				)
			}),
		).Children(func() {
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Icon(theme.IconVault.StaticSVG()).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.Accent))
				ui.Column().Style(s.Gap(2)).Children(func() {
					ui.Text("Cella").Style(s.FontSize(18), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					ui.Text("本地优先个人知识库").Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted))
				})
			})

			ui.Text("选择一个本地文件夹作为知识库目录，所有笔记与配置均以开放文件保留在本机").Style(
				s.FontSize(theme.FontUIRegular),
				s.LineHeight(theme.LineUIRegular),
				s.TextColor(s.Palette.TextMuted),
			)

			ui.ButtonBase().
				Label("打开或新建知识库").
				OnClick(func() {
					if proj.Actions.PickVaultFolder != nil {
						proj.Actions.PickVaultFolder()
					}
				}).
				Style(
					s.Height(36),
					s.Padding(0, 14),
					s.Radius(theme.RadiusRow),
					s.Background(s.Palette.Accent),
					s.TextColor(s.Palette.AccentText),
					s.FontWeight(s.Medium),
					s.Hover(s.Background(s.Palette.AccentHover)),
					s.Pressed(s.Background(s.Palette.AccentPressed)),
				).
				Children(func() {
					ui.Text("打开本地知识库文件夹")
				})

			ui.Show(func() bool { return len(proj.RecentVaults.Get()) > 0 }, func() {
				ui.Column().Style(s.Gap(6)).Children(func() {
					ui.Text("最近打开").Style(s.FontSize(theme.FontUISmall), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
					ui.For(proj.RecentVaults, func(dir string) string { return dir }, func(dir string) {
						name := filepath.Base(dir)
						ui.ButtonBase().
							Label(name).
							OnClick(func() {
								proj.Ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
							}).
							Style(
								s.Width(s.Fill),
								s.Padding(6, 8),
								s.Radius(theme.RadiusRow),
								s.Gap(8),
								s.Align(s.Center),
								s.Justify(s.Start),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								renderVaultBadge(proj, func() string { return name }, 20)
								ui.Column().Style(s.Gap(1), s.MinWidth(0)).Children(func() {
									ui.Text(name).Style(s.FontSize(theme.FontUIRegular), s.TextColor(s.Palette.Text), s.SingleLine(true))
									ui.Text(dir).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
								})
							})
					})
				})
			})
		})
	})
}
