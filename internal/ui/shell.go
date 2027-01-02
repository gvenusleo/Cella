package ui

import (
	"math"
	"path/filepath"
	"time"

	"cella/internal/app"
	"cella/internal/core/config"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// 对齐 Winc SIDEBAR_ANIMATION（200ms 三次缓出）与键盘步进。
	sidebarAnimDuration = 200 * time.Millisecond
	sidebarKeyStep      = float32(10)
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
		// 以最小侧栏宽而非已保存宽判别，避免大屏保存较宽侧栏后缩窄窗口被锁死收起。
		effectiveSidebarOpen := ui.NewMemo(func() bool {
			if !proj.VaultOpen.Get() || !proj.SidebarOpen.Get() {
				return false
			}
			w := winSize.Get().Width
			if w <= 0 {
				return true
			}
			need := minSidebarWidth(titleBar.Get()) + theme.ContentMin + theme.IslandMargin*2 + theme.IslandGap
			return w >= need
		})

		// 右侧检视抽屉严格区分持久化偏好（InspectorOpen）与窄窗派生可见态（InspectorVisible）：
		// 按侧栏当前受限宽度扣除可用余量，确保内容区永不跌破 CONTENT_MIN 且顶栏标签不与系统按钮重叠；
		// 空间不足时优先自动隐藏检视抽屉而不覆写偏好，恢复宽度后自动还原（docs/ui.md §2.3）。
		effectiveInspectorOpen := ui.NewMemo(func() bool {
			if !proj.VaultOpen.Get() || !proj.InspectorOpen.Get() {
				return false
			}
			w := winSize.Get().Width
			if w <= 0 {
				return true
			}
			tb := titleBar.Get()
			need := theme.ContentMin + minInspectorWidth(tb) + theme.IslandMargin*2 + theme.IslandGap
			if effectiveSidebarOpen.Get() {
				minW := minSidebarWidth(tb)
				maxW := maxSidebarWidth(w, minW)
				curSideW := min(max(proj.SidebarWidth.Get(), minW), maxW)
				need += curSideW + theme.IslandGap
			}
			return w >= need
		})

		// 侧栏收起或因窄窗折叠时立即关闭锚定在侧栏上的浮层，避免滑移途中悬空或在重开时复活。
		ui.Watch(effectiveSidebarOpen.Get, func(open, _ bool) {
			if !open {
				proj.DismissSidebarPopups()
			}
		})

		registerWindowShortcuts(proj)

		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Palette.Background),
		).Children(func() {
			ui.Show(proj.VaultOpen, func() {
				renderWorkspaceShell(proj, winSize, titleBar, effectiveSidebarOpen, effectiveInspectorOpen)
			}, func() {
				renderOnboarding(proj, titleBar)
			})

			renderUnifiedSearchPalette(proj, winSize)
			renderRenameDialog(proj, winSize)
			renderNewFolderDialog(proj, winSize)
			renderPendingPrompt(proj)
		})
	}
}

func openSettingsWindow(proj *Projection, tab string) {
	proj.DismissSidebarPopups()
	proj.Ctrl.Dispatch(app.SetSettingsOpenCmd{Open: true, Tab: tab})
	if proj.Actions.OpenSettingsWindow != nil {
		proj.Actions.OpenSettingsWindow(tab)
	}
}

func registerWindowShortcuts(proj *Projection) {
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdToggleSidebar)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBackslash, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdToggleInspector)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeySlash, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdToggleSourceMode)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		if !proj.HasBlockingDialog() {
			openSettingsWindow(proj, "")
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyP, func() {
		if proj.VaultOpen.Peek() && !proj.HasBlockingDialog() {
			proj.OpenPicker(PickerModeQuickOpen)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyP, func() {
		if proj.VaultOpen.Peek() && !proj.HasBlockingDialog() {
			proj.OpenPicker(PickerModeCommands)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyF, func() {
		if proj.VaultOpen.Peek() && !proj.HasBlockingDialog() {
			proj.OpenPicker(PickerModeSearch)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.OpenFindInActivePane(false)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyF, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.OpenFindInActivePane(true)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyG, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.StepFindInPane(proj.ActivePane(), 1)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyG, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.StepFindInPane(proj.ActivePane(), -1)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdNewNote)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyS, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.Ctrl.Dispatch(app.SaveDocCmd{})
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyD, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdSplitHorizontal)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyD, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdSplitVertical)
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyW, func() {
		if proj.VaultOpen.Peek() && !proj.HasModalOverlay() {
			proj.RunCommand(app.CmdCloseTab)
		}
	})

	// ⌘⇧[ / ⌘⇧] 切换上一/下一标签。
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() {
		if !proj.HasModalOverlay() {
			cycleTab(proj, -1)
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() {
		if !proj.HasModalOverlay() {
			cycleTab(proj, 1)
		}
	})

	// ⌘1–⌘9 快速定位第 N 个标签（⌘9 在标签数大于 9 时跳至最后一个）。
	numKeys := [9]ui.Key{
		ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5,
		ui.Key6, ui.Key7, ui.Key8, ui.Key9,
	}
	for i, k := range numKeys {
		ui.Shortcut(ui.Cmd, k, func() {
			if !proj.VaultOpen.Peek() || proj.HasModalOverlay() {
				return
			}
			ap := proj.ActivePane()
			if ap == nil {
				return
			}
			tabs := ap.Tabs.Peek()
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
				PaneID: ap.ID,
				TabID:  tabs[target].ID,
			})
		})
	}
}

func cycleTab(proj *Projection, delta int) {
	if !proj.VaultOpen.Peek() {
		return
	}
	ap := proj.ActivePane()
	if ap == nil {
		return
	}
	tabs := ap.Tabs.Peek()
	if len(tabs) < 2 {
		return
	}
	cur := ap.ActiveIdx.Peek()
	if cur < 0 {
		cur = 0
	}
	next := (cur + delta + len(tabs)) % len(tabs)
	proj.Ctrl.Dispatch(app.ActivateTabCmd{
		PaneID: ap.ID,
		TabID:  tabs[next].ID,
	})
}

// minSidebarWidth 计算当前窗口系统标题栏布局下侧栏的最小安全宽度，
// 保障 Linux 等左侧系统按钮较宽桌面下固定侧栏按钮与顶栏右侧「过滤/更多」按钮（62 DIP）不重叠；
// macOS（tb.Left=78）与 Windows（tb.Left=0）下精确等于 theme.SidebarMin（180 DIP）。
func minSidebarWidth(tb ui.TitleBar) float32 {
	const rightActionsW = float32(26 + 2 + 26 + 8)
	const minGap = float32(6)
	need := sidebarButtonLeft(tb) + theme.SidebarBtnSize + minGap + rightActionsW - theme.IslandMargin
	return max(theme.SidebarMin, float32(math.Ceil(float64(need))))
}

func maxSidebarWidth(winW, minW float32) float32 {
	maxW := max(minW, theme.SidebarMax)
	if winW > 0 {
		// 向下取整防止分数 DIP 窗宽下四舍五入后超出可用余量。
		avail := float32(math.Floor(float64(winW - theme.ContentMin - theme.IslandMargin*2 - theme.IslandGap)))
		if avail < maxW {
			maxW = max(minW, avail)
		}
	}
	return maxW
}

// minInspectorWidth 计算当前窗口系统标题栏布局下右侧检视抽屉的最小安全宽度，
// 保障 Windows/Linux 右侧系统窗口按钮（tb.Right）与顶部「大纲 / 反链 / 信息」分段标签绝不重叠；
// macOS（tb.Right=0）下精确等于 theme.InspectorMin（220 DIP）。
func minInspectorWidth(tb ui.TitleBar) float32 {
	const leftPadAndTabs = float32(10 + 144 + 12)
	rightPad := float32(10)
	if tb.Right > 0 {
		rightPad = max(rightPad, tb.Right+6-theme.IslandMargin)
	}
	return max(theme.InspectorMin, float32(math.Ceil(float64(leftPadAndTabs+rightPad))))
}

func maxInspectorWidth(winW, minW, sidebarReserve float32) float32 {
	maxW := max(minW, theme.InspectorMax)
	if winW > 0 {
		avail := float32(math.Floor(float64(winW - sidebarReserve - theme.ContentMin - theme.IslandMargin*2 - theme.IslandGap)))
		if avail < maxW {
			maxW = max(minW, avail)
		}
	}
	return maxW
}

func renderWorkspaceShell(
	proj *Projection,
	winSize ui.Reader[ui.Size],
	titleBar ui.Reader[ui.TitleBar],
	effectiveSidebarOpen *ui.Memo[bool],
	effectiveInspectorOpen *ui.Memo[bool],
) {
	c := ui.Current()
	clampedW := ui.NewMemo(func() float32 {
		minW := minSidebarWidth(titleBar.Get())
		maxW := maxSidebarWidth(winSize.Get().Width, minW)
		return min(max(proj.SidebarWidth.Get(), minW), maxW)
	})

	// 记录收起前瞬间的侧栏展示宽度，保证拖窄触发自动收起并还原保存宽度时，正在进行的关闭动画仍从当前宽度顺滑滑出。
	lastOpenW := clampedW.Peek()
	ui.Watch(func() float32 {
		if effectiveSidebarOpen.Get() {
			return clampedW.Get()
		}
		return -1
	}, func(w, _ float32) {
		if w > 0 {
			lastOpenW = w
		}
	})

	slideW := ui.NewMemo(func() float32 {
		if effectiveSidebarOpen.Get() {
			return clampedW.Get()
		}
		return lastOpenW
	})

	// 对齐 Winc 侧栏动效：200ms 三次缓出，支持中途打断反向、系统 ReduceMotion 与测试 DisableAnimations。
	shown := ui.AnimateTo(func() float32 {
		if effectiveSidebarOpen.Get() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: sidebarAnimDuration, Ease: ui.EaseOut})

	slotW := ui.NewMemo(func() float32 {
		fullW := float32(math.Round(float64(slideW.Get())))
		return float32(math.Round(float64((fullW + theme.IslandGap) * shown.Get())))
	})

	sidebarHidden := ui.NewMemo(func() bool {
		return !effectiveSidebarOpen.Get() && shown.Settled()
	})

	dragging := ui.NewSignal(false)
	splitterHidden := ui.NewMemo(func() bool {
		// 拖拽途中保持热区挂载以维持指针捕获，使拖入自动收起阈值后未松手前仍可拖回重开（对齐 Winc）。
		if dragging.Get() {
			return false
		}
		return !effectiveSidebarOpen.Get() || !shown.Settled()
	})

	// 右侧检视抽屉与左侧栏岛完全对称：200ms 三次缓出、不挤压文字、左缘 6 DIP 隐形调宽热区。
	clampedInspW := ui.NewMemo(func() float32 {
		minW := minInspectorWidth(titleBar.Get())
		sidebarReserve := float32(0)
		if effectiveSidebarOpen.Get() {
			sidebarReserve = clampedW.Get() + theme.IslandGap
		}
		maxW := maxInspectorWidth(winSize.Get().Width, minW, sidebarReserve)
		return min(max(proj.InspectorWidth.Get(), minW), maxW)
	})
	lastOpenInspW := clampedInspW.Peek()
	ui.Watch(func() float32 {
		if effectiveInspectorOpen.Get() {
			return clampedInspW.Get()
		}
		return -1
	}, func(w, _ float32) {
		if w > 0 {
			lastOpenInspW = w
		}
	})
	slideInspW := ui.NewMemo(func() float32 {
		if effectiveInspectorOpen.Get() {
			return clampedInspW.Get()
		}
		return lastOpenInspW
	})
	inspShown := ui.AnimateTo(func() float32 {
		if effectiveInspectorOpen.Get() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: sidebarAnimDuration, Ease: ui.EaseOut})
	inspectorSlotW := ui.NewMemo(func() float32 {
		fullW := float32(math.Round(float64(slideInspW.Get())))
		return float32(math.Round(float64((fullW + theme.IslandGap) * inspShown.Get())))
	})
	inspectorHidden := ui.NewMemo(func() bool {
		return !effectiveInspectorOpen.Get() && inspShown.Settled()
	})

	inspDragging := ui.NewSignal(false)
	inspSplitterHidden := ui.NewMemo(func() bool {
		if inspDragging.Get() {
			return false
		}
		return !effectiveInspectorOpen.Get() || !inspShown.Settled()
	})
	var (
		inspDragStartX      float32
		inspDragStartW      float32
		inspCollapsedByDrag bool
	)
	cancelInspDrag := func() {
		if !inspDragging.Peek() {
			return
		}
		inspDragging.Set(false)
		if inspCollapsedByDrag {
			inspCollapsedByDrag = false
			if inspDragStartW != proj.InspectorWidth.Peek() {
				proj.Ctrl.Dispatch(app.SetInspectorWidthCmd{Width: inspDragStartW})
			}
		}
	}
	ui.Watch(proj.InspectorOpen.Get, func(open, _ bool) {
		if inspDragging.Peek() && open == inspCollapsedByDrag {
			cancelInspDrag()
		}
	})

	var (
		dragStartX      float32
		dragStartW      float32
		collapsedByDrag bool
	)

	cancelDrag := func() {
		if !dragging.Peek() {
			return
		}
		dragging.Set(false)
		if collapsedByDrag {
			collapsedByDrag = false
			if dragStartW != proj.SidebarWidth.Peek() {
				proj.Ctrl.Dispatch(app.SetSidebarWidthCmd{Width: dragStartW})
			}
		}
	}

	// 拖拽途中若经由 ⌘\ 或固定按钮外部切换侧栏（此时 open 与 !collapsedByDrag 相反），
	// 或窗口失活，及时终止拖拽状态防残留隐形热区。
	ui.Watch(proj.SidebarOpen.Get, func(open, _ bool) {
		if dragging.Peek() && open == collapsedByDrag {
			cancelDrag()
		}
	})
	ui.Watch(c.WindowActive().Get, func(active, _ bool) {
		if !active {
			cancelDrag()
			cancelInspDrag()
		}
	})

	// 顶层相对容器承载齐平双岛、隐形分隔热区与左上角绝对定位的固定侧栏按钮。
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Position(s.Relative),
	).Children(func() {
		// 固定侧栏收放按钮：无论侧栏展开、收起或动画途中，位置始终纹丝不动，垂直居中于 40 DIP 顶栏带。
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

		// 悬浮双岛主体：侧栏保持完整内部宽度整体左滑裁切，不挤压文字；内容岛随槽宽同步舒展。
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(theme.IslandMargin),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.Box().Style(
				s.Height(s.Fill),
				s.NoShrink(true),
				s.Overflow(s.Clip),
				s.Position(s.Relative),
				s.Dynamic(func() s.Attr {
					return s.Width(slotW.Get())
				}),
			).Children(func() {
				ui.Box().
					Hidden(sidebarHidden).
					Style(
						s.Position(s.Absolute),
						s.Top(0),
						s.Bottom(0),
						s.Dynamic(func() s.Attr {
							fullW := float32(math.Round(float64(slideW.Get())))
							x := slotW.Get() - (fullW + theme.IslandGap)
							return s.Of(s.Width(fullW), s.Left(x))
						}),
					).
					Children(func() {
						renderSidebarIsland(proj, effectiveSidebarOpen)
					})
			})

			renderWorkspacePanes(proj, winSize, titleBar, slotW, inspectorSlotW)

			// 右侧按需检视抽屉岛：向右滑出裁切，保持内部完整宽度不挤压文字。
			ui.Box().Style(
				s.Height(s.Fill),
				s.NoShrink(true),
				s.Overflow(s.Clip),
				s.Position(s.Relative),
				s.Dynamic(func() s.Attr {
					return s.Width(inspectorSlotW.Get())
				}),
			).Children(func() {
				ui.Box().
					Hidden(inspectorHidden).
					Style(
						s.Position(s.Absolute),
						s.Top(0),
						s.Bottom(0),
						s.Left(theme.IslandGap),
						s.Dynamic(func() s.Attr {
							fullW := float32(math.Round(float64(slideInspW.Get())))
							return s.Width(fullW)
						}),
					).
					Children(func() {
						renderInspectorIsland(proj, titleBar)
					})
			})
		})

		// 6 DIP 隐形分隔热区（对齐 Winc）：悬停与拖动仅切水平缩放光标，不绘制竖线；
		// 双击复位 248 DIP（theme.SidebarDefault），向左拖过最小宽度一半自动收起并在松手后恢复拖拽前宽度，
		// 未松手前拖回阈值以上则平滑重开。
		ui.Box().
			Hidden(splitterHidden).
			Focusable().
			Role(ui.RoleSplitter).
			Label("调整侧栏宽度").
			OnFocus(func(focused bool) {
				if !focused {
					cancelDrag()
				}
			}).
			OnKey(func(ev ui.KeyEvent) bool {
				if ev.Mods != 0 {
					return false
				}
				var delta float32
				switch ev.Key {
				case ui.KeyLeft:
					delta = -sidebarKeyStep
				case ui.KeyRight:
					delta = sidebarKeyStep
				default:
					return false
				}
				minW := minSidebarWidth(titleBar.Peek())
				maxW := maxSidebarWidth(winSize.Peek().Width, minW)
				nextW := min(max(clampedW.Peek()+delta, minW), maxW)
				if nextW != proj.SidebarWidth.Peek() {
					proj.Ctrl.Dispatch(app.SetSidebarWidthCmd{Width: nextW})
				}
				return true
			}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Button != 0 {
					if ev.Kind == ui.PointerPress {
						cancelDrag()
					}
					return
				}
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Clicks == 2 {
						proj.Ctrl.Dispatch(app.SetSidebarWidthCmd{Width: theme.SidebarDefault})
						return
					}
					dragStartX = ev.Window.X
					dragStartW = clampedW.Peek()
					collapsedByDrag = false
					dragging.Set(true)
				case ui.PointerMove:
					if !dragging.Peek() {
						return
					}
					minW := minSidebarWidth(titleBar.Peek())
					rawW := dragStartW + (ev.Window.X - dragStartX)
					if rawW < minW/2 {
						if !collapsedByDrag {
							collapsedByDrag = true
							if proj.SidebarOpen.Peek() {
								proj.Ctrl.Dispatch(app.ToggleSidebarCmd{})
							}
						}
						return
					}
					if collapsedByDrag {
						collapsedByDrag = false
						if !proj.SidebarOpen.Peek() {
							proj.Ctrl.Dispatch(app.ToggleSidebarCmd{})
						}
					}
					maxW := maxSidebarWidth(winSize.Peek().Width, minW)
					nextW := float32(math.Round(float64(min(max(rawW, minW), maxW))))
					if nextW != proj.SidebarWidth.Peek() {
						proj.Ctrl.Dispatch(app.SetSidebarWidthCmd{Width: nextW})
					}
				case ui.PointerRelease, ui.PointerCancel:
					cancelDrag()
				}
			}).
			Style(
				s.Position(s.Absolute),
				s.ZIndex(5),
				s.Top(theme.IslandMargin),
				s.Bottom(theme.IslandMargin),
				s.Width(theme.IslandGap),
				s.Cursor(s.CursorResizeEW),
				s.Dynamic(func() s.Attr {
					fullW := float32(math.Round(float64(clampedW.Get())))
					return s.Left(theme.IslandMargin + fullW)
				}),
			)

		// 右侧检视抽屉左缘 6 DIP 隐形分隔热区：悬停切水平缩放光标，双击复位 260 DIP，右拖过窄自动收起。
		ui.Box().
			Hidden(inspSplitterHidden).
			Focusable().
			Role(ui.RoleSplitter).
			Label("调整检视抽屉宽度").
			OnFocus(func(focused bool) {
				if !focused {
					cancelInspDrag()
				}
			}).
			OnKey(func(ev ui.KeyEvent) bool {
				if ev.Mods != 0 {
					return false
				}
				var delta float32
				switch ev.Key {
				case ui.KeyLeft:
					delta = sidebarKeyStep
				case ui.KeyRight:
					delta = -sidebarKeyStep
				default:
					return false
				}
				minW := minInspectorWidth(titleBar.Peek())
				sidebarReserve := float32(0)
				if effectiveSidebarOpen.Peek() {
					sidebarReserve = clampedW.Peek() + theme.IslandGap
				}
				maxW := maxInspectorWidth(winSize.Peek().Width, minW, sidebarReserve)
				nextW := min(max(clampedInspW.Peek()+delta, minW), maxW)
				if nextW != proj.InspectorWidth.Peek() {
					proj.Ctrl.Dispatch(app.SetInspectorWidthCmd{Width: nextW})
				}
				return true
			}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Button != 0 {
					if ev.Kind == ui.PointerPress {
						cancelInspDrag()
					}
					return
				}
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Clicks == 2 {
						proj.Ctrl.Dispatch(app.SetInspectorWidthCmd{Width: theme.InspectorDefault})
						return
					}
					inspDragStartX = ev.Window.X
					inspDragStartW = clampedInspW.Peek()
					inspCollapsedByDrag = false
					inspDragging.Set(true)
				case ui.PointerMove:
					if !inspDragging.Peek() {
						return
					}
					minW := minInspectorWidth(titleBar.Peek())
					rawW := inspDragStartW - (ev.Window.X - inspDragStartX)
					if rawW < minW/2 {
						if !inspCollapsedByDrag {
							inspCollapsedByDrag = true
							if proj.InspectorOpen.Peek() {
								proj.Ctrl.Dispatch(app.ToggleInspectorCmd{})
							}
						}
						return
					}
					if inspCollapsedByDrag {
						inspCollapsedByDrag = false
						if !proj.InspectorOpen.Peek() {
							proj.Ctrl.Dispatch(app.ToggleInspectorCmd{})
						}
					}
					sidebarReserve := float32(0)
					if effectiveSidebarOpen.Peek() {
						sidebarReserve = clampedW.Peek() + theme.IslandGap
					}
					maxW := maxInspectorWidth(winSize.Peek().Width, minW, sidebarReserve)
					nextW := float32(math.Round(float64(min(max(rawW, minW), maxW))))
					if nextW != proj.InspectorWidth.Peek() {
						proj.Ctrl.Dispatch(app.SetInspectorWidthCmd{Width: nextW})
					}
				case ui.PointerRelease, ui.PointerCancel:
					cancelInspDrag()
				}
			}).
			Style(
				s.Position(s.Absolute),
				s.ZIndex(5),
				s.Top(theme.IslandMargin),
				s.Bottom(theme.IslandMargin),
				s.Width(theme.IslandGap),
				s.Cursor(s.CursorResizeEW),
				s.Dynamic(func() s.Attr {
					fullW := float32(math.Round(float64(clampedInspW.Get())))
					return s.Right(theme.IslandMargin + fullW)
				}),
			)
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
								ui.Icon(theme.IconVault.StaticSVG()).Style(
									s.Width(15),
									s.Height(15),
									s.TextColor(s.Palette.TextMuted),
									s.NoShrink(true),
								)
								ui.Column().Style(s.Gap(1), s.MinWidth(0)).Children(func() {
									ui.Text(name).Style(s.FontSize(theme.FontUIRegular), s.TextColor(s.Palette.Text), s.SingleLine(true))
									ui.Text(shortenHomePath(dir)).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
								})
							})
					})
				})
			})
		})
	})
}
