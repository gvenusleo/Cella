package ui

import (
	"slices"

	"cella/internal/app"
	"cella/internal/core/workspace"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderContentIsland 渲染与侧栏岛齐平的无外框内容圆角岛（docs/ui.md §2.1 & §5.2）。
func renderContentIsland(proj *Projection, titleBar ui.Reader[ui.TitleBar], effectiveSidebarOpen *ui.Memo[bool]) {
	ui.Column().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
		s.Radius(theme.RadiusIsland),
		s.Background(s.Palette.Surface),
	).Children(func() {
		renderContentTopBar(proj, titleBar, effectiveSidebarOpen)
		renderStatusBanners(proj)
		renderDocumentArea(proj)
	})
}

func renderContentTopBar(proj *Projection, titleBar ui.Reader[ui.TitleBar], effectiveSidebarOpen *ui.Memo[bool]) {
	c := ui.Current()
	suppressTabChange := false
	// 顶栏与正文共享 card 底色，下方不绘制横贯分隔线，使写作视野浑然一体（参考 Winc）。
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(theme.TopBarHeight),
		s.NoShrink(true),
		s.Align(s.Center),
		s.Gap(theme.TabGap),
		s.Dynamic(func() s.Attr {
			tb := titleBar.Get()
			leftPad := theme.TabInset
			if !effectiveSidebarOpen.Get() {
				// 侧栏收起时，顶栏左端自动留出红绿灯与固定侧栏按钮的避让宽度。
				btnRight := sidebarButtonLeft(tb) + theme.SidebarBtnSize
				leftPad = max(leftPad, btnRight+theme.SidebarBtnGap-theme.IslandMargin)
			}
			rightPad := float32(8)
			if tb.Right > 0 {
				rightPad = max(rightPad, tb.Right+6-theme.IslandMargin)
			}
			return s.Padding(0, rightPad, 0, leftPad)
		}),
	).Children(func() {
		tabs := ui.TabsBase(proj.ActiveTabIdx)
		tabs.Reorder(func(from, to int) {
			// MyGo TabsBase.Reorder 的 to 为插入前下标（拖到末尾时等于 len(tabs)），
			// Workspace.ReorderTab 接收移除源项后的最终下标，向右拖动时须减一。
			if to > from {
				to--
			}
			if to == from {
				return
			}
			proj.Ctrl.Dispatch(app.ReorderTabCmd{
				PaneID:  proj.ActivePaneID.Peek(),
				FromIdx: from,
				ToIdx:   to,
			})
		})
		tabs.OnClose(func(i int) {
			items := proj.Tabs.Peek()
			if i < 0 || i >= len(items) {
				return
			}
			paneID := proj.ActivePaneID.Peek()
			tabID := items[i].ID
			proj.Ctrl.Dispatch(app.CloseTabCmd{
				PaneID: paneID,
				TabID:  tabID,
			})
			// 若关闭的是脏标签且进入异步挂起等待，MyGo 仍会在 OnClose 返回后提前改写 ActiveTabIdx；
			// 抑制此次合成的 OnChange 并在下一微帧同步回工作区真实活动下标。
			if pane := proj.Ctrl.Workspace().FindPane(paneID); pane != nil {
				for _, t := range pane.Tabs {
					if t.ID == tabID {
						suppressTabChange = true
						c.Post(func() {
							suppressTabChange = false
							proj.Sync()
						})
						break
					}
				}
			}
		})

		tabs.List.OnChange(func() {
			if suppressTabChange {
				suppressTabChange = false
				return
			}
			idx := proj.ActiveTabIdx.Peek()
			items := proj.Tabs.Peek()
			if idx < 0 || idx >= len(items) {
				return
			}
			paneID := proj.ActivePaneID.Peek()
			if p := proj.Ctrl.Workspace().FindPane(paneID); p != nil {
				if cur := p.ActiveTab(); cur != nil && cur.ID == items[idx].ID {
					return
				}
			}
			proj.Ctrl.Dispatch(app.ActivateTabCmd{
				PaneID: paneID,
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
			ui.For(proj.Tabs, func(item *TabItem) workspace.TabID { return item.ID }, func(item *TabItem) {
				isActive := func() bool {
					return proj.ActiveDocPath.Get() == item.DocPath.Get()
				}
				hasStatusDot := func() bool {
					return item.Conflict.Get() != app.ConflictNone || item.Dirty.Get()
				}
				hideCloseByDefault := func() bool {
					return hasStatusDot() || !isActive()
				}
				showLeftDivider := func() bool {
					all := proj.Tabs.Get()
					idx := slices.Index(all, item)
					activeIdx := proj.ActiveTabIdx.Get()
					return idx > 0 && idx != activeIdx && idx-1 != activeIdx
				}

				tabEl := tabs.Tab().
					Group().
					Label(item.Title).
					Tooltip(item.DocPath).
					OnPointer(func(ev ui.PointerEvent) {
						// 中键点击快速关闭标签（保留 TabsBase 自身左键切换与拖拽重排）。
						if ev.Kind == ui.PointerPress && ev.Button == 2 {
							proj.Ctrl.Dispatch(app.CloseTabCmd{
								PaneID: proj.ActivePaneID.Peek(),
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
								// Winc 风格：无外边框实底胶囊，活动态悬停保留强调底色不被 SurfaceHover 冲淡。
								return s.Of(
									s.Background(p.TabFill),
									s.TextColor(p.Text),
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

				tabEl.ContextMenu(func(m *ui.Menu) {
					m.Item("关闭标签").OnClick(func() {
						proj.Ctrl.Dispatch(app.CloseTabCmd{
							PaneID: proj.ActivePaneID.Peek(),
							TabID:  item.ID,
						})
					})
					if len(proj.Tabs.Peek()) > 1 {
						m.Item("关闭其他标签").OnClick(func() {
							proj.Ctrl.Dispatch(app.CloseTabsCmd{
								PaneID:    proj.ActivePaneID.Peek(),
								KeepTabID: item.ID,
							})
						})
					}
					m.Item("关闭全部标签").OnClick(func() {
						proj.Ctrl.Dispatch(app.CloseTabsCmd{
							PaneID: proj.ActivePaneID.Peek(),
						})
					})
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

		// 纯源码模式极简返回提示胶囊：仅在 ⌘/ 切入源码视图时浮现，平时零常驻按钮噪音。
		ui.Show(proj.SourceMode, func() {
			ui.ButtonBase().
				Label("退出源码模式").
				Tooltip("切回所见即所得  "+ui.ShortcutText(ui.Cmd, ui.KeySlash)).
				OnClick(func() {
					proj.ToggleSourceMode()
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
			return proj.ActiveDocPath.Get() != "" && proj.ActiveDocDirty.Get()
		}, func() {
			saveHovered := ui.NewSignal(false)
			ui.ButtonBase().
				Label("保存").
				Tooltip("保存  "+ui.ShortcutText(ui.Cmd, ui.KeyS)).
				OnHover(saveHovered.Set).
				OnClick(func() {
					proj.Ctrl.Dispatch(app.SaveDocCmd{})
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
						if proj.ActiveDocSaving.Get() {
							return "保存中"
						}
						return "保存"
					}).Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
				})
		})
	})
}

func renderStatusBanners(proj *Projection) {
	// 1. 根目录被外部移走提示横幅。
	ui.Show(proj.RootMoved, func() {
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
	ui.Show(func() bool { return proj.ActiveConflict.Get() != app.ConflictNone }, func() {
		ui.Dynamic(func() {
			kind := proj.ActiveConflict.Get()
			if kind == app.ConflictDeleted {
				renderInlineBanner(false, func() string {
					return "原文件已在外部被删除，你可以重新创建文件、另存副本或关闭标签"
				}, func() {
					bannerBtn("重新创建", func() {
						proj.Ctrl.Dispatch(app.ResolveConflictCmd{
							DocPath: proj.ActiveDocPath.Peek(),
							Action:  app.ConflictRecreate,
						})
					})
					bannerBtn("另存副本", func() {
						proj.Ctrl.Dispatch(app.ResolveConflictCmd{
							DocPath: proj.ActiveDocPath.Peek(),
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
						DocPath: proj.ActiveDocPath.Peek(),
						Action:  app.ConflictReload,
					})
				})
				bannerBtn("覆盖写入", func() {
					proj.Ctrl.Dispatch(app.ResolveConflictCmd{
						DocPath: proj.ActiveDocPath.Peek(),
						Action:  app.ConflictOverwrite,
					})
				})
				bannerBtn("另存副本", func() {
					proj.Ctrl.Dispatch(app.ResolveConflictCmd{
						DocPath: proj.ActiveDocPath.Peek(),
						Action:  app.ConflictSaveCopy,
					})
				})
			})
		})
	})

	// 3. 保存失败横幅（非冲突类错误）。
	ui.Show(func() bool {
		return proj.ActiveConflict.Get() == app.ConflictNone && proj.ActiveSaveErr.Get() != ""
	}, func() {
		renderInlineBanner(true, func() string {
			return "保存失败：" + proj.ActiveSaveErr.Get()
		}, func() {
			bannerBtn("重试保存", func() {
				proj.Ctrl.Dispatch(app.SaveDocCmd{})
			})
		})
	})

	// 4. 控制器通用错误轻提示条。
	ui.Show(func() bool { return proj.LastError.Get() != "" }, func() {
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
	c := ui.Current()
	ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Height(theme.ButtonSmall),
			s.Padding(0, 10),
			s.Radius(theme.RadiusRow),
			s.TextColor(s.Palette.Text),
			s.FontSize(theme.FontUISmall),
			s.NoWrap(true),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
			s.Dynamic(func() s.Attr {
				p := paletteOf(c)
				return s.Of(s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border))
			}),
		).
		Children(func() {
			ui.Text(label)
		})
}

func renderDocumentArea(proj *Projection) {
	ui.Box().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
	).Children(func() {
		ui.Show(func() bool { return proj.ActiveDocPath.Get() != "" }, func() {
			ui.Show(proj.ActiveDocReady, func() {
				ui.Dynamic(func() {
					kind := proj.ActiveDocKind.Get()
					docPath := proj.ActiveDocPath.Get()
					paneID := proj.ActivePaneID.Get()
					render := proj.Views.Resolve(kind, proj.Ctrl.ExtRegistry())
					render(proj, paneID, docPath)
				})
			}, func() {
				renderUnavailableDocumentState(proj)
			})
		}, func() {
			renderEmptyDocumentState(proj)
		})
	})
}

func renderUnavailableDocumentState(proj *Projection) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
		s.Padding(24),
	).Children(func() {
		ui.Show(func() bool { return proj.ActiveDocLoadErr.Get() != "" }, func() {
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
			ui.Text(proj.ActiveDocLoadErr).Style(
				s.FontSize(theme.FontUISmall),
				s.TextColor(s.Palette.TextMuted),
				s.MaxWidth(460),
			)
			ui.Row().Style(s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				bannerBtn("重试读取", func() {
					if doc := proj.ActiveDocPath.Peek(); doc != "" {
						proj.Ctrl.Dispatch(app.OpenDocCmd{
							PaneID:  proj.ActivePaneID.Peek(),
							DocPath: doc,
						})
					}
				})
				bannerBtn("关闭标签", func() {
					tabs := proj.Tabs.Peek()
					idx := proj.ActiveTabIdx.Peek()
					if idx >= 0 && idx < len(tabs) {
						proj.Ctrl.Dispatch(app.CloseTabCmd{
							PaneID: proj.ActivePaneID.Peek(),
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

func renderEmptyDocumentState(proj *Projection) {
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

// renderPlainTextView 是步骤 2 的过渡与后续通用纯文本/降级文档视图：
// 居中阅读列布局，无外框焦点线干扰，直接读写同步至 core/text.Buffer。
func renderPlainTextView(proj *Projection, _ workspace.PaneID, _ string) {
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
			ui.TextArea(proj.EditorText).
				Placeholder("开始写作…").
				ReadOnly(proj.ActiveDocLocked).
				OnChange(func() {
					doc := proj.ActiveDocPath.Peek()
					if doc == "" || !proj.ActiveDocReady.Peek() {
						return
					}
					proj.Ctrl.Dispatch(app.EditDocTextCmd{
						DocPath: doc,
						NewText: proj.EditorText.Peek(),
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
