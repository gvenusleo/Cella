package ui

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/index"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type paletteRow struct {
	ID          string
	Mode        PickerMode
	Title       string
	Subtitle    string // 路径、摘要或别名提示
	Snippet     string // 仅全文搜索模式的命中上下文
	Shortcut    string // 仅命令面板模式的快捷键提示
	Category    string
	DocPath     string
	BlockStart  int
	SearchQuery string
	CommandID   app.CommandID
	Disabled    bool
	TitleMatch  [][2]int
	SnipMatch   [2]int
	HasSnipHit  bool
}

// effectivePickerMode 统一判定当前检索卡片的实际模式（快速打开下键入 '>' 前缀无缝切入命令模式）。
func effectivePickerMode(mode PickerMode, rawQuery string) (PickerMode, string) {
	if mode == PickerModeQuickOpen {
		trimmedLeft := strings.TrimLeft(rawQuery, " ")
		if rest, ok := strings.CutPrefix(trimmedLeft, ">"); ok {
			return PickerModeCommands, strings.TrimSpace(rest)
		}
	}
	return mode, rawQuery
}

func pickerMaxHeight(winH float32) float32 {
	maxH := float32(460)
	if winH > 0 {
		maxH = min(maxH, max(200, winH-theme.OverlayEdgeMargin*2))
	}
	return maxH
}

// renderUnifiedSearchPalette 渲染 Cella 统一的 560 DIP 居中偏上浮动检索卡片，
// 以一致视觉语言与全键盘契约承载 ⌘P 快速打开、⇧⌘F 全局全文检索与 ⇧⌘P 命令面板。
func renderUnifiedSearchPalette(proj *Projection, winSize ui.Reader[ui.Size]) {
	c := ui.Current()

	rows := ui.NewMemoFunc(func() []paletteRow {
		if !proj.PickerOpen.Get() {
			return nil
		}
		_ = proj.IndexContentGen.Get()
		_ = proj.TreeRoots.Get()
		effectiveMode, query := effectivePickerMode(proj.PickerMode.Get(), proj.PickerQuery.Get())

		switch effectiveMode {
		case PickerModeSearch:
			return buildGlobalSearchRows(proj, query)
		case PickerModeCommands:
			return buildCommandPaletteRows(proj, query)
		default:
			return buildQuickOpenRows(proj, query)
		}
	}, equalPaletteRows)

	selectedID := ui.NewSignal("")
	var pickerList *ui.ListElement[paletteRow, string]

	findSelectedIdx := func(list []paletteRow) int {
		cur := selectedID.Peek()
		if cur == "" {
			return -1
		}
		return slices.IndexFunc(list, func(it paletteRow) bool { return it.ID == cur })
	}

	selectFirstEnabled := func(list []paletteRow, scroll bool) {
		for i, it := range list {
			if !it.Disabled {
				selectedID.Set(it.ID)
				if scroll && pickerList != nil {
					pickerList.ScrollTo(i, 0)
				}
				return
			}
		}
		selectedID.Set("")
	}

	stepSelection := func(delta int) {
		list := rows.Peek()
		if len(list) == 0 {
			return
		}
		cur := findSelectedIdx(list)
		if cur < 0 {
			selectFirstEnabled(list, true)
			return
		}
		dir := 1
		steps := delta
		if delta < 0 {
			dir = -1
			steps = -delta
		}
		idx := cur
		for range steps {
			next := idx + dir
			for next >= 0 && next < len(list) && list[next].Disabled {
				next += dir
			}
			if next < 0 || next >= len(list) {
				break
			}
			idx = next
		}
		if idx != cur && !list[idx].Disabled {
			selectedID.Set(list[idx].ID)
			if pickerList != nil {
				pickerList.ScrollTo(idx, 0)
			}
		}
	}

	activateRow := func(it paletteRow) {
		if it.Disabled {
			return
		}
		proj.PickerOpen.Set(false)
		switch it.Mode {
		case PickerModeCommands:
			proj.RunCommand(it.CommandID)
		case PickerModeSearch:
			proj.JumpToDoc(0, it.DocPath, it.BlockStart, "", it.SearchQuery)
		default:
			proj.Ctrl.Dispatch(app.OpenDocCmd{DocPath: it.DocPath})
		}
	}

	type watchKey struct {
		open  bool
		mode  PickerMode
		query string
		count int
		first string
	}
	ui.Watch(func() watchKey {
		open := proj.PickerOpen.Get()
		mode := proj.PickerMode.Get()
		query := proj.PickerQuery.Get()
		list := rows.Get()
		first := ""
		if len(list) > 0 {
			first = list[0].ID
		}
		return watchKey{open: open, mode: mode, query: query, count: len(list), first: first}
	}, func(cur, prev watchKey) {
		if !cur.open {
			selectedID.Set("")
			return
		}
		list := rows.Peek()
		if !prev.open || cur.mode != prev.mode || cur.query != prev.query || findSelectedIdx(list) < 0 {
			selectFirstEnabled(list, true)
		}
	})

	ui.Dialog(proj.PickerOpen, func(panel ui.Element) {
		panel.Label("检索与命令面板").Style(
			s.Padding(0),
			s.Radius(theme.RadiusPopup),
			s.Overflow(s.Clip),
			s.Dynamic(func() s.Attr {
				ws := winSize.Get()
				w := theme.PickerMaxW
				maxH := pickerMaxHeight(ws.Height)
				var lift float32
				if ws.Width > 0 {
					w = min(w, max(300, ws.Width-theme.OverlayEdgeMargin*2))
				}
				if ws.Height > 460 {
					lift = min(210, (ws.Height-460)*0.62)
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

		var searchIn *ui.TextInputElement

		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			// 顶部 40 DIP 无边框输入行 + 模式切换分段。
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(40),
				s.Padding(0, 10, 0, 12),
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

				searchIn = ui.TextInput(proj.PickerQuery).
					Placeholder(func() string {
						switch proj.PickerMode.Get() {
						case PickerModeSearch:
							return "搜索全库笔记正文与标题…"
						case PickerModeCommands:
							return "输入命令名称或关键词…"
						default:
							return "输入文件名、标题或别名快速打开（键入 > 切命令）…"
						}
					}).
					OnSubmit(func() {
						list := rows.Peek()
						if len(list) == 0 {
							return
						}
						idx := findSelectedIdx(list)
						if idx < 0 {
							idx = 0
						}
						activateRow(list[idx])
					})
				searchIn.
					Label("检索输入").
					Role(ui.RoleComboBox).
					FocusRing(false).
					AutoFocus().
					OnKey(func(ev ui.KeyEvent) bool {
						if ev.Key == ui.KeyEscape {
							proj.PickerOpen.Set(false)
							return true
						}
						if ev.Mods == ui.Cmd && ev.Key == ui.KeyP {
							proj.OpenPicker(PickerModeQuickOpen)
							return true
						}
						if ev.Mods == (ui.Cmd|ui.Shift) && ev.Key == ui.KeyF {
							proj.OpenPicker(PickerModeSearch)
							return true
						}
						if ev.Mods == (ui.Cmd|ui.Shift) && ev.Key == ui.KeyP {
							proj.OpenPicker(PickerModeCommands)
							return true
						}
						if ev.Mods != 0 {
							return false
						}
						switch ev.Key {
						case ui.KeyDown:
							stepSelection(1)
							return true
						case ui.KeyUp:
							stepSelection(-1)
							return true
						case ui.KeyPageDown:
							stepSelection(8)
							return true
						case ui.KeyPageUp:
							stepSelection(-8)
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
				searchIn.AutoComplete(ui.AutoCompleteList).HasPopup(ui.PopupListBox).Expanded(true)

				// 极简三模式分段胶囊（点击无缝切换，同时保持输入框焦点）。
				renderPickerModeTabs(c, proj, func() {
					if searchIn != nil && searchIn.Valid() {
						searchIn.Focus()
					}
				})
			})

			rowH := ui.NewMemo(func() float32 {
				effMode, _ := effectivePickerMode(proj.PickerMode.Get(), proj.PickerQuery.Get())
				if effMode == PickerModeSearch {
					return 50
				}
				return 32
			})

			ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
				pickerList = ui.List(
					rows,
					func(it paletteRow) string { return it.ID },
					func(it paletteRow, r ui.ListRow) {
						r.Element().
							Disabled(it.Disabled).
							OnClick(func() { activateRow(it) })
						ui.Effect(func() {
							if r.Selected() && searchIn != nil && searchIn.Valid() {
								searchIn.ActiveDescendant(r.Element())
							}
						})
						renderPaletteRowContent(c, it, r)
					},
				).
					KeepFocus().
					Select(selectedID).
					RowHeight(rowH.Peek()).
					RowStyle(s.Padding(1, 6)).
					RowLabel(func(it paletteRow) string {
						if it.DocPath != "" {
							return it.DocPath
						}
						return it.Title
					})
				ui.OnCleanup(func() {
					pickerList = nil
				})
				pickerList.SelectionColor(s.Transparent)
				if searchIn != nil {
					searchIn.Controls(pickerList.Element)
				}
				ui.Watch(rowH.Get, func(h, _ float32) {
					if pickerList != nil {
						pickerList.RowHeight(h)
					}
				})
				pickerList.Label("检索结果列表").
					FocusRing(false).
					Style(
						s.Width(s.Fill),
						s.Padding(5, 0),
						s.Dynamic(func() s.Attr {
							hRow := rowH.Get()
							avail := min(float32(394), max(float32(100), pickerMaxHeight(winSize.Get().Height)-42))
							// 按整行高度向下对齐，避免静止状态下末行被面板底边裁切半截。
							maxRows := max(1, int((avail-10)/hRow))
							maxListH := float32(maxRows)*hRow + 10
							h := min(maxListH, float32(len(rows.Get()))*hRow+10)
							return s.Height(h)
						}),
					)
			}, func() {
				pickerList = nil
				ui.Box().Style(s.Width(s.Fill), s.Padding(22, 12), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						effMode, effQuery := effectivePickerMode(proj.PickerMode.Get(), proj.PickerQuery.Get())
						switch effMode {
						case PickerModeSearch:
							if strings.TrimSpace(effQuery) == "" {
								return "输入关键词检索全库笔记正文、标题与代码块"
							}
							return "未找到匹配的内容"
						case PickerModeCommands:
							return "未找到匹配的命令"
						default:
							return "未找到匹配的笔记"
						}
					}).Role(ui.RoleStatus).Style(
						s.FontSize(theme.FontUIRegular),
						s.TextColor(s.Palette.TextMuted),
					)
				})
			})
		})
	})
}

func renderPickerModeTabs(c *ui.Context, proj *Projection, refocus func()) {
	modes := []struct {
		mode  PickerMode
		label string
	}{
		{PickerModeQuickOpen, "打开"},
		{PickerModeSearch, "全文"},
		{PickerModeCommands, "命令"},
	}
	ui.Row().KeepFocus().Style(
		s.Padding(2),
		s.Gap(2),
		s.Radius(theme.RadiusRow),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			return s.Background(paletteOf(c).SegmentTrack)
		}),
	).Children(func() {
		for _, m := range modes {
			ui.Box().
				KeepFocus().
				Role(ui.RoleTab).
				Label("切换至"+m.label+"模式").
				OnClick(func() {
					// 若原查询处于 QuickOpen 的 `>` 命令前缀态，显式切换模式时剥离前缀以免残留 `>`。
					if proj.PickerMode.Peek() == PickerModeQuickOpen {
						trimmedLeft := strings.TrimLeft(proj.PickerQuery.Peek(), " ")
						if rest, ok := strings.CutPrefix(trimmedLeft, ">"); ok {
							proj.PickerQuery.Set(strings.TrimLeft(rest, " "))
						}
					}
					proj.PickerMode.Set(m.mode)
					refocus()
				}).
				Style(
					s.Height(22),
					s.Padding(0, 8),
					s.Radius(theme.RadiusRow-1),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Dynamic(func() s.Attr {
						p := paletteOf(c)
						effMode, _ := effectivePickerMode(proj.PickerMode.Get(), proj.PickerQuery.Get())
						if effMode == m.mode {
							return s.Of(s.Background(p.SegmentRaised), s.TextColor(p.Text))
						}
						return s.Of(s.TextColor(p.TextMuted), s.Hover(s.TextColor(p.Text)))
					}),
				).
				Children(func() {
					ui.Text(m.label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.NoWrap(true))
				})
		}
	})
}

func renderPaletteRowContent(c *ui.Context, it paletteRow, r ui.ListRow) {
	if it.Mode == PickerModeSearch {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Height(48),
			s.Padding(5, 10),
			s.Gap(2),
			s.Radius(theme.RadiusRow),
			s.Justify(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Dynamic(func() s.Attr {
				p := paletteOf(c)
				if r.Selected() {
					return s.Of(s.Background(p.Selected), s.Hover(s.Background(p.Selected)))
				}
				return s.Attr{}
			}),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					renderFileKindIcon(it.DocPath, 13)
					ui.Text(it.Title).Style(
						s.FontSize(theme.FontUIRegular),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.Text),
						s.SingleLine(true),
					)
				})
				ui.Text(it.Subtitle).Style(
					s.FontSize(11),
					s.TextColor(s.Palette.TextMuted),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			})
			renderHighlightedLine(c, it.Snippet, singleRangeSlice(it.SnipMatch, it.HasSnipHit), theme.FontUISmall, true)
		})
		return
	}

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(30),
		s.Padding(0, 10),
		s.Gap(8),
		s.Radius(theme.RadiusRow),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Disabled(s.Opacity(0.45)),
		s.Dynamic(func() s.Attr {
			p := paletteOf(c)
			if r.Selected() && !it.Disabled {
				return s.Of(s.Background(p.Selected), s.Hover(s.Background(p.Selected)))
			}
			return s.Attr{}
		}),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			if it.Mode == PickerModeCommands {
				if it.Category != "" {
					ui.Text(it.Category).Style(
						s.FontSize(11),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
						s.NoShrink(true),
					)
				}
			} else {
				renderFileKindIcon(it.DocPath, 13)
			}
			renderHighlightedLine(c, it.Title, it.TitleMatch, theme.FontUIRegular, false)
		})
		if it.Shortcut != "" {
			ui.Text(it.Shortcut).Style(
				s.FontSize(theme.FontUISmall),
				s.TextColor(s.Palette.TextMuted),
				s.NoWrap(true),
				s.NoShrink(true),
			)
		} else if it.Subtitle != "" {
			ui.Text(it.Subtitle).Style(
				s.FontSize(theme.FontUISmall),
				s.TextColor(s.Palette.TextMuted),
				s.SingleLine(true),
				s.NoShrink(true),
			)
		}
	})
}

func renderHighlightedLine(c *ui.Context, text string, ranges [][2]int, fontSize float32, mutedBase bool) {
	if text == "" {
		return
	}
	if len(ranges) == 0 {
		st := s.Of(s.FontSize(fontSize), s.SingleLine(true))
		if mutedBase {
			st = s.Of(st, s.TextColor(s.Palette.TextMuted))
		} else {
			st = s.Of(st, s.TextColor(s.Palette.Text))
		}
		ui.Text(text).Style(st)
		return
	}

	ui.Spans(func() []ui.Span {
		p := paletteOf(c)
		baseCol := p.Text
		if mutedBase {
			baseCol = p.TextMuted
		}
		baseSt := s.Of(s.FontSize(fontSize), s.TextColor(baseCol))
		hiSt := s.Of(s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(p.Accent))
		if mutedBase {
			hiSt = s.Of(hiSt, s.TextColor(p.Text), s.Background(p.SearchMatch), s.Radius(2))
		}

		spans := make([]ui.Span, 0, len(ranges)*2+1)
		pos := 0
		for _, rg := range ranges {
			rs := min(max(rg[0], pos), len(text))
			re := min(max(rg[1], rs), len(text))
			if rs > pos {
				spans = append(spans, ui.Span{Text: text[pos:rs], Style: baseSt})
			}
			if re > rs {
				spans = append(spans, ui.Span{Text: text[rs:re], Style: hiSt})
			}
			pos = re
		}
		if pos < len(text) {
			spans = append(spans, ui.Span{Text: text[pos:], Style: baseSt})
		}
		return spans
	}).Style(s.SingleLine(true), s.MinWidth(0))
}

func singleRangeSlice(r [2]int, ok bool) [][2]int {
	if !ok || r[1] <= r[0] {
		return nil
	}
	return [][2]int{r}
}

func buildQuickOpenRows(proj *Projection, query string) []paletteRow {
	idx := proj.Ctrl.Index()
	if idx == nil {
		return nil
	}
	hits := idx.QuickOpen(query, 60)
	rows := make([]paletteRow, 0, len(hits))
	for _, h := range hits {
		base := path.Base(h.Path)
		displayName := base
		if strings.HasSuffix(strings.ToLower(base), ".md") && len(base) > 3 {
			displayName = base[:len(base)-3]
		}
		dir := path.Dir(h.Path)
		if dir == "." {
			dir = ""
		}
		sub := dir
		var titleMatch [][2]int
		switch h.MatchedIn {
		case "name":
			titleMatch = h.MatchBytes
		case "title":
			if h.Title != "" && h.Title != displayName {
				displayName = h.Title
				titleMatch = h.MatchBytes
			}
		case "alias":
			if h.MatchedAlias != "" {
				if sub != "" {
					sub = h.MatchedAlias + " · " + sub
				} else {
					sub = h.MatchedAlias
				}
			}
		}
		rows = append(rows, paletteRow{
			ID:         "open:" + h.Path + "\x00" + query,
			Mode:       PickerModeQuickOpen,
			Title:      displayName,
			Subtitle:   sub,
			DocPath:    h.Path,
			TitleMatch: titleMatch,
		})
	}
	return rows
}

func buildGlobalSearchRows(proj *Projection, query string) []paletteRow {
	idx := proj.Ctrl.Index()
	trimmed := strings.TrimSpace(query)
	if idx == nil || trimmed == "" {
		return nil
	}
	terms := strings.Fields(trimmed)
	firstTerm := ""
	if len(terms) > 0 {
		firstTerm = terms[0]
	}
	hits := idx.SearchFullText(trimmed, 80)
	rows := make([]paletteRow, 0, len(hits))
	for i, h := range hits {
		rows = append(rows, paletteRow{
			ID:          fmt.Sprintf("search:%d:%s:%d:%s", i, h.Path, h.BlockStart, trimmed),
			Mode:        PickerModeSearch,
			Title:       cmp.Or(h.Title, path.Base(h.Path)),
			Subtitle:    h.Path,
			Snippet:     h.Snippet,
			DocPath:     h.Path,
			BlockStart:  h.BlockStart,
			SearchQuery: cmp.Or(h.MatchedTerm, firstTerm),
			SnipMatch:   [2]int{h.MatchStart, h.MatchEnd},
			HasSnipHit:  h.MatchEnd > h.MatchStart,
		})
	}
	return rows
}

func buildCommandPaletteRows(proj *Projection, query string) []paletteRow {
	cmds := proj.Commands()
	trimmed := strings.TrimSpace(query)

	type scoredCmd struct {
		cmd        CommandEntry
		score      int
		titleMatch [][2]int
	}
	var matched []scoredCmd
	for _, cmd := range cmds {
		if trimmed == "" {
			matched = append(matched, scoredCmd{cmd: cmd})
			continue
		}
		scTitle, rsTitle, okTitle := index.FuzzyMatch(cmd.Title, trimmed)
		scKey, _, okKey := index.FuzzyMatch(cmd.Title+" "+cmd.Keywords+" "+cmd.Category, trimmed)
		if !okTitle && !okKey {
			continue
		}
		best := scKey
		if okTitle {
			scTitle += 500
			if !okKey || scTitle >= scKey {
				best = scTitle
			}
		}
		matched = append(matched, scoredCmd{
			cmd:        cmd,
			score:      best,
			titleMatch: rsTitle,
		})
	}
	if trimmed != "" {
		slices.SortStableFunc(matched, func(a, b scoredCmd) int {
			return cmp.Compare(b.score, a.score)
		})
	}
	rows := make([]paletteRow, 0, len(matched))
	for _, sc := range matched {
		rows = append(rows, paletteRow{
			ID:         fmt.Sprintf("cmd:%s:%t:%s", sc.cmd.ID, sc.cmd.Disabled, trimmed),
			Mode:       PickerModeCommands,
			Title:      sc.cmd.Title,
			Category:   sc.cmd.Category,
			Shortcut:   sc.cmd.Shortcut,
			CommandID:  sc.cmd.ID,
			Disabled:   sc.cmd.Disabled,
			TitleMatch: sc.titleMatch,
		})
	}
	return rows
}

func equalPaletteRows(a, b []paletteRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Title != b[i].Title ||
			a[i].Subtitle != b[i].Subtitle ||
			a[i].Snippet != b[i].Snippet ||
			a[i].Disabled != b[i].Disabled ||
			a[i].SnipMatch != b[i].SnipMatch ||
			!slices.Equal(a[i].TitleMatch, b[i].TitleMatch) {
			return false
		}
	}
	return true
}
