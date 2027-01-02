package ui

import (
	"fmt"
	"slices"

	"cella/internal/app"
	"cella/internal/core/workspace"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderPaneIsland 渲染单个独立的内容圆角岛（10 DIP 圆角，无外框，docs/ui.md §2.1 & §5.2）。
func renderPaneIsland(
	proj *Projection,
	pp *PaneProjection,
	layoutMemo *ui.Memo[workspace.LayoutResult],
	winSize ui.Reader[ui.Size],
	titleBar ui.Reader[ui.TitleBar],
	sidebarSlotW *ui.Memo[float32],
	inspectorSlotW *ui.Memo[float32],
) {
	ui.Column().
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && proj.ActivePaneID.Peek() != pp.ID {
				proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: pp.ID})
			}
		}).
		Style(
			s.Position(s.Absolute),
			s.Radius(theme.RadiusIsland),
			s.Background(s.Palette.Surface),
			s.Overflow(s.Clip),
			s.Dynamic(func() s.Attr {
				r, ok := layoutMemo.Get().RectOf(pp.ID)
				if !ok {
					return s.Of(s.Width(0), s.Height(0))
				}
				return s.Of(s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H))
			}),
		).
		Children(func() {
			renderPaneTopBar(proj, pp, layoutMemo, winSize, titleBar, sidebarSlotW, inspectorSlotW)
			renderPaneStatusBanners(proj, pp, layoutMemo)
			renderPaneDocumentArea(proj, pp)
		})
}

func renderPaneTopBar(
	proj *Projection,
	pp *PaneProjection,
	layoutMemo *ui.Memo[workspace.LayoutResult],
	winSize ui.Reader[ui.Size],
	titleBar ui.Reader[ui.TitleBar],
	sidebarSlotW *ui.Memo[float32],
	inspectorSlotW *ui.Memo[float32],
) {
	c := ui.Current()
	suppressTabChange := false
	var topBarEl ui.Element
	var listEl ui.Element
	tabEls := make(map[workspace.TabID]ui.Element)
	insertBarX := ui.NewSignal(float32(-1))

	computeTabInsertPos := func(at ui.Point) (int, float32) {
		items := pp.Tabs.Peek()
		topB := topBarEl.Bounds()
		listB := listEl.Bounds()
		clampBarX := func(x float32) float32 {
			if listB.W > 0 {
				lo := max(float32(2), listB.X-topB.X)
				hi := max(lo, listB.X+listB.W-topB.X-2)
				return min(max(x, lo), hi)
			}
			return max(2, x)
		}
		if len(items) == 0 {
			return 0, clampBarX(theme.TabInset)
		}
		var lastRight float32
		foundAny := false
		for i, item := range items {
			el, ok := tabEls[item.ID]
			if !ok || !el.Valid() {
				continue
			}
			b := el.Bounds()
			if b.W <= 0 {
				continue
			}
			// 标签栏横向滚动溢出时跳过完全被视口裁切的离屏标签，并把指示线钳制在标签列表可视范围内。
			if listB.W > 0 && (b.X+b.W <= listB.X+1 || b.X >= listB.X+listB.W-1) {
				continue
			}
			foundAny = true
			lastRight = b.X + b.W
			if at.X < b.X+b.W/2 {
				return i, clampBarX(b.X - topB.X - theme.TabGap/2 - 1)
			}
		}
		if !foundAny {
			return len(items), clampBarX(theme.TabInset)
		}
		return len(items), clampBarX(lastRight - topB.X + theme.TabGap/2)
	}

	// 顶栏与正文共享 card 底色，下方不绘制横贯分隔线，使写作视野浑然一体（参考 Winc）。
	topBar := ui.Row().
		Ref(&topBarEl).
		Style(
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.Height(theme.TopBarHeight),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Gap(theme.TabGap),
			s.Dynamic(func() s.Attr {
				tb := titleBar.Get()
				r, _ := layoutMemo.Get().RectOf(pp.ID)
				cw := max(0, winSize.Get().Width-theme.IslandMargin*2-sidebarSlotW.Get()-inspectorSlotW.Get())

				// 仅左上角顶排岛参与固定侧栏按钮避让；其余拆出岛保持标准 TabInset（7 DIP）。
				leftPad := theme.TabInset
				if r.Y < 1 && r.X < 1 {
					mainX := theme.IslandMargin + sidebarSlotW.Get()
					btnRight := sidebarButtonLeft(tb) + theme.SidebarBtnSize
					leftPad = max(theme.TabInset, btnRight+theme.SidebarBtnGap-mainX)
				}

				// 最右上角顶排岛在抽屉收起或滑动过程中连续插值避让 Windows/Linux 右侧系统窗口按钮，无跳变。
				rightPad := float32(8)
				if r.Y < 1 && tb.Right > 0 && (cw <= 0 || r.X+r.W >= cw-1) {
					rightPad = max(rightPad, tb.Right+6-theme.IslandMargin-inspectorSlotW.Get())
				}
				return s.Padding(0, rightPad, 0, leftPad)
			}),
		)

	topBar.
		OnDragOver(func(_ tabDragPayload, over bool) {
			if !over {
				insertBarX.Set(-1)
			}
		}).
		OnDragMove(func(_ tabDragPayload, at ui.Point) {
			_, bx := computeTabInsertPos(at)
			insertBarX.Set(bx)
		}).
		OnDrop(func(v tabDragPayload, at ui.Point) {
			insertBarX.Set(-1)
			insertIdx, _ := computeTabInsertPos(at)
			if v.FromPane == pp.ID {
				items := pp.Tabs.Peek()
				fromIdx := slices.IndexFunc(items, func(it *TabItem) bool { return it.ID == v.TabID })
				if fromIdx < 0 {
					return
				}
				toIdx := insertIdx
				if toIdx > fromIdx {
					toIdx--
				}
				if toIdx != fromIdx {
					proj.Ctrl.Dispatch(app.ReorderTabCmd{
						PaneID:  pp.ID,
						FromIdx: fromIdx,
						ToIdx:   toIdx,
					})
				}
				return
			}
			proj.Ctrl.Dispatch(app.MoveTabToPaneCmd{
				FromPane:  v.FromPane,
				TabID:     v.TabID,
				ToPane:    pp.ID,
				InsertIdx: insertIdx,
			})
		})

	topBar.Children(func() {
		tabs := ui.TabsBase(pp.ActiveIdx)
		tabs.OnClose(func(i int) {
			items := pp.Tabs.Peek()
			if i < 0 || i >= len(items) {
				return
			}
			tabID := items[i].ID
			// MyGo 在 OnClose 返回后总会改写 pp.ActiveIdx 并触发 tabs.List.OnChange；
			// 无论关闭干净标签还是脏标签，统一抑制此次合成 OnChange，避免关闭非活动窗格标签时误抢占 ActivePane，
			// 或关闭脏标签挂起时提前改写活动下标。
			suppressTabChange = true
			proj.Ctrl.Dispatch(app.CloseTabCmd{
				PaneID: pp.ID,
				TabID:  tabID,
			})
			c.Post(func() {
				suppressTabChange = false
				proj.Sync()
			})
		})

		tabs.List.Ref(&listEl).OnChange(func() {
			if suppressTabChange {
				suppressTabChange = false
				return
			}
			idx := pp.ActiveIdx.Peek()
			items := pp.Tabs.Peek()
			if idx < 0 || idx >= len(items) {
				return
			}
			if p := proj.Ctrl.Workspace().FindPane(pp.ID); p != nil {
				if cur := p.ActiveTab(); cur != nil && cur.ID == items[idx].ID && proj.ActivePaneID.Peek() == pp.ID {
					return
				}
			}
			proj.Ctrl.Dispatch(app.ActivateTabCmd{
				PaneID: pp.ID,
				TabID:  items[idx].ID,
			})
		}).Style(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(theme.TabGap),
			s.Overflow(s.ScrollX),
			s.MinWidth(0),
			s.NoShrink(false),
			s.Shrink(1),
		).Scrollbars(false).Children(func() {
			ui.For(pp.Tabs, func(item *TabItem) workspace.TabID { return item.ID }, func(item *TabItem) {
				isActive := func() bool {
					return pp.DocPath.Get() == item.DocPath.Get()
				}
				isPaneFocused := func() bool {
					return proj.ActivePaneID.Get() == pp.ID || len(proj.Panes.Get()) <= 1
				}
				hasStatusDot := func() bool {
					return item.Conflict.Get() != app.ConflictNone || item.Dirty.Get()
				}
				hideCloseByDefault := func() bool {
					return hasStatusDot() || !isActive()
				}
				showLeftDivider := func() bool {
					all := pp.Tabs.Get()
					idx := slices.Index(all, item)
					activeIdx := pp.ActiveIdx.Get()
					return idx > 0 && idx != activeIdx && idx-1 != activeIdx
				}

				var elRef ui.Element
				tabEl := tabs.Tab().
					Ref(&elRef).
					Group().
					Label(item.Title).
					Tooltip(item.DocPath).
					DragFrom(func() any {
						return tabDragPayload{
							FromPane: pp.ID,
							TabID:    item.ID,
							DocPath:  item.DocPath.Peek(),
						}
					}).
					DragStartDistance(4).
					DragLook(
						s.Opacity(0.92),
						s.Background(s.Palette.Surface),
						s.Radius(theme.RadiusTab),
						s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, 0.22)}),
					).
					OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind != ui.PointerPress {
							return
						}
						switch ev.Button {
						case 0:
							// 点击非活动窗格中已是该窗格活动态的标签时 TabsBase 不会触发 OnChange，主动同步窗格焦点。
							if proj.ActivePaneID.Peek() != pp.ID {
								proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: pp.ID})
							}
						case 2:
							// 中键点击快速关闭标签（保留 TabsBase 左键切换与 DragFrom 跨窗格拖拽）。
							proj.Ctrl.Dispatch(app.CloseTabCmd{
								PaneID: pp.ID,
								TabID:  item.ID,
							})
						}
					}).
					Style(
						s.Position(s.Relative),
						s.Height(theme.TabHeight),
						s.MinWidth(theme.TabWidthMin),
						s.MaxWidth(theme.TabWidthMax),
						s.Padding(0, 6, 0, 10),
						s.Radius(theme.RadiusTab),
						s.Align(s.Center),
						s.Gap(6),
						s.NoShrink(true),
						s.TextColor(s.Palette.TextMuted),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
						s.Dynamic(func() s.Attr {
							p := paletteOf(c)
							if isActive() {
								if isPaneFocused() {
									// Winc 风格：无外边框实底胶囊，活动窗格活动态保留强调底色不被 SurfaceHover 冲淡。
									return s.Of(
										s.Background(p.TabFill),
										s.TextColor(p.Text),
										s.Hover(s.Background(p.TabFill), s.TextColor(p.Text)),
									)
								}
								return s.Of(
									s.Background(p.Hover),
									s.TextColor(p.TextMuted),
									s.Hover(s.Background(p.TabFill), s.TextColor(p.Text)),
								)
							}
							return s.Attr{}
						}),
					).
					Children(func() {
						// 相邻两个未选中标签之间的 1×14 DIP 极淡竖线（参考 Winc top_bar.rs）。
						ui.Show(showLeftDivider, func() {
							ui.Box().Style(
								s.Position(s.Absolute),
								s.Left(-theme.TabGap/2-0.5),
								s.Top((theme.TabHeight-theme.TabDividerH)/2),
								s.Width(1),
								s.Height(theme.TabDividerH),
								s.GroupHover(s.Opacity(0)),
								s.Dynamic(func() s.Attr {
									return s.Background(paletteOf(c).TabDivider)
								}),
							)
						})

						// 左侧轻巧文件类型图标。
						ui.Dynamic(func() {
							renderFileKindIcon(item.DocPath.Get(), 13)
						})

						ui.Text(item.Title).Style(
							s.FontSize(theme.FontUIRegular),
							s.SingleLine(true),
							s.Grow(1),
							s.MinWidth(0),
						)

						// 未保存圆点、冲突标记与关闭按钮共用右侧同一 16×16 位置（docs/ui.md §5.2）。
						ui.Box().Style(
							s.Position(s.Relative),
							s.Width(16),
							s.Height(16),
							s.NoShrink(true),
						).Children(func() {
							ui.Show(hasStatusDot, func() {
								ui.Box().Style(
									s.Position(s.Absolute),
									s.Left(5),
									s.Top(5),
									s.Width(6),
									s.Height(6),
									s.Radius(3),
									s.Opacity(1),
									s.GroupHover(s.Opacity(0)),
									s.Dynamic(func() s.Attr {
										p := paletteOf(c)
										if item.Conflict.Get() != app.ConflictNone {
											return s.Background(p.Warning)
										}
										return s.Background(p.Accent)
									}),
								)
							})
							tabs.CloseButton().
								Label(func() string { return "关闭 " + item.Title.Get() }).
								Style(
									s.Position(s.Absolute),
									s.Left(0),
									s.Top(0),
									s.Width(16),
									s.Height(16),
									s.Radius(4),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.TextColor(s.Palette.TextMuted),
									s.When(hideCloseByDefault, s.Opacity(0)),
									s.GroupHover(s.Opacity(1)),
									s.Hover(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
								).
								Children(func() {
									ui.Icon(theme.IconClose.StaticSVG()).Style(s.Width(10), s.Height(10))
								})
						})
					})

				tabEls[item.ID] = elRef
				ui.OnCleanup(func() {
					delete(tabEls, item.ID)
				})

				tabEl.ContextMenu(func(m *ui.Menu) {
					m.Item("向右拆分").OnClick(func() {
						cw, ch := proj.ContentAreaSize()
						proj.Ctrl.Dispatch(app.SplitPaneCmd{
							AtPane:         pp.ID,
							Axis:           workspace.AxisHorizontal,
							InitialDocPath: item.DocPath.Peek(),
							ContentW:       cw,
							ContentH:       ch,
						})
					})
					m.Item("向下拆分").OnClick(func() {
						cw, ch := proj.ContentAreaSize()
						proj.Ctrl.Dispatch(app.SplitPaneCmd{
							AtPane:         pp.ID,
							Axis:           workspace.AxisVertical,
							InitialDocPath: item.DocPath.Peek(),
							ContentW:       cw,
							ContentH:       ch,
						})
					})
					m.Separator()
					m.Item("关闭标签").OnClick(func() {
						proj.Ctrl.Dispatch(app.CloseTabCmd{
							PaneID: pp.ID,
							TabID:  item.ID,
						})
					})
					if len(pp.Tabs.Peek()) > 1 {
						m.Item("关闭其他标签").OnClick(func() {
							proj.Ctrl.Dispatch(app.CloseTabsCmd{
								PaneID:    pp.ID,
								KeepTabID: item.ID,
							})
						})
					}
					m.Item("关闭全部标签").OnClick(func() {
						proj.Ctrl.Dispatch(app.CloseTabsCmd{
							PaneID: pp.ID,
						})
					})
					if len(proj.Panes.Peek()) > 1 {
						m.Item("关闭当前窗格").OnClick(func() {
							proj.Ctrl.Dispatch(app.ClosePaneCmd{PaneID: pp.ID})
						})
					}
					m.Separator()
					m.Item("在文件管理器中显示").OnClick(func() {
						proj.Ctrl.Dispatch(app.RevealDocCmd{DocPath: item.DocPath.Peek()})
					})
				})
			})
		})

		// 新建标签轻按钮（28×28，与侧栏开关按钮同尺寸，垂直居中于 40 DIP 顶栏）。
		newTabHovered := ui.NewSignal(false)
		ui.ButtonBase().
			Label("新建标签").
			Tooltip("新建笔记  "+ui.ShortcutText(ui.Cmd, ui.KeyN)).
			OnHover(newTabHovered.Set).
			OnClick(func() {
				if proj.ActivePaneID.Peek() != pp.ID {
					proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: pp.ID})
				}
				next := proj.Ctrl.NextAvailableNotePath("")
				proj.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
			}).
			Style(
				s.Width(theme.SidebarBtnSize),
				s.Height(theme.SidebarBtnSize),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
			).
			Children(func() {
				theme.IconPlus.View(theme.IconOptions{
					Size:       14,
					Color:      s.Palette.TextMuted,
					HoverColor: s.Palette.Text,
					Hovered:    newTabHovered,
				})
			})

		// 标签右侧空白区域原生可拖动窗口（docs/ui.md §2.1）。
		ui.Box().DragWindow().Style(
			s.Grow(1),
			s.MinWidth(24),
			s.Height(s.Fill),
		)

		// 窄窗降级隐藏窗格提示胶囊：仅在窗口缩窄致其余窗格暂隐时出现在活动窗格顶栏，点击即可切至隐藏窗格。
		ui.Show(func() bool {
			return proj.ActivePaneID.Get() == pp.ID && len(layoutMemo.Get().Hidden) > 0
		}, func() {
			ui.ButtonBase().
				Label("切换已暂隐窗格").
				Tooltip("窗口变窄已暂隐其余窗格，点击轮换切换").
				OnClick(func() {
					hidden := layoutMemo.Peek().Hidden
					if len(hidden) == 0 {
						return
					}
					// 按叶子顺序从当前活动窗格之后环形查找下一个已暂隐窗格，确保 3+ 窗格全部可达而非在两窗格间往返。
					ws := proj.Ctrl.Workspace()
					leaves := ws.Leaves()
					curIdx := slices.IndexFunc(leaves, func(l *workspace.LeafPane) bool { return l.ID == ws.ActivePane })
					target := hidden[0]
					if curIdx >= 0 && len(leaves) > 1 {
						for step := 1; step < len(leaves); step++ {
							cand := leaves[(curIdx+step)%len(leaves)].ID
							if slices.Contains(hidden, cand) {
								target = cand
								break
							}
						}
					}
					proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: target})
				}).
				Style(
					s.Height(theme.TabHeight),
					s.Padding(0, 8),
					s.Radius(theme.RadiusRow),
					s.Align(s.Center),
					s.NoShrink(true),
					s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					s.Pressed(s.Background(s.Palette.SurfacePressed)),
				).
				Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("+%d 窗格", len(layoutMemo.Get().Hidden))
					}).Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
				})
		})

		// 纯源码模式极简返回提示胶囊：仅在 ⌘/ 切入源码视图时浮现，平时零常驻按钮噪音。
		ui.Show(pp.SourceMode, func() {
			ui.ButtonBase().
				Label("退出源码模式").
				Tooltip("切回所见即所得  "+ui.ShortcutText(ui.Cmd, ui.KeySlash)).
				OnClick(func() {
					proj.Ctrl.Dispatch(app.ToggleViewModeCmd{PaneID: pp.ID})
				}).
				Style(
					s.Height(theme.TabHeight),
					s.Padding(0, 8),
					s.Radius(theme.RadiusRow),
					s.Align(s.Center),
					s.NoShrink(true),
					s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					s.Pressed(s.Background(s.Palette.SurfacePressed)),
				).
				Children(func() {
					ui.Text("源码").Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
				})
		})

		// 右侧轻操作：仅在文档有未保存修改时显示极简保存按钮。
		ui.Show(func() bool {
			return pp.DocPath.Get() != "" && pp.DocDirty.Get()
		}, func() {
			saveHovered := ui.NewSignal(false)
			ui.ButtonBase().
				Label("保存").
				Tooltip("保存  "+ui.ShortcutText(ui.Cmd, ui.KeyS)).
				OnHover(saveHovered.Set).
				OnClick(func() {
					proj.Ctrl.Dispatch(app.SaveDocCmd{DocPath: pp.DocPath.Peek()})
				}).
				Style(
					s.Height(theme.TabHeight),
					s.Padding(0, 8),
					s.Radius(theme.RadiusRow),
					s.Gap(5),
					s.Align(s.Center),
					s.NoShrink(true),
					s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					s.Pressed(s.Background(s.Palette.SurfacePressed)),
				).
				Children(func() {
					theme.IconSave.View(theme.IconOptions{
						Size:       13,
						Color:      s.Palette.TextMuted,
						HoverColor: s.Palette.Text,
						Hovered:    saveHovered,
					})
					ui.Text(func() string {
						if pp.DocSaving.Get() {
							return "保存中"
						}
						return "保存"
					}).Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
				})
		})

		// 仅最右上角顶排内容岛右端提供极简检视抽屉开关按钮（26×26，避免多窗格重复堆砌按钮）。
		isTopRightPane := func() bool {
			r, ok := layoutMemo.Get().RectOf(pp.ID)
			if !ok || r.Y >= 1 {
				return false
			}
			cw := max(0, winSize.Get().Width-theme.IslandMargin*2-sidebarSlotW.Get()-inspectorSlotW.Get())
			return cw <= 0 || r.X+r.W >= cw-1
		}
		ui.Show(isTopRightPane, func() {
			inspHovered := ui.NewSignal(false)
			ui.ButtonBase().
				Label("切换右侧检视抽屉").
				Tooltip("检视抽屉  "+ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyBackslash)).
				OnHover(inspHovered.Set).
				OnClick(func() {
					proj.Ctrl.Dispatch(app.ToggleInspectorCmd{})
				}).
				Style(
					s.Width(theme.SidebarBtnSize),
					s.Height(theme.SidebarBtnSize),
					s.Radius(theme.RadiusRow),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.NoShrink(true),
					s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					s.Pressed(s.Background(s.Palette.SurfacePressed)),
				).
				Children(func() {
					ui.Box().Style(s.ScaleX(-1)).Children(func() {
						theme.IconSidebar.View(theme.IconOptions{
							Size:       16,
							Color:      s.Palette.TextMuted,
							HoverColor: s.Palette.Text,
							Hovered:    inspHovered,
						})
					})
				})
		})

		// 标签栏拖拽重排/跨窗格移入时的 2 DIP 强调色插入指示竖线。
		ui.Show(func() bool { return insertBarX.Get() >= 0 }, func() {
			ui.Box().
				PassThrough(true).
				Style(
					s.Position(s.Absolute),
					s.ZIndex(9),
					s.Top((theme.TopBarHeight-20)/2),
					s.Width(2),
					s.Height(20),
					s.Radius(1),
					s.Dynamic(func() s.Attr {
						return s.Of(
							s.Left(insertBarX.Get()),
							s.Background(paletteOf(c).Accent),
						)
					}),
				)
		})
	})
}

func renderPaneStatusBanners(proj *Projection, pp *PaneProjection, layoutMemo *ui.Memo[workspace.LayoutResult]) {
	isPrimaryBannerPane := func() bool {
		r, ok := layoutMemo.Get().RectOf(pp.ID)
		return ok && r.X < 1 && r.Y < 1
	}

	// 1. 根目录被外部移走提示横幅（全工作区仅左上主岛展示一条，避免多窗格重复）。
	ui.Show(func() bool { return proj.RootMoved.Get() && isPrimaryBannerPane() }, func() {
		renderInlineBanner(true, func() string {
			return "当前知识库目录已在外部被移动或替换，建议重新打开知识库以保证同步一致"
		}, func() {
			bannerBtn("重新选择知识库", func() {
				if proj.Actions.PickVaultFolder != nil {
					proj.Actions.PickVaultFolder()
				}
			})
		})
	})

	// 2. 文档外部修改/删除冲突横幅（单行轻横幅，不阻塞切换其他标签，docs/ui.md §5.4）。
	ui.Show(func() bool { return pp.Conflict.Get() != app.ConflictNone }, func() {
		ui.Dynamic(func() {
			kind := pp.Conflict.Get()
			if kind == app.ConflictDeleted {
				renderInlineBanner(false, func() string {
					return "原文件已在外部被删除，你可以重新创建文件、另存副本或关闭标签"
				}, func() {
					bannerBtn("重新创建", func() {
						proj.Ctrl.Dispatch(app.ResolveConflictCmd{
							DocPath: pp.DocPath.Peek(),
							Action:  app.ConflictRecreate,
						})
					})
					bannerBtn("另存副本", func() {
						proj.Ctrl.Dispatch(app.ResolveConflictCmd{
							DocPath: pp.DocPath.Peek(),
							Action:  app.ConflictSaveCopy,
						})
					})
				})
				return
			}
			renderInlineBanner(false, func() string {
				return "磁盘文件已被外部修改，自动保存已暂停"
			}, func() {
				bannerBtn("重新加载", func() {
					proj.Ctrl.Dispatch(app.ResolveConflictCmd{
						DocPath: pp.DocPath.Peek(),
						Action:  app.ConflictReload,
					})
				})
				bannerBtn("覆盖写入", func() {
					proj.Ctrl.Dispatch(app.ResolveConflictCmd{
						DocPath: pp.DocPath.Peek(),
						Action:  app.ConflictOverwrite,
					})
				})
				bannerBtn("另存副本", func() {
					proj.Ctrl.Dispatch(app.ResolveConflictCmd{
						DocPath: pp.DocPath.Peek(),
						Action:  app.ConflictSaveCopy,
					})
				})
			})
		})
	})

	// 3. 保存失败横幅（非冲突类错误）。
	ui.Show(func() bool {
		return pp.Conflict.Get() == app.ConflictNone && pp.SaveErr.Get() != ""
	}, func() {
		renderInlineBanner(true, func() string {
			return "保存失败：" + pp.SaveErr.Get()
		}, func() {
			bannerBtn("重试保存", func() {
				proj.Ctrl.Dispatch(app.SaveDocCmd{DocPath: pp.DocPath.Peek()})
			})
		})
	})

	// 4. 控制器通用错误轻提示条（全工作区仅左上主岛展示一条）。
	ui.Show(func() bool { return proj.LastError.Get() != "" && isPrimaryBannerPane() }, func() {
		renderInlineBanner(true, proj.LastError.Get, func() {
			bannerBtn("关闭", func() {
				proj.Ctrl.Dispatch(app.DismissErrorCmd{})
			})
		})
	})
}

func renderInlineBanner(isErr bool, msg func() string, actions func()) {
	c := ui.Current()
	role := ui.RoleStatus
	if isErr {
		role = ui.RoleAlert
	}
	ui.Row().Role(role).Style(
		s.Width(s.Fill),
		s.Padding(7, 14),
		s.Gap(10),
		s.Align(s.Center),
		s.BorderWidth(1, 0, 1, 0),
		s.Dynamic(func() s.Attr {
			p := paletteOf(c)
			bg := p.BannerWarnBg
			if isErr {
				bg = p.BannerErrorBg
			}
			return s.Of(s.Background(bg), s.BorderColor(p.Separator))
		}),
	).Children(func() {
		iconColor := s.Palette.Warning
		if isErr {
			iconColor = s.Palette.Danger
		}
		ui.Icon(theme.IconAlertTriangle.StaticSVG()).Style(s.Width(14), s.Height(14), s.TextColor(iconColor), s.NoShrink(true))
		ui.Text(msg).Style(
			s.FontSize(theme.FontUISmall),
			s.TextColor(s.Palette.Text),
			s.Grow(1),
			s.MinWidth(0),
		)
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(actions)
	})
}

func bannerBtn(label string, onClick func()) {
	ui.Button(label).
		OnClick(onClick).
		Style(
			s.Height(theme.ButtonSmall),
			s.Padding(0, 10),
			s.Radius(theme.RadiusRow),
			s.FontSize(theme.FontUISmall),
		)
}

func renderPaneDocumentArea(proj *Projection, pp *PaneProjection) {
	c := ui.Current()
	var bodyEl ui.Element
	dropZoneSig := ui.NewSignal(dropZoneNone)

	body := ui.Box().
		Ref(&bodyEl).
		Style(
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		)

	body.
		OnDragOver(func(_ tabDragPayload, over bool) {
			if !over {
				dropZoneSig.Set(dropZoneNone)
			}
		}).
		OnDragMove(func(v tabDragPayload, at ui.Point) {
			z := computePaneDropZone(bodyEl.Bounds(), at, v.FromPane == pp.ID, len(pp.Tabs.Peek()))
			dropZoneSig.Set(z)
		}).
		OnDrop(func(v tabDragPayload, at ui.Point) {
			z := computePaneDropZone(bodyEl.Bounds(), at, v.FromPane == pp.ID, len(pp.Tabs.Peek()))
			dropZoneSig.Set(dropZoneNone)
			if z == dropZoneNone {
				return
			}
			if z == dropZoneCenter {
				if v.FromPane != pp.ID {
					proj.Ctrl.Dispatch(app.MoveTabToPaneCmd{
						FromPane:  v.FromPane,
						TabID:     v.TabID,
						ToPane:    pp.ID,
						InsertIdx: -1,
					})
				}
				return
			}
			cw, ch := proj.ContentAreaSize()
			var axis workspace.Axis
			var before bool
			switch z {
			case dropZoneLeft:
				axis, before = workspace.AxisHorizontal, true
			case dropZoneRight:
				axis, before = workspace.AxisHorizontal, false
			case dropZoneTop:
				axis, before = workspace.AxisVertical, true
			case dropZoneBottom:
				axis, before = workspace.AxisVertical, false
			}
			proj.Ctrl.Dispatch(app.SplitMoveTabCmd{
				FromPane: v.FromPane,
				TabID:    v.TabID,
				AtPane:   pp.ID,
				Axis:     axis,
				Before:   before,
				ContentW: cw,
				ContentH: ch,
			})
		})

	body.Children(func() {
		ui.Show(func() bool { return pp.DocPath.Get() != "" }, func() {
			ui.Show(pp.DocReady, func() {
				ui.Dynamic(func() {
					kind := pp.DocKind.Get()
					docPath := pp.DocPath.Get()
					render := proj.Views.Resolve(kind, proj.Ctrl.ExtRegistry())
					render(proj, pp.ID, docPath)
				})
			}, func() {
				renderUnavailableDocumentState(proj, pp)
			})
		}, func() {
			renderEmptyDocumentState(proj, pp)
		})

		renderPaneFindBar(proj, pp)
		renderSplitPreviewOverlay(c, dropZoneSig)
	})
}

func renderUnavailableDocumentState(proj *Projection, pp *PaneProjection) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
		s.Padding(24),
	).Children(func() {
		ui.Show(func() bool { return pp.DocLoadErr.Get() != "" }, func() {
			ui.Icon(theme.IconAlertTriangle.StaticSVG()).Style(
				s.Width(20),
				s.Height(20),
				s.TextColor(s.Palette.Warning),
			)
			ui.Text("无法以文本方式打开此文件").Style(
				s.FontSize(theme.FontUIRegular),
				s.FontWeight(s.Medium),
				s.TextColor(s.Palette.Text),
			)
			ui.Text(pp.DocLoadErr).Style(
				s.FontSize(theme.FontUISmall),
				s.TextColor(s.Palette.TextMuted),
				s.MaxWidth(460),
			)
			ui.Row().Style(s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				bannerBtn("重试读取", func() {
					if doc := pp.DocPath.Peek(); doc != "" {
						proj.Ctrl.Dispatch(app.OpenDocCmd{
							PaneID:  pp.ID,
							DocPath: doc,
						})
					}
				})
				bannerBtn("关闭标签", func() {
					tabs := pp.Tabs.Peek()
					idx := pp.ActiveIdx.Peek()
					if idx >= 0 && idx < len(tabs) {
						proj.Ctrl.Dispatch(app.CloseTabCmd{
							PaneID: pp.ID,
							TabID:  tabs[idx].ID,
						})
					}
				})
			})
		}, func() {
			ui.Text("正在读取文档…").Style(
				s.FontSize(theme.FontUIRegular),
				s.TextColor(s.Palette.TextMuted),
			)
		})
	})
}

func renderEmptyDocumentState(proj *Projection, pp *PaneProjection) {
	c := ui.Current()
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(14),
		s.Padding(24),
	).Children(func() {
		ui.Text("从左侧选择一篇笔记，或新建空白文档开始记录").Style(
			s.FontSize(theme.FontUIRegular),
			s.TextColor(s.Palette.TextMuted),
		)
		newNoteHovered := ui.NewSignal(false)
		ui.ButtonBase().
			Label("新建空白笔记").
			OnHover(newNoteHovered.Set).
			OnClick(func() {
				if proj.ActivePaneID.Peek() != pp.ID {
					proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: pp.ID})
				}
				next := proj.Ctrl.NextAvailableNotePath("")
				proj.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
			}).
			Style(
				s.Height(32),
				s.Padding(0, 14),
				s.Radius(theme.RadiusRow),
				s.TextColor(s.Palette.Text),
				s.Gap(8),
				s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					return s.Of(s.Background(p.GroupBg), s.BorderWidth(1), s.BorderColor(p.Separator))
				}),
			).
			Children(func() {
				theme.IconFilePlus.View(theme.IconOptions{
					Size:       14,
					Color:      s.Palette.TextMuted,
					HoverColor: s.Palette.Text,
					Hovered:    newNoteHovered,
				})
				ui.Text("新建笔记").Style(s.FontSize(theme.FontUIRegular))
				ui.Text(ui.ShortcutText(ui.Cmd, ui.KeyN)).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted))
			})
	})
}

// renderPlainTextView 是步骤 2 的过渡与通用纯文本/降级文档视图：
// 居中阅读列布局，无外框焦点线干扰，按窗格投影独立读写共享 core/text.Buffer。
func renderPlainTextView(proj *Projection, paneID workspace.PaneID, _ string) {
	pp := proj.Pane(paneID)
	if pp == nil {
		return
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Padding(24, 32, 24, 32),
	).Children(func() {
		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				rw := proj.ReadingWidth.Get()
				if rw > 0 {
					return s.MaxWidth(float32(rw))
				}
				return s.MaxWidth(s.Percent(100))
			}),
		).Children(func() {
			ui.TextArea(pp.EditorText).
				Placeholder("开始写作…").
				ReadOnly(pp.DocLocked).
				OnFocus(func(focused bool) {
					if focused && proj.ActivePaneID.Peek() != paneID {
						proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: paneID})
					}
				}).
				OnChange(func() {
					doc := pp.DocPath.Peek()
					if doc == "" || !pp.DocReady.Peek() {
						return
					}
					proj.Ctrl.Dispatch(app.EditDocTextCmd{
						DocPath: doc,
						NewText: pp.EditorText.Peek(),
					})
				}).
				Label("文档正文").
				FocusRing(false).
				Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.MinHeight(0),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Padding(0),
					s.FontSize(theme.FontProse),
					s.LineHeight(theme.LineProse),
					s.TextColor(s.Palette.Text),
					s.Dynamic(func() s.Attr {
						if f := proj.ProseFont.Get(); f != "" {
							return s.Font(f)
						}
						return s.Attr{}
					}),
				)
		})
	})
}
