package ui

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/vault"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSidebarIsland 渲染与右侧内容岛顶底严丝合缝的悬浮侧栏圆角岛（无外框线条，docs/ui.md §2.1 & §5.1）。
func renderSidebarIsland(proj *Projection, effectiveSidebarOpen *ui.Memo[bool]) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Radius(theme.RadiusIsland),
		s.Background(s.Palette.Surface),
	).Children(func() {
		// 顶部 40 DIP 融合顶栏带：左红绿灯与固定侧栏按钮、中部原生拖动区、右端仅「过滤文件」与「更多操作」两枚按钮。
		renderSidebarTopBar(proj)

		// 可选文件树实时过滤框（点击顶栏过滤图标展开，对齐 Winc tree_filter）。
		renderSidebarFilterBar(proj, effectiveSidebarOpen)

		// 文件树主体（紧接顶栏下方展开，紧凑 24 DIP 行高，左右 8 DIP 胶囊内缩）。
		renderFileTree(proj)

		// 底部 40 DIP 静默锚点栏：左侧完整 Vault 名称与向上弹出切换菜单，右侧单枚安静齿轮图标。
		renderSidebarFooter(proj)
	})
}

func renderSidebarTopBar(proj *Projection) {
	c := ui.Current()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(theme.TopBarHeight),
		s.NoShrink(true),
		s.Padding(0, 8, 0, 0),
		s.Gap(2),
		s.Align(s.Center),
	).Children(func() {
		// 左侧与中部空白原生可拖动窗口，与右侧按钮分离为兄弟节点，避免拖拽与点击互抢。
		ui.Box().DragWindow().Style(
			s.Grow(1),
			s.Height(s.Fill),
		)

		filterHovered := ui.NewSignal(false)
		ui.ButtonBase().
			Label("过滤文件").
			Tooltip("过滤文件树").
			OnHover(filterHovered.Set).
			OnClick(func() {
				open := !proj.TreeFilterOpen.Peek()
				proj.TreeFilterOpen.Set(open)
				if !open {
					proj.TreeFilterQuery.Set("")
				}
			}).
			Style(
				s.Width(26),
				s.Height(26),
				s.NoShrink(true),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
				s.Dynamic(func() s.Attr {
					if proj.TreeFilterOpen.Get() {
						return s.Of(s.Background(paletteOf(c).Hover), s.TextColor(s.Palette.Text))
					}
					return s.Attr{}
				}),
			).
			Children(func() {
				theme.IconSearch.View(theme.IconOptions{
					Size:       15,
					Color:      s.Palette.TextMuted,
					HoverColor: s.Palette.Text,
					Hovered:    filterHovered,
				})
			})

		// 更多操作菜单：使用 MyGo 原生 ui.MenuBase，收拢新建笔记、新建文件夹与全部折叠。
		moreHovered := ui.NewSignal(false)
		moreMenu := ui.MenuBase(proj.SidebarMoreOpen)
		moreMenu.Trigger.
			Label("更多操作").
			Tooltip("更多操作").
			OnHover(moreHovered.Set).
			Style(
				s.Width(26),
				s.Height(26),
				s.NoShrink(true),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
				s.Dynamic(func() s.Attr {
					if proj.SidebarMoreOpen.Get() {
						return s.Of(s.Background(paletteOf(c).Hover), s.TextColor(s.Palette.Text))
					}
					return s.Attr{}
				}),
			).
			Children(func() {
				theme.IconMore.View(theme.IconOptions{
					Size:       15,
					Color:      s.Palette.TextMuted,
					HoverColor: s.Palette.Text,
					Hovered:    moreHovered,
				})
			})

		newNoteKey := ui.ShortcutText(ui.Cmd, ui.KeyN)
		moreMenu.Popup(func(panel ui.Element) {
			panel.Style(
				s.Width(188),
				s.Padding(5),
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
			renderSidebarMenuItem(moreMenu, "新建笔记", newNoteKey, theme.IconFilePlus, func() {
				next := proj.Ctrl.NextAvailableNotePath("")
				proj.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
			})
			renderSidebarMenuItem(moreMenu, "新建文件夹", "", theme.IconFolderPlus, func() {
				proj.NewFolderParent.Set("")
				proj.NewFolderDraft.Set("")
				proj.NewFolderOpen.Set(true)
			})
			ui.Box().Style(s.Width(s.Fill), s.Padding(3, 6)).Children(func() {
				ui.Divider().Style(s.Dynamic(func() s.Attr { return s.Background(paletteOf(c).Separator) }))
			})
			renderSidebarMenuItem(moreMenu, "全部折叠", "", theme.IconCollapseAll, func() {
				proj.ExpandedDirs.Clear()
			})
		}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4})
	})
}

func renderSidebarMenuItem(menu *ui.MenuParts, label, shortcut string, icon *theme.Icon, onClick func()) {
	menu.Item().
		Label(label).
		FocusRing(false).
		OnClick(onClick).
		Style(
			s.Width(s.Fill),
			s.Height(28),
			s.Padding(0, 8),
			s.Radius(theme.RadiusRow),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.TextColor(s.Palette.Text),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Focused(s.Background(s.Palette.SurfaceHover)),
		).
		Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Icon(icon.StaticSVG()).Style(
					s.Width(14),
					s.Height(14),
					s.TextColor(s.Palette.TextMuted),
					s.NoShrink(true),
				)
				ui.Text(label).Style(s.FontSize(theme.FontUIRegular), s.NoWrap(true))
			})
			if shortcut != "" {
				ui.Text(shortcut).Style(
					s.FontSize(theme.FontUISmall),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
				)
			}
		})
}

func renderSidebarFilterBar(proj *Projection, effectiveSidebarOpen *ui.Memo[bool]) {
	c := ui.Current()
	var filterEl ui.Element

	ui.Watch(proj.treeFilterFocusSeq.Get, func(seq, _ uint64) {
		if seq == 0 {
			return
		}
		// 延迟到本帧 Show 挂载与侧栏解除隐藏后聚焦，确保从收起态经菜单触发过滤时可靠落焦。
		c.Post(func() {
			if effectiveSidebarOpen.Peek() && filterEl.Valid() {
				filterEl.Focus()
			}
		})
	})

	ui.Show(proj.TreeFilterOpen, func() {
		// 使用 MyGo 原生 ui.SearchField（自带放大镜、清空按钮与 Esc 先清字语义）；
		// 查询为空时 Esc 冒泡至此容器关闭过滤条（忽略长按连发，避免清字后顺手关闭）。
		ui.Box().
			OnKey(func(ev ui.KeyEvent) bool {
				if ev.Key == ui.KeyEscape && ev.Mods == 0 && !ev.Repeat {
					proj.TreeFilterQuery.Set("")
					proj.TreeFilterOpen.Set(false)
					return true
				}
				return false
			}).
			Style(s.Width(s.Fill), s.Padding(4, 8, 2, 8), s.NoShrink(true)).
			Children(func() {
				ui.SearchField(proj.TreeFilterQuery).
					Ref(&filterEl).
					Placeholder("过滤文件…").
					Label("过滤文件树").
					FocusRing(false).
					AutoFocus().
					Style(
						s.Width(s.Fill),
						s.MinWidth(0),
						s.Height(26),
						s.Padding(4, 24, 4, 28),
						s.Radius(theme.RadiusRow),
						s.BorderWidth(0),
						s.FontSize(theme.FontUISmall),
						s.TextColor(s.Palette.Text),
						s.Dynamic(func() s.Attr {
							return s.Background(paletteOf(c).SelectedInactive)
						}),
					)
			})
	})
}

func shortenHomePath(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return dir
	}
	cleanDir := filepath.Clean(dir)
	cleanHome := filepath.Clean(home)
	if len(cleanDir) == len(cleanHome) && samePathPrefix(cleanDir, cleanHome) {
		return "~"
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(cleanHome, sep) {
		if samePathPrefix(cleanDir, cleanHome) {
			return "~" + sep + cleanDir[len(cleanHome):]
		}
		return dir
	}
	if samePathPrefix(cleanDir, cleanHome+sep) {
		return "~" + cleanDir[len(cleanHome):]
	}
	return dir
}

func samePathPrefix(pathStr, prefix string) bool {
	if len(pathStr) < len(prefix) {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(pathStr[:len(prefix)], prefix)
	}
	return pathStr[:len(prefix)] == prefix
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
	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(theme.SidebarFooterH),
		s.NoShrink(true),
		s.Padding(2, 8, 6, 8),
		s.Gap(4),
		s.Align(s.Center),
	).Children(func() {
		// 左侧：纯净知识库名称 + 双向切换符（常态 text_muted 与右侧齿轮明度平衡，点击向上弹出列表）。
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
				s.Height(26),
				s.Padding(0, 6, 0, 8),
				s.Gap(5),
				s.Radius(theme.RadiusRow),
				s.Justify(s.Start),
				s.Align(s.Center),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
				s.Dynamic(func() s.Attr {
					if proj.VaultMenuOpen.Get() {
						return s.Of(s.Background(paletteOf(c).Hover), s.TextColor(s.Palette.Text))
					}
					return s.Attr{}
				}),
			).
			Children(func() {
				ui.Text(proj.VaultName).Style(
					s.FontSize(theme.FontUIRegular),
					s.FontWeight(s.Medium),
					s.SingleLine(true),
					s.MinWidth(0),
				)
				ui.Icon(theme.IconChevronsUpDown.StaticSVG()).Style(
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

			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.MaxHeight(280),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.For(proj.RecentVaults, func(dir string) string { return dir }, func(dir string) {
						name := filepath.Base(dir)
						shortDir := shortenHomePath(dir)
						isCurrent := func() bool { return proj.VaultRoot.Get() == dir }
						ui.ButtonBase().
							Label(name).
							OnClick(func() {
								proj.VaultMenuOpen.Set(false)
								proj.Ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
							}).
							Style(
								s.Width(s.Fill),
								s.Padding(6, 8),
								s.Gap(8),
								s.Radius(theme.RadiusRow),
								s.Align(s.Center),
								s.Justify(s.Start),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
								s.Dynamic(func() s.Attr {
									if isCurrent() {
										return s.Background(paletteOf(c).CurrentFile)
									}
									return s.Attr{}
								}),
							).
							Children(func() {
								ui.Column().Style(s.Gap(1), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Text(name).Style(
										s.FontSize(theme.FontUIRegular),
										s.FontWeight(s.Medium),
										s.TextColor(s.Palette.Text),
										s.SingleLine(true),
									)
									ui.Text(shortDir).Style(
										s.FontSize(theme.FontUISmall),
										s.TextColor(s.Palette.TextMuted),
										s.SingleLine(true),
									)
								})
								ui.Show(isCurrent, func() {
									ui.Icon(theme.IconCheck.StaticSVG()).Style(
										s.Width(13),
										s.Height(13),
										s.TextColor(s.Palette.Accent),
										s.NoShrink(true),
									)
								})
							})
					})
				})
			})

			ui.Box().Style(s.Width(s.Fill), s.Padding(4, 4)).Children(func() {
				ui.Divider().Style(s.Dynamic(func() s.Attr { return s.Background(paletteOf(c).Separator) }))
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
					s.Gap(7),
					s.TextColor(s.Palette.Text),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).
				Children(func() {
					ui.Icon(theme.IconFolderOpen.StaticSVG()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
					ui.Text("打开其他知识库…").Style(s.FontSize(theme.FontUIRegular))
				})
		}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6})

		// 右侧：单枚静默齿轮图标入口（无文字与快捷键噪音，悬停展示 Tooltip）。
		settingsHovered := ui.NewSignal(false)
		ui.ButtonBase().
			Label("设置").
			Tooltip("设置  "+settingsKey).
			OnHover(settingsHovered.Set).
			OnClick(func() {
				openSettingsWindow(proj, "")
			}).
			Style(
				s.Width(26),
				s.Height(26),
				s.NoShrink(true),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed)),
			).
			Children(func() {
				theme.IconSettings.View(theme.IconOptions{
					Size:       15,
					Color:      s.Palette.TextMuted,
					HoverColor: s.Palette.Text,
					Hovered:    settingsHovered,
				})
			})
	})
}
