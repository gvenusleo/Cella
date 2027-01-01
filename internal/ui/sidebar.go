package ui

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/vault"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSidebarIsland 渲染与右侧内容岛顶底严丝合缝的悬浮侧栏圆角岛（无外框线条，docs/ui.md §2.1 & §5.1）。
func renderSidebarIsland(proj *Projection) {
	ui.Column().Style(
		s.NoShrink(true),
		s.Height(s.Fill),
		s.Width(func() s.Length { return s.Px(proj.SidebarWidth.Get()) }),
		s.Radius(theme.RadiusIsland),
		s.Background(s.Palette.Surface),
	).Children(func() {
		// 顶部 40 DIP 融合顶栏带：承接系统红绿灯与绝对定位的固定侧栏按钮，空白处原生可拖动窗口。
		ui.Box().DragWindow().Style(
			s.Width(s.Fill),
			s.Height(theme.TopBarHeight),
			s.NoShrink(true),
		)

		// 第二行 32 DIP 上下文栏：左侧彩色首字母徽章 + 知识库切换入口，右侧紧凑图标工具栏。
		renderSidebarContextRow(proj)

		// 可选文件树实时过滤框（点击侧栏过滤图标展开，对齐 Winc tree_filter）。
		renderSidebarFilterBar(proj)

		// 文件树主体（紧凑 24 DIP 行高，左右 8 DIP 胶囊内缩）。
		renderFileTree(proj)

		// 底部轻量设置入口。
		renderSidebarFooter(proj)
	})
}

func renderSidebarContextRow(proj *Projection) {
	c := ui.Current()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(theme.SidebarHeaderH),
		s.NoShrink(true),
		s.Padding(0, 6, 0, 8),
		s.Gap(2),
		s.Align(s.Center),
	).Children(func() {
		// 左侧：知识库徽章 + 名称 + 下拉箭头（点击弹出最近知识库菜单）。
		var switcherBtn ui.Element
		switcherBtn = ui.ButtonBase().
			Label("切换知识库").
			OnClick(func() {
				proj.VaultMenuOpen.Set(!proj.VaultMenuOpen.Peek())
			}).
			Style(
				s.Grow(1),
				s.MinWidth(0),
				s.NoShrink(false),
				s.Shrink(1),
				s.Height(theme.ButtonSmall),
				s.Padding(0, 4, 0, 3),
				s.Gap(5),
				s.Radius(theme.RadiusRow),
				s.Justify(s.Start),
				s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
			).
			Children(func() {
				renderVaultBadge(proj, proj.VaultName.Get, 20)
				ui.Text(proj.VaultName).Style(
					s.FontSize(theme.FontUIRegular),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Text),
					s.SingleLine(true),
					s.MinWidth(0),
				)
				ui.Icon(theme.IconChevronDown.StaticSVG()).Style(
					s.Width(12),
					s.Height(12),
					s.TextColor(s.Palette.TextMuted),
					s.NoShrink(true),
				)
			})

		ui.Popover(switcherBtn, proj.VaultMenuOpen, func(panel ui.Element) {
			panel.Style(
				s.Width(252),
				s.Padding(6),
				s.Gap(2),
				s.Radius(theme.RadiusPopup),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					return s.Of(
						s.Background(p.Popup),
						s.BorderWidth(1),
						s.BorderColor(p.PopupBorder),
						s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: p.Shadow}),
					)
				}),
			)
			ui.Text("切换知识库").Style(
				s.FontSize(theme.FontUISmall),
				s.TextColor(s.Palette.TextMuted),
				s.Padding(4, 8, 6, 8),
			)

			ui.For(proj.RecentVaults, func(dir string) string { return dir }, func(dir string) {
				name := filepath.Base(dir)
				ui.ButtonBase().
					Label(name).
					OnClick(func() {
						proj.VaultMenuOpen.Set(false)
						proj.Ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
					}).
					Style(
						s.Width(s.Fill),
						s.Padding(5, 8),
						s.Gap(8),
						s.Radius(theme.RadiusRow),
						s.Align(s.Center),
						s.Justify(s.Start),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).
					Children(func() {
						renderVaultBadge(proj, func() string { return name }, 18)
						ui.Column().Style(s.Gap(1), s.MinWidth(0)).Children(func() {
							ui.Text(name).Style(s.FontSize(theme.FontUIRegular), s.TextColor(s.Palette.Text), s.SingleLine(true))
							ui.Text(dir).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						})
					})
			})

			ui.Box().Style(s.Width(s.Fill), s.Padding(4, 4)).Children(func() {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Height(1),
					s.Dynamic(func() s.Attr { return s.Background(paletteOf(c).Separator) }),
				)
			})
			ui.ButtonBase().
				Label("打开其他知识库").
				OnClick(func() {
					proj.VaultMenuOpen.Set(false)
					if proj.Actions.PickVaultFolder != nil {
						proj.Actions.PickVaultFolder()
					}
				}).
				Style(
					s.Width(s.Fill),
					s.Height(28),
					s.Padding(0, 8),
					s.Radius(theme.RadiusRow),
					s.Justify(s.Start),
					s.Gap(6),
					s.TextColor(s.Palette.Text),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).
				Children(func() {
					ui.Icon(theme.IconFolderOpen.StaticSVG()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
					ui.Text("打开其他知识库…").Style(s.FontSize(theme.FontUIRegular))
				})
		})

		// 右侧：与 Winc 一致的 22×22 紧凑图标工具组（过滤文件、新建笔记、新建文件夹、全部折叠）。
		ui.Row().Style(s.Gap(1), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			sidebarToolBtn("过滤文件", "过滤文件树", theme.IconSearch, func() {
				open := !proj.TreeFilterOpen.Peek()
				proj.TreeFilterOpen.Set(open)
				if !open {
					proj.TreeFilterQuery.Set("")
				}
			})
			sidebarToolBtn("新建笔记", "新建笔记  "+ui.ShortcutText(ui.Cmd, ui.KeyN), theme.IconFilePlus, func() {
				next := proj.Ctrl.NextAvailableNotePath("")
				proj.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
			})
			sidebarToolBtn("新建文件夹", "新建文件夹", theme.IconFolderPlus, func() {
				proj.NewFolderParent.Set("")
				proj.NewFolderDraft.Set("")
				proj.NewFolderOpen.Set(true)
			})
			sidebarToolBtn("全部折叠", "折叠全部文件夹", theme.IconCollapseAll, func() {
				proj.ExpandedDirs.Clear()
			})
		})
	})
}

func renderSidebarFilterBar(proj *Projection) {
	c := ui.Current()

	ui.Show(proj.TreeFilterOpen, func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(4, 8, 2, 8), s.NoShrink(true)).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(26),
				s.Padding(0, 6, 0, 8),
				s.Gap(6),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Dynamic(func() s.Attr {
					return s.Background(paletteOf(c).SelectedInactive)
				}),
			).Children(func() {
				ui.Icon(theme.IconSearch.StaticSVG()).Style(
					s.Width(12),
					s.Height(12),
					s.NoShrink(true),
					s.Dynamic(func() s.Attr { return s.TextColor(paletteOf(c).TextDim) }),
				)
				ui.TextInput(proj.TreeFilterQuery).
					Placeholder("过滤文件…").
					Label("过滤文件树").
					FocusRing(false).
					AutoFocus().
					OnKey(func(ev ui.KeyEvent) bool {
						if ev.Key == ui.KeyEscape {
							proj.TreeFilterQuery.Set("")
							proj.TreeFilterOpen.Set(false)
							return true
						}
						return false
					}).
					Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Height(22),
						s.Padding(0),
						s.Background(s.Transparent),
						s.BorderWidth(0),
						s.FontSize(theme.FontUISmall),
						s.TextColor(s.Palette.Text),
					)
				ui.ButtonBase().
					Label("关闭过滤").
					OnClick(func() {
						proj.TreeFilterQuery.Set("")
						proj.TreeFilterOpen.Set(false)
					}).
					Style(
						s.Width(16),
						s.Height(16),
						s.Radius(4),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
						s.TextColor(s.Palette.TextMuted),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					).
					Children(func() {
						ui.Icon(theme.IconClose.StaticSVG()).Style(s.Width(10), s.Height(10))
					})
			})
		})
	})
}

func sidebarToolBtn(label, tip string, icon *theme.Icon, onClick func()) {
	hovered := ui.NewSignal(false)
	ui.ButtonBase().
		Label(label).
		Tooltip(tip).
		OnHover(hovered.Set).
		OnClick(onClick).
		Style(
			s.Width(22),
			s.Height(22),
			s.Radius(theme.RadiusRow),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.TextColor(s.Palette.TextMuted),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
		).
		Children(func() {
			icon.View(theme.IconOptions{
				Size:       14,
				Color:      s.Palette.TextMuted,
				HoverColor: s.Palette.Text,
				Hovered:    hovered,
			})
		})
}

// renderVaultBadge 渲染 Winc 风格的 20×20 彩色首字母圆角徽章。
func renderVaultBadge(_ *Projection, name func() string, size float32) {
	c := ui.Current()
	ui.Box().Style(
		s.Width(size),
		s.Height(size),
		s.Radius(5),
		s.NoShrink(true),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Dynamic(func() s.Attr {
			_, bg, _ := paletteOf(c).VaultBadge(name())
			return s.Background(bg)
		}),
	).Children(func() {
		ui.Text(func() string {
			initials, _, _ := paletteOf(c).VaultBadge(name())
			return initials
		}).Style(
			s.FontSize(theme.FontInitials),
			s.FontWeight(s.Semibold),
			s.NoWrap(true),
			s.Dynamic(func() s.Attr {
				_, _, fg := paletteOf(c).VaultBadge(name())
				return s.TextColor(fg)
			}),
		)
	})
}

func renderFileTree(proj *Projection) {
	c := ui.Current()
	filteredRoots := ui.NewMemoFunc(func() []*vault.Node {
		roots := proj.TreeRoots.Get()
		q := strings.ToLower(strings.TrimSpace(proj.TreeFilterQuery.Get()))
		if q == "" {
			return roots
		}
		return filterVaultNodes(roots, q)
	}, slices.Equal)

	// 过滤文本非空时自动展开命中的父目录，便于直接看到匹配文件（参考 Winc）。
	ui.Watch(proj.TreeFilterQuery.Get, func(raw, _ string) {
		q := strings.ToLower(strings.TrimSpace(raw))
		if q == "" {
			return
		}
		var expand func([]*vault.Node)
		expand = func(nodes []*vault.Node) {
			for _, n := range nodes {
				if n.IsDir {
					proj.ExpandedDirs.Add(n.Path)
					expand(n.Children)
				}
			}
		}
		expand(filterVaultNodes(proj.TreeRoots.Peek(), q))
	})

	ui.Box().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Padding(4, 0),
	).Children(func() {
		ui.Show(func() bool { return len(filteredRoots.Get()) > 0 }, func() {
			tree := ui.TreeBase(
				filteredRoots,
				func(n *vault.Node) string { return n.Path },
				func(n *vault.Node) []*vault.Node {
					if !n.IsDir {
						return nil
					}
					if n.Children == nil {
						return []*vault.Node{}
					}
					return n.Children
				},
				func(n *vault.Node, r ui.TreeRow) {
					isCurrent := func() bool {
						return !n.IsDir && proj.ActiveDocPath.Get() == n.Path
					}
					indent := float32(r.Depth()) * theme.TreeIndent

					// 点击与右键均挂在虚拟树行 r.Element() 上，保证 MyGo TreeBase 选中/焦点/无障碍 press 完整协作。
					r.Element().
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 1 {
								if n.IsDir {
									r.Toggle()
								} else {
									proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: n.Path})
								}
							}
						}).
						ContextMenu(func(m *ui.Menu) {
							if n.IsDir {
								m.Item("在此新建笔记").OnClick(func() {
									next := proj.Ctrl.NextAvailableNotePath(n.Path)
									proj.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
								})
								m.Item("在此新建文件夹").OnClick(func() {
									proj.NewFolderParent.Set(n.Path)
									proj.NewFolderDraft.Set("")
									proj.NewFolderOpen.Set(true)
								})
								m.Separator()
							} else {
								m.Item("打开").OnClick(func() {
									proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: n.Path})
								})
								m.Separator()
							}
							m.Item("重命名…").OnClick(func() {
								proj.RenameOldPath.Set(n.Path)
								proj.RenameDraft.Set(n.Path)
								proj.RenameOpen.Set(true)
							})
							m.Item("在文件管理器中显示").OnClick(func() {
								proj.Ctrl.Dispatch(app.RevealDocCmd{DocPath: n.Path})
							})
							m.Separator()
							m.Item("移至废纸篓").Danger().OnClick(func() {
								proj.Ctrl.Dispatch(app.TrashDocCmd{DocPath: n.Path})
							})
						})

					// 外层 RowStyle 留 8 DIP 左右边距与 1 DIP 上下间隙，内层圆角胶囊承载选中/当前文件态。
					ui.Row().
						Style(
							s.Width(s.Fill),
							s.Height(theme.TreeRowHeight-2),
							s.Padding(0, 8, 0, 6+indent),
							s.Gap(5),
							s.Align(s.Center),
							s.Radius(theme.RadiusRow),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
							s.Dynamic(func() s.Attr {
								p := paletteOf(c)
								if r.Selected() && r.Focused() {
									return s.Of(s.Background(p.Selected), s.Hover(s.Background(p.Selected)))
								}
								if isCurrent() {
									return s.Of(s.Background(p.CurrentFile), s.Hover(s.Background(p.CurrentFile)))
								}
								if r.Selected() {
									return s.Of(s.Background(p.SelectedUnfocused), s.Hover(s.Background(p.SelectedUnfocused)))
								}
								return s.Attr{}
							}),
						).
						Children(func() {
							if n.IsDir {
								r.Arrow().Style(
									s.Width(11),
									s.Height(11),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.NoShrink(true),
									s.Dynamic(func() s.Attr {
										return s.TextColor(paletteOf(c).TextDim)
									}),
								).Children(func() {
									ui.Show(r.Expanded, func() {
										ui.Icon(theme.IconChevronDown.StaticSVG()).Style(s.Width(10), s.Height(10))
									}, func() {
										ui.Icon(theme.IconChevronRight.StaticSVG()).Style(s.Width(10), s.Height(10))
									})
								})
								ui.Box().Style(s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
									ui.Show(r.Expanded, func() {
										ui.Icon(theme.IconFolderOpen.StaticSVG()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
									}, func() {
										ui.Icon(theme.IconFolder.StaticSVG()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
									})
								})
								ui.Text(n.Name).
									TooltipTruncated().
									Style(
										s.FontSize(theme.FontUIRegular),
										s.TextColor(s.Palette.TextMuted),
										s.SingleLine(true),
										s.Grow(1),
										s.MinWidth(0),
									)
							} else {
								// 与目录折角箭头列及 14 DIP 图标槽对齐，使文件名与目录名垂直严格对齐。
								ui.Box().Style(s.Width(11), s.NoShrink(true))
								ui.Box().Style(s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
									renderFileKindIcon(n.Name, 13)
								})
								ui.Text(n.Name).
									TooltipTruncated().
									Style(
										s.FontSize(theme.FontUIRegular),
										s.TextColor(s.Palette.Text),
										s.SingleLine(true),
										s.Grow(1),
										s.MinWidth(0),
									)
							}
						})
				},
			).
				Select(proj.SelectedPath).
				Expanded(proj.ExpandedDirs).
				RowHeight(theme.TreeRowHeight).
				RowStyle(s.Padding(1, 8)).
				RowLabel(func(n *vault.Node) string { return path.Base(n.Path) }).
				OnActivate(func(n *vault.Node) {
					if n.IsDir {
						if proj.ExpandedDirs.Has(n.Path) {
							proj.ExpandedDirs.Delete(n.Path)
						} else {
							proj.ExpandedDirs.Add(n.Path)
						}
						return
					}
					proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: n.Path})
				})
			// 关闭外层整行选中底色，由内层 8 DIP 内缩圆角胶囊统一承载选中/当前文件态（参考 Winc）。
			tree.SelectionColor(s.Transparent)
			tree.Label("文件树").
				FocusRing(false).
				Style(s.Width(s.Fill), s.Height(s.Fill))
		}, func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Gap(6),
				s.Padding(16),
			).Children(func() {
				ui.Text(func() string {
					if strings.TrimSpace(proj.TreeFilterQuery.Get()) != "" {
						return "没有匹配的文件"
					}
					return "目录为空"
				}).Style(s.FontSize(theme.FontUIRegular), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if strings.TrimSpace(proj.TreeFilterQuery.Get()) != "" {
						return "清空过滤词以查看全部文件"
					}
					return "点击上方图标或按 " + ui.ShortcutText(ui.Cmd, ui.KeyN) + " 新建笔记"
				}).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}

func filterVaultNodes(nodes []*vault.Node, q string) []*vault.Node {
	var out []*vault.Node
	for _, n := range nodes {
		nameHit := strings.Contains(strings.ToLower(n.Name), q) || strings.Contains(strings.ToLower(n.Path), q)
		if !n.IsDir {
			if nameHit {
				out = append(out, n)
			}
			continue
		}
		if nameHit {
			out = append(out, n)
			continue
		}
		kids := filterVaultNodes(n.Children, q)
		if len(kids) > 0 {
			cp := *n
			cp.Children = kids
			out = append(out, &cp)
		}
	}
	return out
}

func renderFileKindIcon(fileName string, size float32) {
	c := ui.Current()
	isMd := strings.HasSuffix(strings.ToLower(fileName), ".md")
	icon := theme.IconFileText
	if isMd {
		icon = theme.IconMarkdown
	}
	ui.Icon(icon.StaticSVG()).Style(
		s.Width(size),
		s.Height(size),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			p := paletteOf(c)
			if isMd {
				return s.TextColor(p.FileIconMd)
			}
			return s.TextColor(p.FileIconPlain)
		}),
	)
}

func renderSidebarFooter(proj *Projection) {
	c := ui.Current()
	settingsKey := ui.ShortcutText(ui.Cmd, ui.KeyComma)
	ui.Column().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Padding(4, 8, 8, 8),
		s.Gap(4),
	).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, 6)).Children(func() {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(1),
				s.Dynamic(func() s.Attr { return s.Background(paletteOf(c).Separator) }),
			)
		})
		settingsHovered := ui.NewSignal(false)
		ui.ButtonBase().
			Label("设置").
			Tooltip("设置  "+settingsKey).
			OnHover(settingsHovered.Set).
			OnClick(func() {
				openSettingsWindow(proj, "")
			}).
			Style(
				s.Width(s.Fill),
				s.Height(28),
				s.Padding(0, 8),
				s.Radius(theme.RadiusRow),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
			).
			Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					theme.IconSettings.View(theme.IconOptions{
						Size:       14,
						Color:      s.Palette.TextMuted,
						HoverColor: s.Palette.Text,
						Hovered:    settingsHovered,
					})
					ui.Text("设置").Style(s.FontSize(theme.FontUIRegular), s.NoWrap(true))
				})
				ui.Text(settingsKey).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			})
	})
}
