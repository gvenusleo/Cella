package markdown

import (
	"strings"
	"unicode/utf8"

	"cella/internal/core/text"
)

// EnterResult 描述回车按键的计算结果。
type EnterResult struct {
	Changes   []text.Change
	AfterSel  text.Selection
	Handled   bool
	SoftBreak bool // 是否为 Shift+Enter 产生的段内换行，供后续键入抑制块间空行补齐
}

// EnterChanges 处理回车及组合键（Enter / Shift+Enter / Cmd+Enter / Alt+Enter）。
func EnterChanges(doc *Document, drift *Drift, buf *text.Buffer, sel text.Selection, shift, cmd, alt bool) EnterResult {
	if buf == nil {
		return EnterResult{}
	}
	src := buf.String()
	dl := indexDocLines(src)
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	lf, hasLeaf := FindLeafAt(doc, drift, buf, sMin)
	inTable := hasLeaf && lf.Kind == LeafTable && sMin >= lf.Start && sMax <= lf.End
	isProse := !hasLeaf || lf.Kind == LeafProse || lf.Kind == LeafBlankLine || lf.Kind == LeafLinkDef

	// 1. Cmd+Enter（不含 Shift/Alt）：跳出闭合围栏代码块 / 表格插行 / 切换任务复选框。
	if cmd && !shift && !alt {
		if fi, ok := findFencedAt(doc, drift, buf, dl, sMin); ok && fi.closed {
			endPos := dl.end(fi.last)
			return EnterResult{
				Changes:  []text.Change{{Start: endPos, End: endPos, Insert: "\n\n"}},
				AfterSel: text.Caret(endPos + 2),
				Handled:  true,
			}
		}
		if inTable {
			tblSrc := src[lf.Start:lf.End]
			if updated, newCaret, ok := TableChange(tblSrc, sMin-lf.Start, TableRowBelow); ok {
				return EnterResult{
					Changes:  minimalTextChanges(lf.Start, tblSrc, updated),
					AfterSel: text.Caret(lf.Start + newCaret),
					Handled:  true,
				}
			}
		}
		if ch, ok := toggleTasksInSelection(dl, sMin, sMax); ok {
			return EnterResult{Changes: ch, AfterSel: sel, Handled: true}
		}
		return EnterResult{}
	}

	// 2. 表格内回车组合键：Shift+Enter 插入 `<br>`，Alt+Enter 离开表格另起一段，普通 Enter 跳下一行同列。
	if inTable {
		if shift && !cmd && !alt {
			line := dl.lineOf(sMin)
			tableStartLine := dl.lineOf(lf.Start)
			if line == tableStartLine+1 || IsTableRowBlank(dl.text(line)) {
				return EnterResult{Handled: true, AfterSel: sel}
			}
			rel := sMin - dl.start(line)
			for _, cell := range SplitTableCells(dl.text(line)) {
				if rel >= cell.SegStart && rel <= cell.SegEnd {
					return EnterResult{
						Changes:  []text.Change{{Start: sMin, End: sMax, Insert: "<br>"}},
						AfterSel: text.Caret(sMin + 4),
						Handled:  true,
					}
				}
			}
			return EnterResult{Handled: true, AfterSel: sel}
		}
		if alt && !cmd && !shift {
			trimmedEnd := lf.Start + len(strings.TrimRight(src[lf.Start:lf.End], " \t\n\r"))
			return EnterResult{
				Changes:  []text.Change{{Start: trimmedEnd, End: trimmedEnd, Insert: "\n\n"}},
				AfterSel: text.Caret(trimmedEnd + 2),
				Handled:  true,
			}
		}
		if !shift && !cmd && !alt {
			tblSrc := src[lf.Start:lf.End]
			if res, ok := TableStep(tblSrc, sMin-lf.Start, TableStepDown); ok {
				var ch []text.Change
				if res.HasInsert {
					ch = []text.Change{{
						Start:  lf.Start + res.InsertAt,
						End:    lf.Start + res.InsertAt,
						Insert: res.Insert,
					}}
				}
				return EnterResult{
					Changes:  ch,
					AfterSel: text.Selection{Anchor: lf.Start + res.SelStart, Head: lf.Start + res.SelEnd},
					Handled:  true,
				}
			}
		}
	}

	// 3. 分隔线（---）行尾按普通回车：在其下另起一段（对齐 Winc rule.rs）。
	if !shift && !cmd && !alt && sMin == sMax && hasLeaf && lf.Kind == LeafRule {
		line := dl.lineOf(sMin)
		if sMin == dl.end(line) {
			return EnterResult{
				Changes:  []text.Change{{Start: sMin, End: sMin, Insert: "\n\n"}},
				AfterSel: text.Caret(sMin + 2),
				Handled:  true,
			}
		}
	}

	// 4. 开围栏行尾按普通回车补全闭围栏（```` ```lang| ````、`~~~|`、`$$|`），允许落在首行。
	if !shift && !cmd && !alt && sMin == sMax {
		line := dl.lineOf(sMin)
		allowFence := isProse || (hasLeaf && (lf.Kind == LeafCode || lf.Kind == LeafMath) && dl.lineOf(lf.Start) == line)
		if allowFence {
			before := src[dl.start(line):sMin]
			after := src[sMin:dl.end(line)]
			if head, tail, ok := fenceCompleteAtLine(before, after, dl, line); ok {
				return EnterResult{
					Changes:  []text.Change{{Start: sMin, End: sMin, Insert: head + tail}},
					AfterSel: text.Caret(sMin + len(head)),
					Handled:  true,
				}
			}
		}
	}

	// 5. 非正文块（代码块内部、HTML 块、Frontmatter 等）：保留当前行缩进换行。
	if !isProse {
		line := dl.lineOf(sMin)
		lineText := src[dl.start(line):sMin]
		wsEnd := 0
		for wsEnd < len(lineText) && (lineText[wsEnd] == ' ' || lineText[wsEnd] == '\t') {
			wsEnd++
		}
		ins := "\n" + lineText[:wsEnd]
		return EnterResult{
			Changes:  []text.Change{{Start: sMin, End: sMax, Insert: ins}},
			AfterSel: text.Caret(sMin + len(ins)),
			Handled:  true,
		}
	}

	// 6. 正文（段落、标题、列表、引用、空行）回车与 Shift+Enter。
	firstLine := dl.lineOf(sMin)
	lastLine := dl.lineOf(sMax)
	before := src[dl.start(firstLine):sMin]
	after := src[sMax:dl.end(lastLine)]

	if shift && !cmd && !alt {
		ins := enterLineBreak(before, false)
		return EnterResult{
			Changes:   []text.Change{{Start: sMin, End: sMax, Insert: ins}},
			AfterSel:  text.Caret(sMin + len(ins)),
			Handled:   true,
			SoftBreak: true,
		}
	}

	var nextLine string
	hasNext := lastLine+1 < dl.count()
	if hasNext {
		nextLine = dl.text(lastLine + 1)
	}
	edit := computeProseEnter(before, after, nextLine, hasNext, dl, firstLine)

	replaceStart := sMin - edit.before
	if firstLine > 0 && isQuoteGap(before, after, dl.text(firstLine-1)) {
		replaceStart = dl.start(firstLine - 1)
	}
	replaceEnd := sMax + edit.after
	if edit.after == 1 && after == "" && lastLine+1 < dl.count() {
		replaceEnd = dl.start(lastLine + 1)
	}

	baseChanges := []text.Change{{Start: replaceStart, End: replaceEnd, Insert: edit.text}}
	afterSel := text.Caret(replaceStart + len(edit.text))

	// 有序列表项或影响列表行数时在单次事务中重排后续同层序号与子项缩进。
	finalChanges, finalSel := applyWithOrderedRenumber(src, baseChanges, afterSel, firstLine+strings.Count(edit.text, "\n"))
	return EnterResult{
		Changes:  finalChanges,
		AfterSel: finalSel,
		Handled:  true,
	}
}

type enterEdit struct {
	before int
	after  int
	text   string
}

func computeProseEnter(before, after, next string, hasNext bool, dl docLines, firstLine int) enterEdit {
	p := ParseLinePrefix(before)
	empty := strings.TrimSpace(p.Rest) == "" && strings.TrimSpace(after) == ""

	switch {
	// 空嵌套列表项：退回上一层列表并延续父层序号。
	case p.Marker != nil && empty && p.Indent != "":
		var parent string
		for step := 1; step <= listLookback && firstLine-step >= 0; step++ {
			q := ParseLinePrefix(dl.text(firstLine - step))
			if q.Marker != nil && q.QuoteDepth == p.QuoteDepth && len(q.Indent) < len(p.Indent) {
				parent = p.Quote + q.Indent + q.Marker.Next()
				break
			}
		}
		if parent == "" {
			parent = p.Quote + p.Marker.Next()
		}
		return enterEdit{before: len(before), after: len(after), text: parent}

	// 空顶层列表项：退出列表并另起一段。
	case p.Marker != nil && empty:
		return enterEdit{
			before: len(before),
			after:  len(after),
			text:   strings.TrimRight(p.Quote, " \t") + "\n" + p.Quote,
		}

	// 非空列表项：延续同层下一项（有序序号递增、任务重置为 [ ] ）。
	case p.Marker != nil:
		return enterEdit{text: "\n" + p.Quote + p.Indent + p.Marker.Next()}

	// 空引用行：退出一层引用。
	case p.Quote != "" && empty:
		out := quoteOuter(p.Quote)
		inner := ""
		if out != "" {
			inner = out + " "
		}
		return enterEdit{before: len(before), after: len(after), text: out + "\n" + inner}

	// 非空引用行：引用内另起一段（> a -> > a\n>\n> ）。
	case p.Quote != "":
		return enterEdit{text: "\n" + strings.TrimRight(p.Quote, " \t") + "\n" + p.Quote}

	// 空行上按回车：多插入一行空行。
	case empty:
		return enterEdit{text: "\n"}

	// 行首（|text）：上方插空行，将本行下移（段落续行开头时拆成两段）。
	case before == "":
		return enterEdit{text: "\n"}

	// 标题标记之后（# |Title 或 # |）：上方插空行，保留 `# ` 下移整行。
	case isHeadingMarker(before):
		return enterEdit{before: len(before), text: "\n" + before}

	// 普通段落与标题中间/末尾：另起新段 `\n\n`；若在行尾且下一行是空行或段内续行，替换掉紧随的单换行避免双空行。
	default:
		joined := 0
		if after == "" && hasNext && (strings.TrimSpace(next) == "" || lineContinuesParagraph(before, next)) {
			joined = 1
		}
		return enterEdit{after: joined, text: "\n\n"}
	}
}

func lineContinuesParagraph(line, next string) bool {
	if strings.HasPrefix(strings.TrimLeft(next, " \t"), "$$") {
		return false
	}
	combined := line + "\n" + next
	blk, ok := parseSingleLeafText(combined, "")
	return ok && blk.Kind == BlockParagraph && blk.Start < len(line)+1 && blk.End > len(line)+1
}

func isQuoteGap(before, after, prev string) bool {
	p := ParseLinePrefix(before)
	if p.Marker != nil || p.Quote == "" || strings.TrimSpace(p.Rest) != "" || strings.TrimSpace(after) != "" {
		return false
	}
	q := ParseLinePrefix(prev)
	return q.Marker == nil && strings.TrimSpace(q.Rest) == "" && q.QuoteDepth == p.QuoteDepth
}

func toggleTasksInSelection(dl docLines, sMin, sMax int) ([]text.Change, bool) {
	first := dl.lineOf(sMin)
	last := dl.lineOf(sMax)
	type box struct {
		pos     int
		checked bool
	}
	var boxes []box
	anyUnchecked := false
	for l := first; l <= last; l++ {
		p := ParseLinePrefix(dl.text(l))
		if p.Marker != nil && p.Marker.Task {
			off := dl.start(l) + p.TaskOffset()
			boxes = append(boxes, box{pos: off, checked: p.Marker.Checked})
			if !p.Marker.Checked {
				anyUnchecked = true
			}
		}
	}
	if len(boxes) == 0 {
		return nil, false
	}
	repl := "[ ]"
	if anyUnchecked {
		repl = "[x]"
	}
	changes := make([]text.Change, 0, len(boxes))
	for _, bx := range boxes {
		if bx.checked != anyUnchecked {
			changes = append(changes, text.Change{Start: bx.pos, End: bx.pos + 3, Insert: repl})
		}
	}
	return changes, len(changes) > 0
}

// AutoCloseFenceChanges 在行首恰好输入第 3 个 “ ` “ 或 `~` 时自动补全闭围栏并将光标留在开围栏末尾以输入语言名。
func AutoCloseFenceChanges(doc *Document, drift *Drift, buf *text.Buffer, sel text.Selection, ch string, softBreak bool) ([]text.Change, text.Selection, bool) {
	if buf == nil || !sel.Empty() || (ch != "`" && ch != "~") {
		return nil, sel, false
	}
	src := buf.String()
	caret := clampInt(sel.Head, 0, len(src))
	lf, hasLeaf := FindLeafAt(doc, drift, buf, caret)
	if hasLeaf && lf.Kind != LeafProse && lf.Kind != LeafBlankLine && lf.Kind != LeafLinkDef {
		return nil, sel, false
	}
	dl := indexDocLines(src)
	line := dl.lineOf(caret)
	before := src[dl.start(line):caret]
	after := src[caret:dl.end(line)]
	candidate := before + ch
	p := ParseLinePrefix(candidate)
	body := strings.TrimLeft(p.Rest, " ")
	if len(p.Rest)-len(body) > 3 {
		return nil, sel, false
	}
	// 仅在恰好构成 3 个连续围栏符时自动闭合（4 个及以上交由 Enter 补全）。
	if body != ch+ch+ch {
		return nil, sel, false
	}
	_, tail, ok := fenceCompleteAtLine(candidate, after, dl, line)
	if !ok {
		return nil, sel, false
	}
	_ = softBreak
	return []text.Change{{Start: caret, End: caret, Insert: ch + tail}}, text.Caret(caret + len(ch)), true
}

// SpaceShorthandChanges 在键入空格时把行首任务简写与中文全角记号转换为标准 Markdown 标记。
func SpaceShorthandChanges(doc *Document, drift *Drift, buf *text.Buffer, sel text.Selection) ([]text.Change, text.Selection, bool) {
	if buf == nil || !sel.Empty() {
		return nil, sel, false
	}
	src := buf.String()
	caret := clampInt(sel.Head, 0, len(src))
	if lf, ok := FindLeafAt(doc, drift, buf, caret); ok && lf.Kind != LeafProse && lf.Kind != LeafBlankLine && lf.Kind != LeafLinkDef {
		return nil, sel, false
	}
	dl := indexDocLines(src)
	line := dl.lineOf(caret)
	before := src[dl.start(line):caret]
	after := src[caret:dl.end(line)]

	ed, ok := computeSpaceShorthand(before, after)
	if !ok {
		return nil, sel, false
	}
	s0 := caret - ed.before
	e0 := caret + ed.after
	return []text.Change{{Start: s0, End: e0, Insert: ed.text}}, text.Caret(s0 + len(ed.text)), true
}

func computeSpaceShorthand(before, after string) (enterEdit, bool) {
	if ed, ok := computeTaskShorthand(before, after); ok {
		return ed, true
	}
	p := ParseLinePrefix(before)
	if p.Marker != nil {
		return enterEdit{}, false
	}
	body := strings.TrimLeft(p.Rest, " \t")
	if body == "" {
		return enterEdit{}, false
	}
	// 全角 `》` 转为引用 `>`。
	allAngles := true
	angleCount := 0
	for _, r := range body {
		if r != '》' {
			allAngles = false
			break
		}
		angleCount++
	}
	if allAngles && angleCount > 0 {
		return enterEdit{before: len(body), text: strings.Repeat(">", angleCount) + " "}, true
	}
	// 全角 `1。` / `1．` / `1）` 转为有序列表 `1. ` / `1) `。
	digits := 0
	for digits < len(body) && body[digits] >= '0' && body[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits > 9 {
		return enterEdit{}, false
	}
	var delim byte
	switch body[digits:] {
	case "。", "．":
		delim = '.'
	case "）":
		delim = ')'
	default:
		return enterEdit{}, false
	}
	return enterEdit{before: len(body), text: body[:digits] + string(delim) + " "}, true
}

func computeTaskShorthand(before, after string) (enterEdit, bool) {
	p := ParseLinePrefix(before)
	var (
		hasBullet bool
		bulletCh  byte
		gluedLen  int
		body      string
	)
	if p.Marker != nil {
		if p.Marker.Task {
			return enterEdit{}, false
		}
		body = p.Rest
	} else {
		body = strings.TrimLeft(p.Rest, " \t")
		if len(body) > 1 && (body[0] == '-' || body[0] == '*' || body[0] == '+') {
			hasBullet, bulletCh, gluedLen = true, body[0], 1
			body = body[1:]
		} else {
			hasBullet, bulletCh, gluedLen = true, '-', 0
		}
	}

	var closer rune
	var closerLen int
	if after != "" {
		r, sz := utf8.DecodeRuneInString(after)
		if r == ']' || r == '】' {
			closer, closerLen = r, sz
		}
	}
	var checked bool
	var closeConsume int
	switch body {
	case "[]", "[ ]", "【】", "【 】":
		checked = false
	case "[x]", "[X]":
		checked = true
	case "[", "【":
		if closer == 0 {
			return enterEdit{}, false
		}
		checked, closeConsume = false, closerLen
	case "[x", "[X":
		if closer == 0 {
			return enterEdit{}, false
		}
		checked, closeConsume = true, closerLen
	default:
		return enterEdit{}, false
	}

	restAfter := after[closeConsume:]
	if len(restAfter) > 0 && (restAfter[0] == '(' || restAfter[0] == '[' || restAfter[0] == ':') {
		return enterEdit{}, false
	}
	mark := "[ ] "
	if checked {
		mark = "[x] "
	}
	outText := mark
	if hasBullet {
		outText = string(bulletCh) + " " + mark
	}
	return enterEdit{
		before: len(body) + gluedLen,
		after:  closeConsume,
		text:   outText,
	}, true
}
