package view

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	wikiSuggestMaxRows = 8
	wikiSuggestRowH    = float32(28)
	wikiSuggestW       = float32(320)
	wikiSuggestLookBk  = 256
)

type wikiSuggestItem struct {
	ID          string
	Title       string
	Subtitle    string
	DocPath     string
	HeadingText string
	HeadingLvl  int
	IsHeading   bool
}

type wikiSuggestState struct {
	visible      bool
	x            float32
	y            float32
	maxW         float32
	triggerStart int
	notePrefix   string // 标题补全模式下 '#' 之前已输入的笔记目标部分
	query        string
	items        []wikiSuggestItem
	selected     int
}

func equalWikiSuggest(a, b wikiSuggestState) bool {
	return a.visible == b.visible &&
		a.x == b.x &&
		a.y == b.y &&
		a.maxW == b.maxW &&
		a.triggerStart == b.triggerStart &&
		a.notePrefix == b.notePrefix &&
		a.query == b.query &&
		a.selected == b.selected &&
		slices.Equal(a.items, b.items)
}

// detectWikiTrigger 扫描当前行光标前最多 256 字节，识别未闭合的 `[[...` 双链输入上下文。
func detectWikiTrigger(src string, caret int) (triggerStart int, rawQuery string, ok bool) {
	if caret < 2 || caret > len(src) {
		return 0, "", false
	}
	lineStart := caret
	limit := max(0, caret-wikiSuggestLookBk)
	for lineStart > limit && src[lineStart-1] != '\n' {
		lineStart--
	}
	before := src[lineStart:caret]
	idx := strings.LastIndex(before, "[[")
	if idx < 0 {
		return 0, "", false
	}
	absOpen := lineStart + idx
	// 排除反斜杠转义 \[[ 。
	slashes := 0
	for i := absOpen - 1; i >= 0 && src[i] == '\\'; i-- {
		slashes++
	}
	if slashes%2 == 1 {
		return 0, "", false
	}
	afterOpen := before[idx+2:]
	// 若已闭合 `]]` 或已进入别名 `|` 段，则不再弹出补全。
	if strings.Contains(afterOpen, "]]") || strings.ContainsRune(afterOpen, '|') {
		return 0, "", false
	}
	return absOpen + 2, afterOpen, true
}

// isInsideInlineCodeOnLine 判定当前行 pos 之前是否处于尚未闭合的行内反引号代码跨度内。
func isInsideInlineCodeOnLine(src string, pos int) bool {
	ls := pos
	for ls > 0 && src[ls-1] != '\n' {
		ls--
	}
	openTicks := 0
	for i := ls; i < pos; {
		if src[i] == '\\' && openTicks == 0 {
			i += 2
			continue
		}
		if src[i] != '`' {
			i++
			continue
		}
		j := i
		for j < pos && src[j] == '`' {
			j++
		}
		n := j - i
		if openTicks == 0 {
			openTicks = n
		} else if n == openTicks {
			openTicks = 0
		}
		i = j
	}
	return openTicks > 0
}

func (st *editorSession) inWikiSuggestForbiddenContext(src string, absOpen int) bool {
	if st.isParsePending() {
		return true
	}
	if st.doc != nil {
		if lf, ok := markdown.FindLeafAt(st.doc, &st.drift, st.buf, absOpen); ok {
			switch lf.Kind {
			case markdown.LeafCode, markdown.LeafMath, markdown.LeafFrontmatter, markdown.LeafHTML:
				return true
			}
		}
	}
	return isInsideInlineCodeOnLine(src, absOpen)
}

func (st *editorSession) liveDocHeadings() []ext.ExtractedHeading {
	if st.doc == nil || st.isParsePending() {
		return nil
	}
	var out []ext.ExtractedHeading
	for _, blk := range st.doc.Blocks {
		if blk.Kind != markdown.BlockHeading {
			continue
		}
		txt := strings.TrimSpace(blk.Inline.Text)
		if txt == "" {
			continue
		}
		out = append(out, ext.ExtractedHeading{
			Level:      blk.Level,
			Text:       txt,
			ByteOffset: blk.Start,
		})
	}
	return out
}

func (b *editorBinding) syncWikiSuggest() {
	if b.wikiSuggestSig == nil {
		return
	}
	st := b.st
	if st.composing {
		// IME 组字期间仅让位隐藏，保留 wikiDismissedAt，避免 Esc 关闭后再组字又立即复弹。
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}
	if !st.focused || !st.active || st.locked || !st.sel.Empty() || st.buf == nil || st.ctrl == nil || st.ctrl.Index() == nil {
		st.wikiDismissedAt = -1
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}
	src := st.snapText()
	triggerStart, rawQuery, ok := detectWikiTrigger(src, st.sel.Head)
	if !ok || st.inWikiSuggestForbiddenContext(src, triggerStart-2) {
		st.wikiDismissedAt = -1
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}
	if st.wikiDismissedAt == triggerStart {
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}

	idx := st.ctrl.Index()
	var (
		items      []wikiSuggestItem
		notePrefix string
	)
	if beforeHash, headingQ, hasHash := strings.Cut(rawQuery, "#"); hasHash {
		notePrefix = beforeHash
		targetDoc := st.docPath
		if trimmed := strings.TrimSpace(beforeHash); trimmed != "" {
			if resolved, found := idx.ResolveWikiTarget(st.docPath, trimmed); found {
				targetDoc = resolved
			} else {
				targetDoc = ""
			}
		}
		if targetDoc != "" {
			var headings []ext.ExtractedHeading
			if targetDoc == st.docPath {
				headings = st.liveDocHeadings()
			}
			if len(headings) == 0 {
				headings = idx.Headings(targetDoc)
			}
			hq := strings.TrimSpace(headingQ)
			type scoredH struct {
				item  wikiSuggestItem
				score int
			}
			var matched []scoredH
			for i, h := range headings {
				sc := 0
				if hq != "" {
					sVal, _, okMatch := index.FuzzyMatch(h.Text, hq)
					if !okMatch {
						continue
					}
					sc = sVal
				}
				matched = append(matched, scoredH{
					item: wikiSuggestItem{
						ID:          fmt.Sprintf("h:%d:%s", i, h.Text),
						Title:       h.Text,
						Subtitle:    fmt.Sprintf("H%d", h.Level),
						DocPath:     targetDoc,
						HeadingText: h.Text,
						HeadingLvl:  h.Level,
						IsHeading:   true,
					},
					score: sc,
				})
			}
			if hq != "" {
				slices.SortStableFunc(matched, func(a, b scoredH) int { return cmp.Compare(b.score, a.score) })
			}
			for _, m := range matched {
				if len(items) >= wikiSuggestMaxRows {
					break
				}
				items = append(items, m.item)
			}
		}
	} else {
		hits := idx.SuggestWikiTargets(st.docPath, rawQuery, wikiSuggestMaxRows)
		for _, h := range hits {
			dir := path.Dir(h.Path)
			if dir == "." {
				dir = ""
			}
			base := strings.TrimSuffix(path.Base(h.Path), path.Ext(h.Path))
			title := cmp.Or(h.Title, base)
			sub := dir
			if h.MatchedAlias != "" {
				if sub != "" {
					sub = h.MatchedAlias + " · " + sub
				} else {
					sub = h.MatchedAlias
				}
			}
			items = append(items, wikiSuggestItem{
				ID:       "n:" + h.Path,
				Title:    title,
				Subtitle: sub,
				DocPath:  h.Path,
			})
		}
	}

	if len(items) == 0 {
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}

	caretRect, okRect := st.caretDocRect()
	if !okRect || st.viewportW <= 0 || st.viewportH <= 0 {
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}
	cy := caretRect.Y - st.scrollY
	// 光标已滚出可见视口时收起浮层，避免浮层脱离光标悬停在窗口边缘。
	if cy+caretRect.H < 0 || cy > st.viewportH {
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}
	cardH := float32(len(items))*wikiSuggestRowH + 10
	maxW := min(wikiSuggestW, max(float32(200), st.viewportW-16))
	x := clampF32(caretRect.X-8, 8, max(8, st.viewportW-maxW-8))
	belowY := cy + caretRect.H + 4
	aboveY := cy - cardH - 4
	y := belowY
	if belowY+cardH > st.viewportH-8 && aboveY >= 8 {
		y = aboveY
	} else {
		y = clampF32(belowY, 8, max(8, st.viewportH-cardH-8))
	}

	prev := b.wikiSuggestSig.Peek()
	sel := 0
	if prev.visible && prev.triggerStart == triggerStart && prev.query == rawQuery {
		sel = min(max(prev.selected, 0), len(items)-1)
	}

	b.wikiSuggestSig.Set(wikiSuggestState{
		visible:      true,
		x:            x,
		y:            y,
		maxW:         maxW,
		triggerStart: triggerStart,
		notePrefix:   notePrefix,
		query:        rawQuery,
		items:        items,
		selected:     sel,
	})
}

func (b *editorBinding) handleWikiSuggestKey(ev ui.KeyEvent) bool {
	if b.wikiSuggestSig == nil || b.st.composing {
		return false
	}
	ws := b.wikiSuggestSig.Peek()
	if !ws.visible || len(ws.items) == 0 || ev.Mods != 0 {
		return false
	}
	switch ev.Key {
	case ui.KeyDown:
		ws.selected = (ws.selected + 1) % len(ws.items)
		b.wikiSuggestSig.Set(ws)
		return true
	case ui.KeyUp:
		ws.selected = (ws.selected - 1 + len(ws.items)) % len(ws.items)
		b.wikiSuggestSig.Set(ws)
		return true
	case ui.KeyEnter, ui.KeyTab:
		b.acceptWikiSuggest(ws.selected)
		return true
	case ui.KeyEscape:
		b.st.wikiDismissedAt = ws.triggerStart
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return true
	}
	return false
}

func (b *editorBinding) acceptWikiSuggest(itemIdx int) {
	if b.wikiSuggestSig == nil || b.st.buf == nil || b.st.ctrl == nil || b.st.ctrl.Index() == nil {
		return
	}
	ws := b.wikiSuggestSig.Peek()
	if !ws.visible || itemIdx < 0 || itemIdx >= len(ws.items) {
		return
	}
	item := ws.items[itemIdx]
	st := b.st
	src := st.snapText()
	caret := min(max(st.sel.Head, 0), len(src))
	if ws.triggerStart < 0 || ws.triggerStart > caret {
		b.wikiSuggestSig.Set(wikiSuggestState{})
		return
	}

	var dest string
	if item.IsHeading {
		dest = ws.notePrefix + "#" + item.HeadingText
	} else {
		dest = st.ctrl.Index().ShortestWikiTarget(st.docPath, item.DocPath)
	}

	// 向后扫描当前行直至换行或下一处 `[[`，识别已存在的 `|alias]]` 或 `]]`，
	// 仅替换目标片段且不产生重复 `]]`。
	lineEnd := len(src)
	if nl := strings.IndexByte(src[caret:], '\n'); nl >= 0 {
		lineEnd = caret + nl
	}
	tail := src[caret:lineEnd]
	if nextOpen := strings.Index(tail, "[["); nextOpen >= 0 {
		tail = tail[:nextOpen]
	}
	closeIdx := strings.Index(tail, "]]")
	pipeIdx := -1
	if closeIdx >= 0 {
		pipeIdx = strings.IndexByte(tail[:closeIdx], '|')
	}

	replaceEnd := caret
	insertText := dest
	afterOffset := ws.triggerStart + len(dest)
	switch {
	case pipeIdx >= 0:
		// 处于 `[[target|alias]]` 的目标段内：仅替换至 `|` 前，保留别名与闭合 `]]`。
		replaceEnd = caret + pipeIdx
	case closeIdx >= 0:
		// 处于已闭合 `[[target]]` 内：替换至 `]]` 前，光标落于 `]]` 之后。
		replaceEnd = caret + closeIdx
		afterOffset = ws.triggerStart + len(dest) + 2
	default:
		insertText = dest + "]]"
		afterOffset = ws.triggerStart + len(insertText)
	}

	st.wikiDismissedAt = -1
	b.wikiSuggestSig.Set(wikiSuggestState{})

	if replaceEnd <= len(src) && src[ws.triggerStart:replaceEnd] == insertText {
		st.sel = text.Caret(afterOffset)
		b.repaint()
		return
	}

	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes: []text.Change{{
			Start:  ws.triggerStart,
			End:    replaceEnd,
			Insert: insertText,
		}},
		BeforeSel: st.sel,
		AfterSel:  text.Caret(afterOffset),
		Merge:     text.MergeNone,
	})
}

// renderWikiSuggest 在编辑器画布旁挂载跟随光标的 [[ 双链模糊补全浮层（不抢占编辑器焦点）。
func renderWikiSuggest(c *ui.Context, binding *editorBinding, sig *ui.Signal[wikiSuggestState]) {
	ui.Show(func() bool { return sig.Get().visible }, func() {
		ui.Column().
			KeepFocus().
			Role(ui.RoleListBox).
			Label("双链补全建议").
			Style(
				s.Position(s.Absolute),
				s.ZIndex(12),
				s.Padding(5, 4),
				s.Gap(1),
				s.Radius(theme.RadiusPopup),
				s.Dynamic(func() s.Attr {
					ws := sig.Get()
					p := theme.Of(c.Theme())
					return s.Of(
						s.Left(ws.x),
						s.Top(ws.y),
						s.Width(ws.maxW),
						s.Background(p.Popup),
						s.BorderWidth(1),
						s.BorderColor(p.PopupBorder),
						s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: p.Shadow}),
					)
				}),
			).
			Children(func() {
				itemsMemo := ui.NewMemoFunc(func() []wikiSuggestItem {
					return sig.Get().items
				}, slices.Equal)
				ui.For(itemsMemo, func(it wikiSuggestItem) string { return it.ID }, func(it wikiSuggestItem) {
					ui.Row().
						KeepFocus().
						Role(ui.RoleOption).
						Label(it.Title).
						OnClick(func() {
							cur := sig.Peek()
							if idx := slices.IndexFunc(cur.items, func(x wikiSuggestItem) bool { return x.ID == it.ID }); idx >= 0 {
								binding.acceptWikiSuggest(idx)
							}
						}).
						Style(
							s.Width(s.Fill),
							s.Height(wikiSuggestRowH),
							s.Padding(0, 8),
							s.Gap(6),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
							s.Dynamic(func() s.Attr {
								ws := sig.Get()
								p := theme.Of(c.Theme())
								if ws.selected >= 0 && ws.selected < len(ws.items) && ws.items[ws.selected].ID == it.ID {
									return s.Of(s.Background(p.Selected), s.Hover(s.Background(p.Selected)))
								}
								return s.Attr{}
							}),
						).
						Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
								if it.IsHeading {
									ui.Icon(theme.IconMarkdown.StaticSVG()).Style(
										s.Width(12),
										s.Height(12),
										s.NoShrink(true),
										s.TextColor(s.Palette.TextMuted),
									)
								} else {
									ui.Icon(theme.IconFileText.StaticSVG()).Style(
										s.Width(12),
										s.Height(12),
										s.NoShrink(true),
										s.TextColor(s.Palette.Accent),
									)
								}
								ui.Text(it.Title).Style(
									s.FontSize(theme.FontUIRegular),
									s.TextColor(s.Palette.Text),
									s.SingleLine(true),
								)
							})
							if it.Subtitle != "" {
								ui.Text(it.Subtitle).Style(
									s.FontSize(11),
									s.TextColor(s.Palette.TextMuted),
									s.SingleLine(true),
									s.NoShrink(true),
								)
							}
						})
				})
			})
	})
}
