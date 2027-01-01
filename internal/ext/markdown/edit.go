package markdown

import (
	"slices"
	"strconv"
	"strings"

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

// ---- 统一快照行索引（供解析器与结构化编辑共用，避免重复实现行号定位）----

type docLines struct {
	src    string
	starts []int
}

func indexDocLines(src string) docLines {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return docLines{src: src, starts: starts}
}

func (dl docLines) count() int { return len(dl.starts) }

func (dl docLines) lineOf(byteOff int) int {
	if len(dl.starts) == 0 {
		return 0
	}
	off := clampInt(byteOff, 0, len(dl.src))
	idx, ok := slices.BinarySearch(dl.starts, off)
	if ok {
		return idx
	}
	return max(0, idx-1)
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

func lineBoundsAt(src string, off int) (int, int) {
	off = clampInt(off, 0, len(src))
	start := off
	for start > 0 && src[start-1] != '\n' {
		start--
	}
	end := off
	for end < len(src) && src[end] != '\n' {
		end++
	}
	return start, end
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
