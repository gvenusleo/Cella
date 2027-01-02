package ui

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderInspectorIsland 渲染右侧按需检视抽屉（10 DIP 独立圆角岛，与侧栏岛及内容岛顶栏严格齐平）。
func renderInspectorIsland(
	proj *Projection,
	titleBar ui.Reader[ui.TitleBar],
) {
	c := ui.Current()

	// 仅 Markdown 文档（或空态）展示大纲标签；纯文本文件自动隐藏大纲并切至信息视图，不覆写用户持久化偏好。
	outlineSupported := ui.NewMemo(func() bool {
		_ = proj.VaultGen.Get()
		_ = proj.ActivePaneID.Get()
		_ = proj.Panes.Get()
		docPath := proj.ActiveDocPath.Get()
		if docPath == "" {
			return true
		}
		ap := proj.ActivePane()
		if ap == nil || !ap.DocReady.Get() {
			return true
		}
		return ap.DocKind.Get() == ext.DocKind("markdown")
	})

	effectiveTab := ui.NewMemo(func() string {
		tab := proj.InspectorTab.Get()
		if tab == "outline" && !outlineSupported.Get() {
			return "info"
		}
		return tab
	})

	ui.Column().
		Role(ui.RoleComplementary).
		Label("右侧检视抽屉").
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Radius(theme.RadiusIsland),
			s.Background(s.Palette.Surface),
			s.Overflow(s.Clip),
		).
		Children(func() {
			// 顶部 40 DIP 融合头栏：三枚极简标签页（大纲 / 反链 / 信息），自动避让 Windows/Linux 右侧系统按钮。
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(theme.TopBarHeight),
				s.NoShrink(true),
				s.Align(s.Center),
				s.Gap(4),
				s.Dynamic(func() s.Attr {
					tb := titleBar.Get()
					rightPad := float32(10)
					if tb.Right > 0 {
						rightPad = max(rightPad, tb.Right+6-theme.IslandMargin)
					}
					return s.Padding(0, rightPad, 0, 10)
				}),
			).Children(func() {
				renderInspectorTabs(c, proj, outlineSupported, effectiveTab)
				ui.Box().DragWindow().Style(s.Grow(1), s.Height(s.Fill))
			})

			// 主体滚动容器：按当前活动标签渲染大纲、反向链接或信息与属性。
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(4, 10, 16, 10),
					s.Gap(8),
				).Children(func() {
					ui.Dynamic(func() {
						switch effectiveTab.Get() {
						case "backlinks":
							renderInspectorBacklinks(c, proj)
						case "info":
							renderInspectorInfo(c, proj)
						default:
							renderInspectorOutline(c, proj)
						}
					})
				})
			})
		})
}

func renderInspectorTabs(
	c *ui.Context,
	proj *Projection,
	outlineSupported *ui.Memo[bool],
	effectiveTab *ui.Memo[string],
) {
	renderTab := func(id, label string) {
		ui.ButtonBase().
			Label(label).
			OnClick(func() {
				proj.Ctrl.Dispatch(app.SetInspectorTabCmd{Tab: id})
			}).
			Style(
				s.Height(22),
				s.Padding(0, 10),
				s.Radius(theme.RadiusRow-1),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					if effectiveTab.Get() == id {
						return s.Of(s.Background(p.SegmentRaised), s.TextColor(p.Text))
					}
					return s.Of(s.TextColor(p.TextMuted), s.Hover(s.TextColor(p.Text)))
				}),
			).
			Children(func() {
				ui.Text(label).Style(s.FontSize(theme.FontUISmall), s.FontWeight(s.Medium), s.NoWrap(true))
			})
	}
	ui.Row().Style(
		s.Padding(2),
		s.Gap(2),
		s.Radius(theme.RadiusRow),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			return s.Background(paletteOf(c).SegmentTrack)
		}),
	).Children(func() {
		ui.Show(outlineSupported, func() {
			renderTab("outline", "大纲")
		})
		renderTab("backlinks", "反链")
		renderTab("info", "信息")
	})
}

func renderInspectorOutline(c *ui.Context, proj *Projection) {
	type outlineItem struct {
		idx        int
		level      int
		minLevel   int
		text       string
		byteOffset int
	}

	headingsMemo := ui.NewMemoFunc(func() []ext.ExtractedHeading {
		_ = proj.VaultGen.Get()
		docPath := proj.ActiveDocPath.Get()
		_ = proj.IndexContentGen.Get()
		if docPath == "" || proj.Ctrl.Index() == nil {
			return nil
		}
		return proj.Ctrl.Index().Headings(docPath)
	}, slices.Equal)

	activeHeadingIdx := ui.NewMemo(func() int {
		hs := headingsMemo.Get()
		if len(hs) == 0 {
			return -1
		}
		_ = proj.VaultGen.Get()
		_ = proj.ActivePaneID.Get()
		_ = proj.Panes.Get()
		ap := proj.ActivePane()
		if ap == nil {
			return -1
		}
		cursor := ap.CursorByte.Get()
		best := -1
		for i, h := range hs {
			if h.ByteOffset <= cursor {
				best = i
			} else {
				break
			}
		}
		return best
	})

	itemsMemo := ui.NewMemoFunc(func() []outlineItem {
		hs := headingsMemo.Get()
		if len(hs) == 0 {
			return nil
		}
		minLvl := 6
		for _, h := range hs {
			if h.Level < minLvl {
				minLvl = h.Level
			}
		}
		out := make([]outlineItem, len(hs))
		for i, h := range hs {
			out[i] = outlineItem{
				idx:        i,
				level:      h.Level,
				minLevel:   minLvl,
				text:       h.Text,
				byteOffset: h.ByteOffset,
			}
		}
		return out
	}, slices.Equal)

	ui.Show(func() bool { return proj.ActiveDocPath.Get() == "" }, func() {
		renderInspectorEmpty("打开笔记后查看文档大纲")
	}, func() {
		ui.Show(func() bool { return len(itemsMemo.Get()) == 0 }, func() {
			renderInspectorEmpty("当前文档暂无标题")
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				ui.For(itemsMemo, func(it outlineItem) string {
					return fmt.Sprintf("%d:%d:%s", it.idx, it.byteOffset, it.text)
				}, func(it outlineItem) {
					indent := float32(max(0, it.level-it.minLevel)) * 12
					ui.ButtonBase().
						Label(it.text).
						Tooltip(it.text).
						OnClick(func() {
							docPath := proj.ActiveDocPath.Peek()
							if docPath != "" {
								proj.JumpToDoc(0, docPath, it.byteOffset, "", "")
							}
						}).
						Style(
							s.Width(s.Fill),
							s.Height(theme.TreeRowHeight),
							s.Padding(0, 8, 0, 8+indent),
							s.Gap(6),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Justify(s.Start),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
							s.Dynamic(func() s.Attr {
								p := paletteOf(c)
								if activeHeadingIdx.Get() == it.idx {
									return s.Of(s.Background(p.CurrentFile), s.TextColor(p.Text), s.FontWeight(s.Medium))
								}
								return s.TextColor(p.TextMuted)
							}),
						).
						Children(func() {
							ui.Text(fmt.Sprintf("H%d", it.level)).Style(
								s.FontSize(10),
								s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									p := paletteOf(c)
									if activeHeadingIdx.Get() == it.idx {
										return s.TextColor(p.Accent)
									}
									return s.TextColor(p.TextDim)
								}),
							)
							ui.Text(it.text).Style(
								s.FontSize(theme.FontUIRegular),
								s.SingleLine(true),
								s.Grow(1),
								s.MinWidth(0),
							)
						})
				})
			})
		})
	})
}

type backlinkGroup struct {
	SourcePath  string
	SourceTitle string
	Items       []index.Backlink
}

func equalBacklinkGroups(a, b []backlinkGroup) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].SourcePath != b[i].SourcePath || a[i].SourceTitle != b[i].SourceTitle || !slices.Equal(a[i].Items, b[i].Items) {
			return false
		}
	}
	return true
}

func renderInspectorBacklinks(c *ui.Context, proj *Projection) {
	groupsMemo := ui.NewMemoFunc(func() []backlinkGroup {
		_ = proj.VaultGen.Get()
		docPath := proj.ActiveDocPath.Get()
		_ = proj.IndexContentGen.Get()
		if docPath == "" || proj.Ctrl.Index() == nil {
			return nil
		}
		bls := proj.Ctrl.Index().Backlinks(docPath)
		if len(bls) == 0 {
			return nil
		}
		var groups []backlinkGroup
		for _, bl := range bls {
			if n := len(groups); n > 0 && groups[n-1].SourcePath == bl.SourcePath {
				groups[n-1].Items = append(groups[n-1].Items, bl)
				continue
			}
			groups = append(groups, backlinkGroup{
				SourcePath:  bl.SourcePath,
				SourceTitle: cmp.Or(bl.SourceTitle, path.Base(bl.SourcePath)),
				Items:       []index.Backlink{bl},
			})
		}
		return groups
	}, equalBacklinkGroups)

	totalCount := ui.NewMemo(func() int {
		n := 0
		for _, g := range groupsMemo.Get() {
			n += len(g.Items)
		}
		return n
	})

	ui.Show(func() bool { return proj.ActiveDocPath.Get() == "" }, func() {
		renderInspectorEmpty("打开笔记后查看反向链接")
	}, func() {
		ui.Show(func() bool { return len(groupsMemo.Get()) == 0 }, func() {
			renderInspectorEmpty("暂无其他笔记引用此文档")
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("共 %d 处反向链接", totalCount.Get())
				}).Style(
					s.FontSize(theme.FontUISmall),
					s.TextColor(s.Palette.TextMuted),
					s.Padding(0, 4),
				)

				ui.For(groupsMemo, func(g backlinkGroup) string { return g.SourcePath }, func(g backlinkGroup) {
					srcPath := g.SourcePath
					groupItems := ui.NewMemoFunc(func() []index.Backlink {
						for _, cur := range groupsMemo.Get() {
							if cur.SourcePath == srcPath {
								return cur.Items
							}
						}
						return nil
					}, slices.Equal)
					groupTitle := ui.NewMemo(func() string {
						for _, cur := range groupsMemo.Get() {
							if cur.SourcePath == srcPath {
								return cur.SourceTitle
							}
						}
						return g.SourceTitle
					})

					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(8),
						s.Gap(6),
						s.Radius(theme.RadiusRow),
						s.Dynamic(func() s.Attr {
							return s.Background(paletteOf(c).GroupBg)
						}),
					).Children(func() {
						// 来源文档标题行（点击直接打开该文档）。
						ui.ButtonBase().
							Label(groupTitle).
							Tooltip(srcPath).
							OnClick(func() {
								proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: srcPath})
							}).
							Style(
								s.Width(s.Fill),
								s.Padding(2, 4),
								s.Gap(6),
								s.Radius(4),
								s.Align(s.Center),
								s.Justify(s.Start),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								renderFileKindIcon(srcPath, 13)
								ui.Text(groupTitle).Style(
									s.FontSize(theme.FontUIRegular),
									s.FontWeight(s.Medium),
									s.TextColor(s.Palette.Text),
									s.SingleLine(true),
									s.Grow(1),
									s.MinWidth(0),
								)
								ui.Text(func() string {
									return fmt.Sprintf("%d", len(groupItems.Get()))
								}).Style(
									s.FontSize(11),
									s.TextColor(s.Palette.TextMuted),
									s.NoShrink(true),
								)
							})

						// 该文档内的逐条引用上下文摘录。
						ui.For(groupItems, func(bl index.Backlink) string {
							return fmt.Sprintf("%d:%d:%s:%s", bl.Line, bl.Start, bl.Target, bl.Context)
						}, func(bl index.Backlink) {
							snippet := strings.TrimSpace(bl.Context)
							if snippet == "" {
								snippet = bl.Target
							}
							ui.ButtonBase().
								Label(fmt.Sprintf("%s 第 %d 行", groupTitle.Peek(), bl.Line)).
								OnClick(func() {
									proj.JumpToDoc(0, bl.SourcePath, bl.Start, "", "")
								}).
								Style(
									s.Width(s.Fill),
									s.Padding(5, 6),
									s.Gap(6),
									s.Radius(4),
									s.Align(s.Start),
									s.Justify(s.Start),
									s.Hover(s.Background(s.Palette.SurfaceHover)),
								).
								Children(func() {
									ui.Text(fmt.Sprintf("L%d", bl.Line)).Style(
										s.FontSize(11),
										s.NoShrink(true),
										s.Dynamic(func() s.Attr {
											return s.TextColor(paletteOf(c).TextDim)
										}),
									)
									ui.Text(snippet).Style(
										s.FontSize(theme.FontUISmall),
										s.LineHeight(theme.LineUISmall),
										s.TextColor(s.Palette.TextMuted),
										s.Grow(1),
										s.MinWidth(0),
									)
								})
						})
					})
				})
			})
		})
	})
}

type inspectorPropRow struct {
	key string
	val string
}

type inspectorInfoSnap struct {
	docPath     string
	wordSummary string
	totalChars  string
	readStr     string
	countsStr   string
	modStr      string
	props       []inspectorPropRow
}

func equalInspectorInfo(a, b inspectorInfoSnap) bool {
	return a.docPath == b.docPath &&
		a.wordSummary == b.wordSummary &&
		a.totalChars == b.totalChars &&
		a.readStr == b.readStr &&
		a.countsStr == b.countsStr &&
		a.modStr == b.modStr &&
		slices.Equal(a.props, b.props)
}

func renderInspectorInfo(c *ui.Context, proj *Projection) {
	infoMemo := ui.NewMemoFunc(func() inspectorInfoSnap {
		_ = proj.VaultGen.Get()
		docPath := proj.ActiveDocPath.Get()
		_ = proj.IndexContentGen.Get()
		if docPath == "" {
			return inspectorInfoSnap{}
		}
		idx := proj.Ctrl.Index()
		var (
			meta  index.DocMeta
			has   bool
			blCnt int
		)
		if idx != nil {
			meta, has = idx.Doc(docPath)
			blCnt = len(idx.Backlinks(docPath))
		}

		// 估算阅读时长（中文 400 字/分钟，英文 200 词/分钟）。
		minutes := 0
		if has && (meta.CJKChars > 0 || meta.LatinWords > 0) {
			rawMin := float64(meta.CJKChars)/400.0 + float64(meta.LatinWords)/200.0
			minutes = max(1, int(math.Ceil(rawMin)))
		}
		readStr := "不足 1 分钟"
		if minutes > 0 {
			readStr = fmt.Sprintf("约 %d 分钟", minutes)
		}

		wordSummary := "0"
		if has {
			switch {
			case meta.CJKChars > 0 && meta.LatinWords > 0:
				wordSummary = fmt.Sprintf("%d 中文 · %d 英文词", meta.CJKChars, meta.LatinWords)
			case meta.CJKChars > 0:
				wordSummary = fmt.Sprintf("%d 字", meta.CJKChars)
			case meta.LatinWords > 0:
				wordSummary = fmt.Sprintf("%d 词", meta.LatinWords)
			}
		}

		modStr := "未记录"
		if has && meta.ModTimeUnixNano > 0 {
			modStr = time.Unix(0, meta.ModTimeUnixNano).Format("2006-01-02 15:04")
		}

		var props []inspectorPropRow
		if has && len(meta.Properties) > 0 {
			keys := make([]string, 0, len(meta.Properties))
			for k := range meta.Properties {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			props = make([]inspectorPropRow, len(keys))
			for i, k := range keys {
				props[i] = inspectorPropRow{
					key: k,
					val: formatInspectorPropValue(meta.Properties[k]),
				}
			}
		}

		return inspectorInfoSnap{
			docPath:     docPath,
			wordSummary: wordSummary,
			totalChars:  fmt.Sprintf("%d", meta.TotalChars),
			readStr:     readStr,
			countsStr:   fmt.Sprintf("%d / %d / %d", len(meta.Headings), len(meta.Links), blCnt),
			modStr:      modStr,
			props:       props,
		}
	}, equalInspectorInfo)

	propsMemo := ui.NewMemoFunc(func() []inspectorPropRow {
		return infoMemo.Get().props
	}, slices.Equal)

	ui.Show(func() bool { return infoMemo.Get().docPath == "" }, func() {
		renderInspectorEmpty("打开笔记后查看文档信息与属性")
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			// 1. 统计卡片（细粒度文本绑定，避免每次防抖索引重建整棵卡片节点）。
			renderInspectorSectionCard(c, "文档统计", func() {
				renderInspectorKVRow(c, "字数", func() string { return infoMemo.Get().wordSummary }, false)
				renderInspectorKVRow(c, "字符数", func() string { return infoMemo.Get().totalChars }, true)
				renderInspectorKVRow(c, "预计阅读", func() string { return infoMemo.Get().readStr }, true)
				renderInspectorKVRow(c, "标题 / 出链 / 反链", func() string { return infoMemo.Get().countsStr }, true)
				renderInspectorKVRow(c, "修改时间", func() string { return infoMemo.Get().modStr }, true)
			})

			// 2. 路径卡片（带在文件管理器中定位操作）。
			renderInspectorSectionCard(c, "文件位置", func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
					ui.Text(func() string { return infoMemo.Get().docPath }).Style(
						s.FontSize(theme.FontUISmall),
						s.TextColor(s.Palette.Text),
					)
				})
				ui.Box().Style(
					s.Width(s.Fill),
					s.Padding(4, 4),
					s.BorderWidth(1, 0, 0, 0),
					s.Dynamic(func() s.Attr { return s.BorderColor(paletteOf(c).Separator) }),
				).Children(func() {
					ui.ButtonBase().
						Label("在文件管理器中显示").
						OnClick(func() {
							if p := infoMemo.Peek().docPath; p != "" {
								proj.Ctrl.Dispatch(app.RevealDocCmd{DocPath: p})
							}
						}).
						Style(
							s.Width(s.Fill),
							s.Height(24),
							s.Padding(0, 6),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Justify(s.Start),
							s.TextColor(s.Palette.Accent),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).
						Children(func() {
							ui.Text("在文件管理器中显示").Style(s.FontSize(theme.FontUISmall))
						})
				})
			})

			// 3. Frontmatter 属性只读概览（有属性时展示）。
			ui.Show(func() bool { return len(propsMemo.Get()) > 0 }, func() {
				renderInspectorSectionCard(c, "文档属性", func() {
					ui.For(propsMemo, func(r inspectorPropRow) string { return r.key }, func(r inspectorPropRow) {
						propKey := r.key
						valFn := func() string {
							for _, cur := range propsMemo.Get() {
								if cur.key == propKey {
									return cur.val
								}
							}
							return r.val
						}
						isFirst := func() bool {
							list := propsMemo.Get()
							return len(list) > 0 && list[0].key == propKey
						}
						renderInspectorDynamicKVRow(c, propKey, valFn, isFirst)
					})
					ui.Box().Style(
						s.Width(s.Fill),
						s.Padding(4, 4),
						s.BorderWidth(1, 0, 0, 0),
						s.Dynamic(func() s.Attr { return s.BorderColor(paletteOf(c).Separator) }),
					).Children(func() {
						ui.ButtonBase().
							Label("跳至文首编辑属性").
							OnClick(func() {
								if p := infoMemo.Peek().docPath; p != "" {
									proj.JumpToDoc(0, p, 0, "", "")
								}
							}).
							Style(
								s.Width(s.Fill),
								s.Height(24),
								s.Padding(0, 6),
								s.Radius(theme.RadiusRow),
								s.Align(s.Center),
								s.Justify(s.Start),
								s.TextColor(s.Palette.Accent),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								ui.Text("跳至文首编辑").Style(s.FontSize(theme.FontUISmall))
							})
					})
				})
			})
		})
	})
}

func renderInspectorSectionCard(c *ui.Context, title string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(title).Style(
			s.FontSize(theme.FontUISmall),
			s.FontWeight(s.Medium),
			s.TextColor(s.Palette.TextMuted),
			s.Padding(0, 4),
		)
		ui.Column().Style(
			s.Width(s.Fill),
			s.Radius(theme.RadiusRow),
			s.Overflow(s.Clip),
			s.Dynamic(func() s.Attr { return s.Background(paletteOf(c).GroupBg) }),
		).Children(body)
	})
}

func renderInspectorKVRow(c *ui.Context, key string, val func() string, withTopSep bool) {
	st := s.Of(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Gap(8),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	)
	if withTopSep {
		st = s.Of(st, s.BorderWidth(1, 0, 0, 0), s.Dynamic(func() s.Attr {
			return s.BorderColor(paletteOf(c).Separator)
		}))
	}
	ui.Row().Style(st).Children(func() {
		ui.Text(key).Style(
			s.FontSize(theme.FontUISmall),
			s.TextColor(s.Palette.TextMuted),
			s.NoShrink(true),
		)
		ui.Text(val).Style(
			s.FontSize(theme.FontUISmall),
			s.TextColor(s.Palette.Text),
			s.SingleLine(true),
		)
	})
}

func renderInspectorDynamicKVRow(c *ui.Context, key string, val func() string, isFirst func() bool) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Gap(8),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Dynamic(func() s.Attr {
			if isFirst() {
				return s.Attr{}
			}
			return s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(paletteOf(c).Separator))
		}),
	).Children(func() {
		ui.Text(key).Style(
			s.FontSize(theme.FontUISmall),
			s.TextColor(s.Palette.TextMuted),
			s.NoShrink(true),
		)
		ui.Text(val).Style(
			s.FontSize(theme.FontUISmall),
			s.TextColor(s.Palette.Text),
			s.SingleLine(true),
		)
	})
}

func formatInspectorPropValue(v any) string {
	switch x := v.(type) {
	case string:
		return cmp.Or(x, "空")
	case []string:
		if len(x) == 0 {
			return "空"
		}
		return strings.Join(x, "、")
	default:
		return fmt.Sprintf("%v", v)
	}
}

func renderInspectorEmpty(msg string) {
	ui.Box().Style(
		s.Width(s.Fill),
		s.Padding(36, 12),
		s.Align(s.Center),
		s.Justify(s.Center),
	).Children(func() {
		ui.Text(msg).Style(
			s.FontSize(theme.FontUISmall),
			s.TextColor(s.Palette.TextMuted),
		)
	})
}
