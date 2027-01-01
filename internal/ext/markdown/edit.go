package markdown

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"cella/internal/core/text"
)

const listLookback = 200

// ListMarker 描述一行开头的列表记号（`-`/`*`/`+` 或 `1.`/`1)`、其后空白及可选任务框）。
type ListMarker struct {
	Bullet  string
	Gap     string
	Task    bool
	Checked bool
	TaskLen int // 4 表示 `[ ] `，3 表示行尾裸 `[ ]`
}

// Ordered 报告是否为有序列表记号。
func (m *ListMarker) Ordered() bool {
	return m != nil && len(m.Bullet) > 1
}

// Number 返回有序列表项的序号。
func (m *ListMarker) Number() (uint64, bool) {
	if !m.Ordered() {
		return 0, false
	}
	n, err := strconv.ParseUint(m.Bullet[:len(m.Bullet)-1], 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// Next 返回下一项的延续记号：符号不变、序号递增、任务框重置为未勾选 `[ ] `。
func (m *ListMarker) Next() string {
	bullet := m.Bullet
	if n, ok := m.Number(); ok {
		delim := m.Bullet[len(m.Bullet)-1:]
		bullet = strconv.FormatUint(n+1, 10) + delim
	}
	task := ""
	if m.Task {
		task = "[ ] "
	}
	return bullet + m.Gap + task
}

// SameKind 判断两个列表记号是否属于同一类列表（同为有序且分隔符相同，或同为无序且符号相同）。
func (m *ListMarker) SameKind(other *ListMarker) bool {
	if m == nil || other == nil {
		return false
	}
	return m.Ordered() == other.Ordered() && m.Bullet[len(m.Bullet)-1] == other.Bullet[len(other.Bullet)-1]
}

// Width 返回列表记号（含空白与任务框）的视觉对齐宽度，供 ⇧Enter 续行缩进对齐。
func (m *ListMarker) Width() int {
	w := len(m.Bullet) + len(m.Gap)
	if m.Task {
		w += 4
	}
	return w
}

// LinePrefix 保存一行开头的引用层、缩进、列表记号与剩余内容（对齐 Winc enter.rs::Prefix）。
type LinePrefix struct {
	Quote      string
	QuoteDepth int
	Indent     string
	Marker     *ListMarker
	Rest       string
}

// ContentOffset 返回单行内正文内容的起始字节偏移（任务项在任务框之后，普通列表项在记号后第 1 个空白之后）。
func (p LinePrefix) ContentOffset() int {
	if p.Marker == nil {
		return len(p.Quote)
	}
	if p.Marker.Task {
		return len(p.Quote) + len(p.Indent) + len(p.Marker.Bullet) + len(p.Marker.Gap) + p.Marker.TaskLen
	}
	// 第 1 个空白归属列表记号，其余连续空白保留为段落内容，以便在空项后继续敲空格时光标可见前进。
	return len(p.Quote) + len(p.Indent) + len(p.Marker.Bullet) + 1
}

// TaskOffset 返回任务框 `[` 相对行首的字节偏移；非任务项返回 -1。
func (p LinePrefix) TaskOffset() int {
	if p.Marker == nil || !p.Marker.Task {
		return -1
	}
	return len(p.Quote) + len(p.Indent) + len(p.Marker.Bullet) + len(p.Marker.Gap)
}

// ParseLinePrefix 解析单行开头的块前缀（引用、缩进、列表记号、任务框与剩余文本）。
func ParseLinePrefix(line string) LinePrefix {
	at := 0
	qDepth := 0
	for {
		spaces := 0
		for at+spaces < len(line) && line[at+spaces] == ' ' {
			spaces++
		}
		if spaces > 3 || at+spaces >= len(line) || line[at+spaces] != '>' {
			break
		}
		at += spaces + 1
		qDepth++
		if at < len(line) && (line[at] == ' ' || line[at] == '\t') {
			at++
		}
	}
	quote := line[:at]
	indentLen := 0
	for at+indentLen < len(line) && (line[at+indentLen] == ' ' || line[at+indentLen] == '\t') {
		indentLen++
	}
	indent := line[at : at+indentLen]
	body := line[at+indentLen:]

	digits := 0
	for digits < len(body) && body[digits] >= '0' && body[digits] <= '9' {
		digits++
	}
	bulletLen := 0
	if len(body) > 0 {
		switch {
		case body[0] == '-' || body[0] == '*' || body[0] == '+':
			bulletLen = 1
		case digits > 0 && digits <= 9 && digits < len(body) && (body[digits] == '.' || body[digits] == ')'):
			bulletLen = digits + 1
		}
	}
	gapLen := 0
	if bulletLen > 0 {
		for bulletLen+gapLen < len(body) && (body[bulletLen+gapLen] == ' ' || body[bulletLen+gapLen] == '\t') {
			gapLen++
		}
	}
	if bulletLen == 0 || gapLen == 0 {
		return LinePrefix{
			Quote:      quote,
			QuoteDepth: qDepth,
			Rest:       line[at:],
		}
	}

	after := body[bulletLen+gapLen:]
	task := false
	checked := false
	taskLen := 0
	switch {
	case strings.HasPrefix(after, "[ ] "):
		task, taskLen = true, 4
	case strings.HasPrefix(after, "[x] "), strings.HasPrefix(after, "[X] "):
		task, checked, taskLen = true, true, 4
	case after == "[ ]":
		task, taskLen = true, 3
	case after == "[x]", after == "[X]":
		task, checked, taskLen = true, true, 3
	}
	rest := after
	if task {
		rest = after[taskLen:]
	}
	return LinePrefix{
		Quote:      quote,
		QuoteDepth: qDepth,
		Indent:     indent,
		Marker: &ListMarker{
			Bullet:  body[:bulletLen],
			Gap:     body[bulletLen : bulletLen+gapLen],
			Task:    task,
			Checked: checked,
			TaskLen: taskLen,
		},
		Rest: rest,
	}
}

func quoteOuter(quote string) string {
	idx := strings.LastIndexByte(quote, '>')
	if idx < 0 {
		return ""
	}
	return strings.TrimRight(quote[:idx], " \t")
}

// TopLevelListMarker 判断 line 是否以缩进 <= 3 空格的顶层列表记号开头（含裸 `-` / `1.`）。
func TopLevelListMarker(line string, ordered bool) (int, bool) {
	p := ParseLinePrefix(line)
	if p.Marker != nil {
		if p.Quote == "" && len(p.Indent) <= 3 && p.Marker.Ordered() == ordered {
			return len(p.Indent), true
		}
		return 0, false
	}
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	if indent > 3 {
		return 0, false
	}
	if ordered {
		digits := 0
		for digits < len(trimmed) && trimmed[digits] >= '0' && trimmed[digits] <= '9' {
			digits++
		}
		if digits >= 1 && digits <= 9 && len(trimmed) == digits+1 && (trimmed[digits] == '.' || trimmed[digits] == ')') {
			return indent, true
		}
		return 0, false
	}
	if trimmed == "-" || trimmed == "*" || trimmed == "+" {
		return indent, true
	}
	return 0, false
}

func isHeadingMarker(s string) bool {
	body := strings.TrimLeft(s, " ")
	if len(s)-len(body) > 3 {
		return false
	}
	level := 0
	for level < len(body) && body[level] == '#' {
		level++
	}
	if level < 1 || level > 6 || len(body) <= level {
		return false
	}
	for i := level; i < len(body); i++ {
		if body[i] != ' ' && body[i] != '\t' {
			return false
		}
	}
	return true
}

func enterLineBreak(before string, hard bool) string {
	p := ParseLinePrefix(before)
	indent := ""
	if p.Marker != nil {
		indent = p.Indent + strings.Repeat(" ", p.Marker.Width())
	}
	trailing := len(before) - len(strings.TrimRight(before, "\\"))
	broken := strings.HasSuffix(before, "  ") || trailing%2 == 1
	mark := ""
	if hard && !broken {
		mark = "\\"
	}
	return mark + "\n" + p.Quote + indent
}

// ---- 行索引辅助（供编辑规则读取当前行及上下行，不依赖异步解析延迟）----

type docLines struct {
	src    string
	starts []int
}

func indexDocLines(src string) docLines {
	return docLines{src: src, starts: computeLineStarts(src)}
}

func (dl docLines) count() int { return len(dl.starts) }

func (dl docLines) lineOf(byteOff int) int {
	return lineOfOffset(dl.starts, clampInt(byteOff, 0, len(dl.src)))
}

func (dl docLines) start(line int) int {
	if line <= 0 {
		return 0
	}
	if line >= len(dl.starts) {
		return len(dl.src)
	}
	return dl.starts[line]
}

// end 返回第 line 行的行尾字节偏移（不含 `\n`）。
func (dl docLines) end(line int) int {
	if line < 0 {
		return 0
	}
	if line+1 < len(dl.starts) {
		return dl.starts[line+1] - 1
	}
	return len(dl.src)
}

func (dl docLines) text(line int) string {
	if line < 0 || line >= len(dl.starts) {
		return ""
	}
	return dl.src[dl.start(line):dl.end(line)]
}

func (dl docLines) isBlank(line int) bool {
	return strings.TrimSpace(dl.text(line)) == ""
}

// ---- 有序列表重排（对齐 Winc enter.rs::renumber / renumber_from）----

type lineEdit struct {
	line   int
	start  int // 相对行首
	end    int
	insert string
}

func computeRenumberBelow(dl docLines, fromLine int) []lineEdit {
	item := dl.text(fromLine)
	p := ParseLinePrefix(item)
	if p.Marker == nil {
		return nil
	}
	next, ok := p.Marker.Number()
	if !ok {
		return nil
	}
	delim := p.Marker.Bullet[len(p.Marker.Bullet)-1]

	var edits []lineEdit
	indentDelta := 0
	for l := fromLine + 1; l < dl.count(); l++ {
		line := dl.text(l)
		if strings.TrimSpace(line) == "" {
			continue
		}
		q := ParseLinePrefix(line)
		if q.QuoteDepth != p.QuoteDepth {
			break
		}
		indent := len(q.Indent)
		if q.Marker == nil {
			indent = len(q.Rest) - len(strings.TrimLeft(q.Rest, " \t"))
		}
		if indent > len(p.Indent) {
			if indentDelta > 0 {
				at := len(q.Quote)
				edits = append(edits, lineEdit{line: l, start: at, end: at, insert: strings.Repeat(" ", indentDelta)})
			} else if indentDelta < 0 {
				at := len(q.Quote)
				spaces := 0
				for at+spaces < len(line) && line[at+spaces] == ' ' {
					spaces++
				}
				drop := min(-indentDelta, max(0, spaces-len(p.Indent)))
				if drop > 0 {
					edits = append(edits, lineEdit{line: l, start: at, end: at + drop, insert: ""})
				}
			}
			continue
		}
		if q.Marker == nil || q.Marker.Bullet[len(q.Marker.Bullet)-1] != delim {
			break
		}
		num, ok := q.Marker.Number()
		if !ok {
			break
		}
		next++
		if indent < len(p.Indent) || num == next {
			break
		}
		start := len(q.Quote) + len(q.Indent)
		oldLen := len(q.Marker.Bullet) - 1
		repl := strconv.FormatUint(next, 10)
		indentDelta = len(repl) - oldLen
		edits = append(edits, lineEdit{line: l, start: start, end: start + oldLen, insert: repl})
	}
	return edits
}

func renumberStartLines(dl docLines, pivotLine int) []int {
	if pivotLine < 0 || pivotLine >= dl.count() {
		return nil
	}
	own := ParseLinePrefix(dl.text(pivotLine))
	limit := int(^uint(0) >> 1)
	if own.Marker != nil {
		limit = len(own.Indent) + 1
	}
	first := true
	var found []int
	for step := 1; step <= listLookback && pivotLine-step >= 0; step++ {
		l := pivotLine - step
		txt := dl.text(l)
		if strings.TrimSpace(txt) == "" {
			continue
		}
		p := ParseLinePrefix(txt)
		if p.QuoteDepth != own.QuoteDepth {
			break
		}
		if p.Marker != nil {
			if len(p.Indent) < limit {
				if first && own.Marker != nil && len(p.Indent) < len(own.Indent) {
					found = append(found, pivotLine)
				}
				first = false
				if p.Marker.Ordered() {
					found = append(found, l)
				}
				limit = len(p.Indent)
			}
		} else if len(p.Rest) > 0 && (p.Rest[0] == ' ' || p.Rest[0] == '\t') {
			// 续行，继续向上查找。
		} else {
			break
		}
		if limit == 0 {
			break
		}
	}
	if first && own.Marker != nil {
		found = append(found, pivotLine)
	}
	out := found[:0]
	for _, l := range found {
		if l != pivotLine || own.Marker.Ordered() {
			out = append(out, l)
		}
	}
	return out
}

// applyWithOrderedRenumber 在执行主编辑后检查是否影响了有序列表，若需要重排则在单次事务内一并产出。
func applyWithOrderedRenumber(src string, baseChanges []text.Change, afterSel text.Selection, pivotLine int) ([]text.Change, text.Selection) {
	if len(baseChanges) == 0 {
		return baseChanges, afterSel
	}
	postSrc := simulateChanges(src, baseChanges)
	postDL := indexDocLines(postSrc)
	pivot := min(pivotLine, max(0, postDL.count()-1))
	starts := make([]int, 0, 4)
	if p := ParseLinePrefix(postDL.text(pivot)); p.Marker != nil && p.Marker.Ordered() {
		starts = append(starts, pivot)
	}
	for _, sl := range renumberStartLines(postDL, pivot) {
		if !slices.Contains(starts, sl) {
			starts = append(starts, sl)
		}
	}
	if len(starts) == 0 {
		return baseChanges, afterSel
	}

	var extra []text.Change
	seenLine := make(map[int]bool)
	for _, sl := range starts {
		for _, ed := range computeRenumberBelow(postDL, sl) {
			if seenLine[ed.line] {
				continue
			}
			seenLine[ed.line] = true
			absS := postDL.start(ed.line) + ed.start
			absE := postDL.start(ed.line) + ed.end
			extra = append(extra, text.Change{Start: absS, End: absE, Insert: ed.insert})
		}
	}
	if len(extra) == 0 {
		return baseChanges, afterSel
	}
	slices.SortFunc(extra, func(a, b text.Change) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		return a.End - b.End
	})

	// 按新文档坐标平移 afterSel，并用最小差分合并为单一无重叠 text.Change 列表。
	finalSrc := simulateChanges(postSrc, extra)
	newA := mapPosAfterChanges(afterSel.Anchor, extra)
	newH := mapPosAfterChanges(afterSel.Head, extra)
	merged := minimalTextChanges(0, src, finalSrc)
	return merged, text.Selection{Anchor: newA, Head: newH}
}

func simulateChanges(src string, changes []text.Change) string {
	var b strings.Builder
	cur := 0
	for _, ch := range changes {
		s := clampInt(ch.Start, cur, len(src))
		e := clampInt(ch.End, s, len(src))
		b.WriteString(src[cur:s])
		b.WriteString(ch.Insert)
		cur = e
	}
	b.WriteString(src[cur:])
	return b.String()
}

func mapPosAfterChanges(pos int, changes []text.Change) int {
	delta := 0
	for _, ch := range changes {
		if pos >= ch.End {
			delta += len(ch.Insert) - (ch.End - ch.Start)
		} else if pos > ch.Start {
			pos = ch.Start + min(len(ch.Insert), pos-ch.Start)
			return pos + delta
		}
	}
	return max(0, pos+delta)
}

// ---- 围栏代码块 / 公式块上下文判定（对齐 Winc code.rs / live.rs）----

type fencedInfo struct {
	first   int // 开围栏行号
	last    int // 闭围栏行号（若未闭合则为块末行）
	closed  bool
	bare    bool // 开围栏不含语言信息
	empty   bool // 围栏间无非空内容
	isMath  bool
	blkEnd  int
	blkLine int
}

func findFencedAt(doc *Document, drift *Drift, buf *text.Buffer, dl docLines, caret int) (fencedInfo, bool) {
	if doc == nil || buf == nil {
		return fencedInfo{}, false
	}
	lf, ok := FindLeafAt(doc, drift, buf, caret)
	if !ok || (lf.Kind != LeafCode && lf.Kind != LeafMath) {
		return fencedInfo{}, false
	}
	if caret < lf.Start || caret > lf.End {
		return fencedInfo{}, false
	}
	firstLine := dl.lineOf(lf.Start)
	endProbe := lf.End
	if endProbe > lf.Start && endProbe <= len(dl.src) && dl.src[endProbe-1] == '\n' {
		endProbe--
	}
	lastLine := dl.lineOf(endProbe)
	openTxt := dl.text(firstLine)
	p := ParseLinePrefix(openTxt)
	body := strings.TrimLeft(p.Rest, " ")
	if len(p.Rest)-len(body) > 3 {
		return fencedInfo{}, false
	}
	bodyTrim := strings.TrimRight(body, " \t")

	var isMath, closed, bare bool
	if bodyTrim == "$$" {
		isMath = true
		bare = true
		if lastLine > firstLine {
			lastP := ParseLinePrefix(dl.text(lastLine))
			closed = strings.TrimSpace(lastP.Rest) == "$$"
		}
	} else {
		fc, fn, okFence := parseOpeningFenceLine(body)
		if !okFence {
			return fencedInfo{}, false
		}
		bare = strings.TrimSpace(body[fn:]) == ""
		if lastLine > firstLine {
			lastP := ParseLinePrefix(dl.text(lastLine))
			lastBody := strings.TrimLeft(lastP.Rest, " ")
			closed = len(lastP.Rest)-len(lastBody) <= 3 && isClosingFenceLine(lastBody, fc, fn)
		}
	}

	contentLast := lastLine
	if closed {
		contentLast = lastLine - 1
	}
	empty := true
	for l := firstLine + 1; l <= contentLast; l++ {
		if strings.TrimSpace(dl.text(l)) != "" {
			empty = false
			break
		}
	}
	return fencedInfo{
		first:  firstLine,
		last:   lastLine,
		closed: closed,
		bare:   bare,
		empty:  empty,
		isMath: isMath,
		blkEnd: lf.End,
	}, true
}

// fenceCompleteAtLine 判断光标是否位于未闭合开围栏行尾（```` ```lang| ````、`~~~|`、`$$|`），
// 若是则返回需要插在光标前后的 (head, tail) 文本（对齐 Winc enter.rs::fence）。
func fenceCompleteAtLine(before, after string, dl docLines, line int) (string, string, bool) {
	if strings.TrimSpace(after) != "" {
		return "", "", false
	}
	p := ParseLinePrefix(before)
	body := strings.TrimLeft(p.Rest, " ")
	if len(p.Rest)-len(body) > 3 {
		return "", "", false
	}
	bodyTrim := strings.TrimRight(body, " \t")
	var fenceMarker string

	if bodyTrim == "$$" {
		for l := line + 1; l < dl.count(); l++ {
			txt := dl.text(l)
			if strings.TrimSpace(txt) == "" {
				break
			}
			if strings.HasSuffix(strings.TrimRight(txt, " \t"), "$$") {
				return "", "", false
			}
		}
		fenceMarker = "$$"
	} else {
		fc, fn, ok := parseOpeningFenceLine(body)
		if !ok {
			return "", "", false
		}
		marker := body[:fn]
		for l := line + 1; l < dl.count(); l++ {
			txt := dl.text(l)
			at, found := StripQuotePrefix(txt, p.QuoteDepth)
			if found != p.QuoteDepth {
				break
			}
			rest := strings.TrimLeft(txt[at:], " \t")
			if strings.HasPrefix(rest, marker) {
				trimmed := strings.TrimRight(rest, " \t")
				allSame := true
				for i := 0; i < len(trimmed); i++ {
					if trimmed[i] != fc {
						allSame = false
						break
					}
				}
				if allSame {
					return "", "", false
				}
				break
			}
		}
		fenceMarker = marker
	}

	prefix := enterLineBreak(before, false)[1:] // 剥离首字节 `\n`
	return "\n" + prefix, "\n" + prefix + fenceMarker, true
}

// ---- Enter / Shift+Enter / Cmd+Enter / Alt+Enter（对齐 Winc enter.rs + live.rs + code.rs + rule.rs + table.rs）----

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

// ---- 第 3 个反引号 / 波浪号自动闭合围栏（对齐 Winc code.rs::live_fence(Some(c))）----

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
	// 遵循块间空行隔离：若前两字符在独立空行上已垫好空行，此行非空不再垫。
	_ = softBreak
	return []text.Change{{Start: caret, End: caret, Insert: ch + tail}}, text.Caret(caret + len(ch)), true
}

// ---- 空格触发块标记简写（对齐 Winc enter.rs::shorthand / task）----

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

// ---- Tab / Shift+Tab（表格导航 + 列表缩进/反缩进 + 代码缩进，对齐 Winc live.rs::shift_list）----

// TabChanges 处理 Tab（outdent=false）与 Shift+Tab（outdent=true）。
func TabChanges(doc *Document, drift *Drift, buf *text.Buffer, sel text.Selection, outdent bool) ([]text.Change, text.Selection, bool) {
	if buf == nil {
		return nil, sel, false
	}
	src := buf.String()
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	lf, hasLeaf := FindLeafAt(doc, drift, buf, sMin)

	// 1. 表格单元格导航（Tab 下一格，Shift+Tab 上一格）。
	if hasLeaf && lf.Kind == LeafTable && sMin >= lf.Start && sMax <= lf.End {
		step := TableStepNext
		if outdent {
			step = TableStepPrev
		}
		tblSrc := src[lf.Start:lf.End]
		if res, ok := TableStep(tblSrc, sMin-lf.Start, step); ok {
			var ch []text.Change
			if res.HasInsert {
				ch = []text.Change{{
					Start:  lf.Start + res.InsertAt,
					End:    lf.Start + res.InsertAt,
					Insert: res.Insert,
				}}
			}
			return ch, text.Selection{Anchor: lf.Start + res.SelStart, Head: lf.Start + res.SelEnd}, true
		}
	}

	dl := indexDocLines(src)
	firstLine := dl.lineOf(sMin)
	lastLine := dl.lineOf(sMax)

	// 2. 列表项缩进/退层（连同所有嵌套子项与续行整体平移，并重排有序序号）。
	if firstLine == lastLine && (!hasLeaf || lf.Kind == LeafProse || lf.Kind == LeafBlankLine) {
		if ch, after, ok := shiftListItem(dl, src, firstLine, sel, outdent); ok {
			return ch, after, true
		}
	}

	// 3. 代码块或普通正文：Tab 插入 2 空格（或多行加缩进），Shift+Tab 去除最多 2 个前导空格。
	if !outdent {
		if firstLine == lastLine {
			return []text.Change{{Start: sMin, End: sMax, Insert: "  "}}, text.Caret(sMin + 2), true
		}
		changes := make([]text.Change, 0, lastLine-firstLine+1)
		for l := firstLine; l <= lastLine; l++ {
			st := dl.start(l)
			changes = append(changes, text.Change{Start: st, End: st, Insert: "  "})
		}
		return changes, text.Selection{
			Anchor: mapPosAfterChanges(sel.Anchor, changes),
			Head:   mapPosAfterChanges(sel.Head, changes),
		}, true
	}

	// Shift+Tab 反缩进
	var changes []text.Change
	for l := firstLine; l <= lastLine; l++ {
		ln := dl.text(l)
		drop := 0
		if len(ln) > 0 && ln[0] == '\t' {
			drop = 1
		} else {
			for drop < 2 && drop < len(ln) && ln[drop] == ' ' {
				drop++
			}
		}
		if drop > 0 {
			st := dl.start(l)
			changes = append(changes, text.Change{Start: st, End: st + drop, Insert: ""})
		}
	}
	if len(changes) == 0 {
		return nil, sel, true
	}
	return changes, text.Selection{
		Anchor: mapPosAfterChanges(sel.Anchor, changes),
		Head:   mapPosAfterChanges(sel.Head, changes),
	}, true
}

func shiftListItem(dl docLines, src string, line int, sel text.Selection, outdent bool) ([]text.Change, text.Selection, bool) {
	lineText := dl.text(line)
	p := ParseLinePrefix(lineText)
	if p.Marker == nil {
		return nil, sel, false
	}

	type descInfo struct {
		width int
		num   uint64
		hasN  bool
	}
	var descendants []descInfo
	newIndent := p.Indent
	if outdent {
		newIndent = ""
	}
	var (
		newNum    uint64
		hasNewNum bool
	)

	for step := 1; step <= listLookback && line-step >= 0; step++ {
		txt := dl.text(line - step)
		if strings.TrimSpace(txt) == "" {
			continue
		}
		q := ParseLinePrefix(txt)
		if q.QuoteDepth != p.QuoteDepth {
			break
		}
		if q.Marker == nil {
			// 非缩进的普通正文行（如段落、标题）打断列表，不再跨块误认上方旧列表为父项。
			restIndent := len(q.Rest) - len(strings.TrimLeft(q.Rest, " \t"))
			if restIndent <= len(p.Indent) {
				break
			}
			continue
		}
		if len(q.Indent) < len(p.Indent) {
			if outdent {
				newIndent = q.Indent
				if n, ok := q.Marker.Number(); ok {
					newNum, hasNewNum = n+1, true
				}
			}
			break
		}
		if outdent {
			continue
		}
		if len(q.Indent) == len(p.Indent) {
			newIndent = q.Indent + strings.Repeat(" ", len(q.Marker.Bullet)+len(q.Marker.Gap))
			// 接续该父项下已存在的同层子有序编号，否则从 1 开始。
			var sibNum uint64
			hasSib := false
			for _, d := range descendants {
				if d.width <= len(newIndent) {
					if d.width == len(newIndent) && d.hasN {
						sibNum, hasSib = d.num, true
					}
					break
				}
			}
			if hasSib {
				newNum = sibNum + 1
			} else {
				newNum = 1
			}
			hasNewNum = true
			break
		}
		if p.Marker.Ordered() {
			n, ok := q.Marker.Number()
			descendants = append(descendants, descInfo{width: len(q.Indent), num: n, hasN: ok})
		}
	}

	oldIndentLen := len(p.Indent)
	delta := len(newIndent) - oldIndentLen
	startRel := len(p.Quote)
	endRel := startRel + oldIndentLen
	repl := newIndent
	if p.Marker.Ordered() && hasNewNum {
		digits := len(p.Marker.Bullet) - 1
		endRel += digits
		repl = newIndent + strconv.FormatUint(newNum, 10)
	}
	if lineText[startRel:endRel] == repl {
		// 第一项无法再缩进或顶层项无法再退层：吞掉 Tab 防止插入杂散空格。
		return nil, sel, true
	}

	var changes []text.Change
	lineStart := dl.start(line)
	changes = append(changes, text.Change{
		Start:  lineStart + startRel,
		End:    lineStart + endRel,
		Insert: repl,
	})

	// 同步平移所有隶属本项的嵌套子项与续行。
	if delta != 0 {
		for l := line + 1; l < dl.count(); l++ {
			txt := dl.text(l)
			if strings.TrimSpace(txt) == "" {
				continue
			}
			q := ParseLinePrefix(txt)
			if q.QuoteDepth != p.QuoteDepth {
				break
			}
			childIndent := len(q.Indent)
			if q.Marker == nil {
				childIndent = len(q.Rest) - len(strings.TrimLeft(q.Rest, " \t"))
			}
			if childIndent <= oldIndentLen {
				break
			}
			at := dl.start(l) + len(q.Quote)
			if delta > 0 {
				changes = append(changes, text.Change{Start: at, End: at, Insert: strings.Repeat(" ", delta)})
			} else {
				drop := min(-delta, childIndent)
				changes = append(changes, text.Change{Start: at, End: at + drop, Insert: ""})
			}
		}
	}

	afterSel := text.Selection{
		Anchor: mapPosAfterChanges(sel.Anchor, changes),
		Head:   mapPosAfterChanges(sel.Head, changes),
	}
	// 顺手重排有序列表，保持编号连贯。
	finalChanges, finalSel := applyWithOrderedRenumber(src, changes, afterSel, line)
	return finalChanges, finalSel, true
}

// ---- 块间空行自动补齐输入（对齐 Winc live.rs::live_blank_gaps）----

// InsertTextChanges 生成普通字符输入或粘贴的原子变更（含块间空行自动补齐分隔换行）。
func InsertTextChanges(doc *Document, drift *Drift, buf *text.Buffer, sel text.Selection, insert string, softBreak bool) ([]text.Change, text.Selection) {
	if buf == nil {
		return nil, sel
	}
	src := buf.String()
	start := clampInt(sel.Min(), 0, len(src))
	end := clampInt(sel.Max(), start, len(src))
	normIns := text.NormalizeNewlines(insert)
	if start == end && len(normIns) == 0 {
		return nil, sel
	}

	// 块间空行或文末单换行上键入非空白文本（且非刚按 Shift+Enter 产生的软换行）：
	// 自动在前后补齐必要的分隔换行，防止新起段落意外黏连进上方或下方块。
	if start == end && !softBreak && strings.TrimSpace(normIns) != "" && !strings.ContainsRune(normIns, '\n') {
		dl := indexDocLines(src)
		line := dl.lineOf(start)
		inProseOrGap := true
		if lf, ok := FindLeafAt(doc, drift, buf, start); ok {
			if lf.Kind != LeafProse && lf.Kind != LeafBlankLine && lf.Kind != LeafLinkDef && start >= lf.Start && start <= lf.End {
				inProseOrGap = false
			}
		}
		if inProseOrGap && dl.isBlank(line) && start == dl.start(line) {
			needLead := line > 0 && !dl.isBlank(line-1)
			needTrail := line+1 < dl.count() && !dl.isBlank(line+1)
			if needLead || needTrail {
				var padded strings.Builder
				caretDelta := 0
				if needLead {
					padded.WriteByte('\n')
					caretDelta++
				}
				padded.WriteString(normIns)
				caretDelta += len(normIns)
				if needTrail {
					padded.WriteByte('\n')
				}
				return []text.Change{{Start: start, End: end, Insert: padded.String()}}, text.Caret(start + caretDelta)
			}
		}
	}

	return []text.Change{{Start: start, End: end, Insert: normIns}}, text.Caret(start + len(normIns))
}

// ---- 退格与前向删除（完整对齐 Winc live_backspace / live_delete / enter::backspace）----

// DeleteChanges 生成退格（forward=false）或前向删除（forward=true）的原子变更。
// 返回值 handled=true 且 len(changes)==0 表示仅移动光标或受保护拦截（如围栏保护）。
func DeleteChanges(doc *Document, drift *Drift, buf *text.Buffer, sel text.Selection, forward bool) ([]text.Change, text.Selection) {
	if buf == nil || buf.Len() == 0 {
		return nil, sel
	}
	src := buf.String()
	dl := indexDocLines(src)
	delStart := clampInt(sel.Min(), 0, len(src))
	delEnd := clampInt(sel.Max(), delStart, len(src))

	// A. 非空选区删除：自动扩展清除被删净可见文字的链接外壳，并回收被删空独立行后的多余空行。
	if delStart < delEnd {
		if doc != nil {
			if lf, ok := FindLeafAt(doc, drift, buf, delStart); ok && lf.Kind == LeafProse {
				delStart, delEnd = ExpandDeletedLinks(src, lf, delStart, delEnd, doc.LinkDefs)
			}
		}
		delStart, delEnd = collapseEmptiedGapRange(dl, src, delStart, delEnd)
		base := []text.Change{{Start: delStart, End: delEnd, Insert: ""}}
		return applyWithOrderedRenumber(src, base, text.Caret(delStart), dl.lineOf(delStart))
	}

	caret := delStart
	if !forward {
		return backspaceAtCaret(doc, drift, buf, dl, src, caret)
	}
	return forwardDeleteAtCaret(doc, drift, buf, dl, src, caret)
}

func backspaceAtCaret(doc *Document, drift *Drift, buf *text.Buffer, dl docLines, src string, caret int) ([]text.Change, text.Selection) {
	if caret == 0 {
		return nil, text.Caret(0)
	}
	line := dl.lineOf(caret)
	lineStart := dl.start(line)
	before := src[lineStart:caret]
	after := src[caret:dl.end(line)]

	// 1. 围栏代码块 / 公式块退格保护与拆壳（对齐 Winc live_fenced_backspace）。
	if fi, ok := findFencedAt(doc, drift, buf, dl, caret); ok {
		col := caret - lineStart
		if line == fi.first+1 && col == 0 {
			if fi.empty {
				return deleteEntireFenced(dl, fi)
			}
			return nil, text.Caret(caret)
		}
		if line == fi.first && col > 0 && fi.bare {
			if fi.empty {
				return deleteEntireFenced(dl, fi)
			}
			return unwrapFencedBlock(dl, fi)
		}
		if fi.closed && line == fi.last {
			if fi.empty {
				return deleteEntireFenced(dl, fi)
			}
			prevEnd := dl.end(fi.last - 1)
			return nil, text.Caret(prevEnd)
		}
		prev := prevRuneOffset(buf, caret)
		return []text.Change{{Start: prev, End: caret, Insert: ""}}, text.Caret(prev)
	}

	lf, hasLeaf := FindLeafAt(doc, drift, buf, caret)
	if hasLeaf && lf.Kind != LeafProse && lf.Kind != LeafBlankLine && lf.Kind != LeafLinkDef && caret >= lf.Start && caret <= lf.End {
		prev := prevRuneOffset(buf, caret)
		return []text.Change{{Start: prev, End: caret, Insert: ""}}, text.Caret(prev)
	}

	// 2. 空引用行紧随空引用分隔行（> a\n>\n> |）：直接复用退出引用并剥离冗余 `>`。
	if line > 0 && isQuoteGap(before, after, dl.text(line-1)) {
		res := EnterChanges(doc, drift, buf, text.Caret(caret), false, false, false)
		return res.Changes, res.AfterSel
	}

	// 3. 最外层空非任务列表项（`- |`、`1. |`）：移除记号停在行首空行（对齐 Winc live_exit_empty_list_item）。
	if isEmptyTopLevelListMarker(before, after) {
		prevText := line > 0 && !dl.isBlank(line-1)
		nextBlank := line+1 < dl.count() && dl.isBlank(line+1)
		end := caret + len(after)
		ins := ""
		if prevText {
			ins = "\n"
			if nextBlank {
				end = dl.start(line + 1)
			}
		} else if isolatedBeforeBlank(dl, line) {
			end = dl.start(line + 1)
		}
		base := []text.Change{{Start: lineStart, End: end, Insert: ins}}
		return applyWithOrderedRenumber(src, base, text.Caret(lineStart+len(ins)), line)
	}

	// 4. 光标紧跟块标记（`# |`、`- [ ] |`、`- |`、`> |`）：按层移除标记（对齐 Winc enter::backspace）。
	if ed, ok := computeMarkerBackspace(before); ok {
		s0 := caret - ed.before
		e0 := caret
		if ed.text == "" && strings.TrimSpace(src[lineStart:s0]+after) == "" && isolatedBeforeBlank(dl, line) {
			e0 = dl.start(line + 1)
		}
		base := []text.Change{{Start: s0, End: e0, Insert: ed.text}}
		return applyWithOrderedRenumber(src, base, text.Caret(s0+len(ed.text)), line)
	}

	// 5. 行首或光标前仅有空白：处理合并段落、跳过前块非正文边界、列表重连（对齐 Winc live.rs:680-769）。
	if strings.TrimSpace(before) == "" {
		if before != "" && isVisibleBlankLine(doc, dl, line) {
			prev := prevRuneOffset(buf, caret)
			return []text.Change{{Start: prev, End: caret, Insert: ""}}, text.Caret(prev)
		}
		if line == 0 {
			prev := prevRuneOffset(buf, caret)
			return []text.Change{{Start: prev, End: caret, Insert: ""}}, text.Caret(prev)
		}
		if before == "" && isVisibleBlankLine(doc, dl, line-1) {
			prev := prevRuneOffset(buf, caret)
			return []text.Change{{Start: prev, End: caret, Insert: ""}}, text.Caret(prev)
		}
		if !dl.isBlank(line - 1) {
			prevEnd := dl.end(line - 1)
			base := []text.Change{{Start: prevEnd, End: caret, Insert: ""}}
			return applyWithOrderedRenumber(src, base, text.Caret(prevEnd), line-1)
		}

		// 上一行是空行（如 `a\n\n|b`）：向上查找最近的非空行 above。
		above := line - 1
		for above > 0 && dl.isBlank(above) {
			above--
		}
		if dl.isBlank(above) {
			// 上方全是空行：删除紧邻的一个换行。
			prev := prevRuneOffset(buf, caret)
			return []text.Change{{Start: prev, End: caret, Insert: ""}}, text.Caret(prev)
		}
		from := dl.end(above)
		aboveLeaf, hasAbove := FindLeafAt(doc, drift, buf, from)
		aboveIsProse := !hasAbove || aboveLeaf.Kind == LeafProse || aboveLeaf.Kind == LeafBlankLine || aboveLeaf.Kind == LeafLinkDef

		if !aboveIsProse && strings.TrimSpace(after) != "" {
			// 上一块是代码/表格/分隔线且当前行有字：不破坏上一块，只把光标移到上一块内容末尾！
			target := nonProseEndCaret(dl, above, aboveLeaf)
			return nil, text.Caret(target)
		}
		if strings.TrimSpace(after) == "" {
			// 当前行是空行：若位于文末且仅隔单个分隔空行，一步删净回到上一块末尾；
			// 若夹在两个同类型列表之间则一次删掉两个空行使其重连，否则删掉一个空行。
			if line == above+2 && line+1 == dl.count() {
				base := []text.Change{{Start: from, End: caret, Insert: ""}}
				return applyWithOrderedRenumber(src, base, text.Caret(from), above)
			}
			rejoin := line == above+2 && line+1 < dl.count() && sameListWithAbove(dl.text(line+1), dl, above)
			breakEnd := dl.start(above + 1)
			if rejoin {
				breakEnd = dl.start(line)
			}
			base := []text.Change{{Start: from, End: breakEnd, Insert: ""}}
			return applyWithOrderedRenumber(src, base, text.Caret(from), above)
		}
		// 上一块是正文且当前行有字：一步删去中间分隔空行与隐藏缩进，合并为一段！
		base := []text.Change{{Start: from, End: caret, Insert: ""}}
		return applyWithOrderedRenumber(src, base, text.Caret(from), above)
	}

	// 6. 普通行内退格：删除前一个字符，删净链接外壳，删空孤立行时顺手回收尾随分隔空行。
	prev := prevRuneOffset(buf, caret)
	dS, dE := prev, caret
	if doc != nil && hasLeaf && lf.Kind == LeafProse {
		dS, dE = ExpandDeletedLinks(src, lf, dS, dE, doc.LinkDefs)
	}
	dS, dE = collapseEmptiedGapRange(dl, src, dS, dE)
	base := []text.Change{{Start: dS, End: dE, Insert: ""}}
	return applyWithOrderedRenumber(src, base, text.Caret(dS), dl.lineOf(dS))
}

func forwardDeleteAtCaret(doc *Document, drift *Drift, buf *text.Buffer, dl docLines, src string, caret int) ([]text.Change, text.Selection) {
	if caret >= len(src) {
		return nil, text.Caret(len(src))
	}
	line := dl.lineOf(caret)

	// 1. 围栏代码块 / 公式块前向删除保护（对齐 Winc live_fenced_delete）。
	if fi, ok := findFencedAt(doc, drift, buf, dl, caret); ok {
		if caret == dl.end(line) && (line == fi.first || (fi.closed && line+1 == fi.last)) {
			return nil, text.Caret(caret)
		}
		nxt := nextRuneOffset(buf, caret)
		return []text.Change{{Start: caret, End: nxt, Insert: ""}}, text.Caret(caret)
	}

	lf, hasLeaf := FindLeafAt(doc, drift, buf, caret)
	if hasLeaf && lf.Kind != LeafProse && lf.Kind != LeafBlankLine && lf.Kind != LeafLinkDef && caret >= lf.Start && caret <= lf.End {
		nxt := nextRuneOffset(buf, caret)
		return []text.Change{{Start: caret, End: nxt, Insert: ""}}, text.Caret(caret)
	}

	// 2. 非空正文行行尾紧跟单个分隔空行 + 下一非空行（`a|\n\nb`）：一步合并或跳入下一块。
	if caret == dl.end(line) && !dl.isBlank(line) && line+2 < dl.count() && dl.isBlank(line+1) && !dl.isBlank(line+2) {
		belowLine := line + 2
		belowStart := dl.start(belowLine)
		belowLeaf, hasBelow := FindLeafAt(doc, drift, buf, belowStart)
		belowIsProse := !hasBelow || belowLeaf.Kind == LeafProse || belowLeaf.Kind == LeafBlankLine || belowLeaf.Kind == LeafLinkDef
		to := belowStart
		if belowIsProse && hasBelow && belowLeaf.ContentStart > belowStart && belowLeaf.ContentStart <= dl.end(belowLine) {
			to = belowLeaf.ContentStart
		}
		if !belowIsProse {
			return nil, text.Caret(to)
		}
		base := []text.Change{{Start: caret, End: to, Insert: ""}}
		return applyWithOrderedRenumber(src, base, text.Caret(caret), line)
	}

	nxt := nextRuneOffset(buf, caret)
	dS, dE := caret, nxt
	if doc != nil && hasLeaf && lf.Kind == LeafProse {
		dS, dE = ExpandDeletedLinks(src, lf, dS, dE, doc.LinkDefs)
	}
	dS, dE = collapseEmptiedGapRange(dl, src, dS, dE)
	base := []text.Change{{Start: dS, End: dE, Insert: ""}}
	return applyWithOrderedRenumber(src, base, text.Caret(dS), line)
}

func deleteEntireFenced(dl docLines, fi fencedInfo) ([]text.Change, text.Selection) {
	start := dl.start(fi.first)
	end := dl.end(fi.last)
	if fi.last+1 < dl.count() {
		end = dl.start(fi.last + 1)
	} else if fi.first > 0 {
		start = dl.end(fi.first - 1)
	}
	return []text.Change{{Start: start, End: end, Insert: ""}}, text.Caret(start)
}

func unwrapFencedBlock(dl docLines, fi fencedInfo) ([]text.Change, text.Selection) {
	start := dl.start(fi.first)
	end := dl.end(fi.last)
	contentLast := fi.last
	if fi.closed {
		contentLast = fi.last - 1
	}
	var inner strings.Builder
	for l := fi.first + 1; l <= contentLast; l++ {
		if l > fi.first+1 {
			inner.WriteByte('\n')
		}
		inner.WriteString(dl.text(l))
	}
	return []text.Change{{Start: start, End: end, Insert: inner.String()}}, text.Caret(start)
}

func nonProseEndCaret(dl docLines, above int, lf LeafRange) int {
	txt := strings.TrimSpace(dl.text(above))
	if lf.Kind == LeafCode || lf.Kind == LeafMath {
		if above > 0 && (txt == "$$" || strings.HasPrefix(txt, "```") || strings.HasPrefix(txt, "~~~")) {
			return dl.end(above - 1)
		}
	}
	if lf.Kind == LeafTable {
		cells := SplitTableCells(dl.text(above))
		if len(cells) > 0 {
			return dl.start(above) + cells[len(cells)-1].ContentEnd
		}
	}
	return dl.end(above)
}

func isEmptyTopLevelListMarker(before, after string) bool {
	p := ParseLinePrefix(before)
	return p.Quote == "" && p.Indent == "" && p.Rest == "" && strings.TrimSpace(after) == "" &&
		p.Marker != nil && !p.Marker.Task && len(p.Marker.Gap) == 1
}

func computeMarkerBackspace(before string) (enterEdit, bool) {
	p := ParseLinePrefix(before)
	// 1. 标题前缀 `# `..`###### `（含嵌套在引用/列表中的标题）：一步移除全部 `#` 与空白。
	body := strings.TrimLeft(p.Rest, " ")
	level := 0
	for level < len(body) && body[level] == '#' {
		level++
	}
	if level >= 1 && level <= 6 && len(p.Rest)-len(body) <= 3 &&
		len(body) > level && body[level] == ' ' && strings.TrimSpace(body[level:]) == "" {
		return enterEdit{before: len(p.Rest), text: ""}, true
	}
	if p.Rest != "" {
		return enterEdit{}, false
	}
	// 2. 任务项：先剥离 `[ ] `，保留列表记号 `- `。
	if p.Marker != nil && p.Marker.Task {
		bulletEnd := len(p.Quote) + len(p.Indent) + len(p.Marker.Bullet) + len(p.Marker.Gap)
		return enterEdit{before: len(before) - bulletEnd, text: ""}, true
	}
	// 3. 普通列表项：若记号后超过 1 个空白，先按普通删除逐个去空白；恰为 1 个空白时换为等宽空格。
	if p.Marker != nil {
		if len(p.Marker.Gap) > 1 {
			return enterEdit{}, false
		}
		w := len(p.Marker.Bullet) + len(p.Marker.Gap)
		return enterEdit{before: w, text: strings.Repeat(" ", w)}, true
	}
	// 4. 引用：剥离最内层 `>`。
	if p.Quote != "" {
		out := quoteOuter(p.Quote)
		if out != "" {
			out += " "
		}
		return enterEdit{before: len(p.Quote), text: out}, true
	}
	return enterEdit{}, false
}

func isolatedBeforeBlank(dl docLines, line int) bool {
	return (line == 0 || dl.isBlank(line-1)) && line+1 < dl.count() && dl.isBlank(line+1)
}

func isVisibleBlankLine(doc *Document, dl docLines, line int) bool {
	if doc == nil || line < 0 || line >= dl.count() || !dl.isBlank(line) {
		return false
	}
	st := dl.start(line)
	for _, lf := range doc.Leaves {
		if lf.Kind == LeafBlankLine && lf.Start == st {
			return true
		}
	}
	return false
}

func sameListWithAbove(below string, dl docLines, fromLine int) bool {
	target := ParseLinePrefix(below)
	if target.Marker == nil {
		return false
	}
	blanks := 0
	for step := 0; step < listLookback && fromLine-step >= 0; step++ {
		txt := dl.text(fromLine - step)
		if strings.TrimSpace(txt) == "" {
			blanks++
			if blanks > 1 {
				return false
			}
			continue
		}
		blanks = 0
		p := ParseLinePrefix(txt)
		if p.QuoteDepth != target.QuoteDepth {
			return false
		}
		if p.Marker != nil {
			if len(p.Indent) == len(target.Indent) {
				return p.Marker.SameKind(target.Marker)
			}
			if len(p.Indent) < len(target.Indent) {
				return false
			}
			continue
		}
		restIndent := len(p.Rest) - len(strings.TrimLeft(p.Rest, " \t"))
		if restIndent <= len(target.Indent) {
			return false
		}
	}
	return false
}

func collapseEmptiedGapRange(dl docLines, src string, delStart, delEnd int) (int, int) {
	line := dl.lineOf(delStart)
	if line != dl.lineOf(delEnd) || !isolatedBeforeBlank(dl, line) {
		return delStart, delEnd
	}
	ls, le := dl.start(line), dl.end(line)
	remaining := src[ls:delStart] + src[delEnd:le]
	if strings.TrimSpace(remaining) == "" && strings.TrimSpace(src[ls:le]) != "" {
		// 原本孤立非空行被删空，且紧随一条分隔空行：一并回收尾随的 `\n`。
		return ls, dl.start(line + 1)
	}
	return delStart, delEnd
}

// ---- 行内格式化快捷键与选区配对包裹（对齐 Winc format.rs）----

// FormatToggleChanges 在单行选区上切换行内标记（`**`、`*`、“ ` “、`~~`），支持空选区跳出与成对删空。
func FormatToggleChanges(buf *text.Buffer, sel text.Selection, mark string) ([]text.Change, text.Selection, bool) {
	if buf == nil || mark == "" {
		return nil, sel, false
	}
	src := buf.String()
	dl := indexDocLines(src)
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	line := dl.lineOf(sMin)
	if line != dl.lineOf(sMax) {
		return nil, sel, false
	}
	ls := dl.start(line)
	lineText := dl.text(line)
	start := sMin - ls
	end := sMax - ls

	c := mark[0]
	n := len(mark)
	runCount := func(s string, back bool) int {
		cnt := 0
		if back {
			for i := len(s) - 1; i >= 0 && s[i] == c; i-- {
				cnt++
			}
		} else {
			for i := 0; i < len(s) && s[i] == c; i++ {
				cnt++
			}
		}
		return cnt
	}
	isMarked := func(cnt int) bool {
		if n == 1 {
			return cnt%2 == 1
		}
		return cnt >= n
	}

	before := isMarked(runCount(lineText[:start], true))
	after := isMarked(runCount(lineText[end:], false))

	if start == end {
		switch {
		case before && after:
			return []text.Change{{Start: ls + start - n, End: ls + end + n, Insert: ""}}, text.Caret(ls + start - n), true
		case after:
			return nil, text.Caret(ls + start + n), true
		default:
			return []text.Change{{Start: ls + start, End: ls + start, Insert: mark + mark}}, text.Caret(ls + start + n), true
		}
	}

	inner := lineText[start:end]
	if before && after {
		return []text.Change{{Start: ls + start - n, End: ls + end + n, Insert: inner}},
			text.Selection{Anchor: ls + start - n, Head: ls + end - n}, true
	}
	if len(inner) >= 2*n && isMarked(runCount(inner, false)) && isMarked(runCount(inner, true)) {
		unwrapped := inner[n : len(inner)-n]
		return []text.Change{{Start: ls + start, End: ls + end, Insert: unwrapped}},
			text.Selection{Anchor: ls + start, Head: ls + start + len(unwrapped)}, true
	}

	lead := len(inner) - len(strings.TrimLeft(inner, " \t"))
	core := strings.TrimSpace(inner)
	if core == "" {
		return []text.Change{{Start: ls + start, End: ls + end, Insert: mark + inner + mark}},
			text.Selection{Anchor: ls + start + n, Head: ls + end + n}, true
	}
	tail := inner[lead+len(core):]
	out := inner[:lead] + mark + core + mark + tail
	return []text.Change{{Start: ls + start, End: ls + end, Insert: out}},
		text.Selection{Anchor: ls + start + lead + n, Head: ls + start + lead + n + len(core)}, true
}

// InsertLinkChanges 响应 ⌘K 插入 Markdown 链接：已选 URL 自动填目标，已选文本自动作链接文字。
func InsertLinkChanges(buf *text.Buffer, sel text.Selection) ([]text.Change, text.Selection, bool) {
	if buf == nil {
		return nil, sel, false
	}
	src := buf.String()
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	selected := src[sMin:sMax]
	if strings.ContainsRune(selected, '\n') {
		return nil, sel, false
	}
	if selected == "" {
		return []text.Change{{Start: sMin, End: sMin, Insert: "[]()"}}, text.Caret(sMin + 1), true
	}
	if isLikelyURL(selected) {
		ins := "[](" + selected + ")"
		return []text.Change{{Start: sMin, End: sMax, Insert: ins}}, text.Caret(sMin + 1), true
	}
	ins := "[" + selected + "]()"
	caret := sMin + len(selected) + 3
	return []text.Change{{Start: sMin, End: sMax, Insert: ins}}, text.Caret(caret), true
}

func isLikelyURL(s string) bool {
	if strings.ContainsAny(s, " \t\n\r") {
		return false
	}
	for _, p := range []string{"https://", "http://", "mailto:"} {
		if len(s) > len(p) && strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// WrapSelectionChanges 当存在单行非空选区且键入成对标点（* / ~ / ` / [）时，将选区包裹并保持选中内部文字。
func WrapSelectionChanges(buf *text.Buffer, sel text.Selection, ch string) ([]text.Change, text.Selection, bool) {
	if buf == nil || sel.Empty() {
		return nil, sel, false
	}
	var closeCh string
	switch ch {
	case "*", "~", "`":
		closeCh = ch
	case "[":
		closeCh = "]"
	default:
		return nil, sel, false
	}
	src := buf.String()
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	inner := src[sMin:sMax]
	if strings.ContainsRune(inner, '\n') {
		return nil, sel, false
	}
	ins := ch + inner + closeCh
	return []text.Change{{Start: sMin, End: sMax, Insert: ins}},
		text.Selection{Anchor: sMin + len(ch), Head: sMin + len(ch) + len(inner)}, true
}
