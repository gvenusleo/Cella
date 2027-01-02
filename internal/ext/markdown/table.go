package markdown

import (
	"strings"

	"cella/internal/core/text"
)

// TableCellSpan 记录 GFM 表格单行中某个单元格的分隔范围与去空白内容范围（相对该行起点）。
type TableCellSpan struct {
	SegStart     int
	SegEnd       int
	ContentStart int
	ContentEnd   int
}

// TableStepKind 区分表格内的键盘单元格导航方向（对齐 Winc cells.rs::Step）。
type TableStepKind uint8

const (
	TableStepNext TableStepKind = iota
	TableStepPrev
	TableStepDown
)

// TableStepResult 描述在表格内执行 Tab / Shift+Tab / Enter 后的可选插入变更与目标选区（相对表格原文起点）。
type TableStepResult struct {
	HasInsert bool
	InsertAt  int
	Insert    string
	SelStart  int
	SelEnd    int
}

// TableChangeKind 区分表格结构编辑与对齐命令（对齐 Winc cells.rs::Change）。
type TableChangeKind uint8

const (
	TableRowAbove TableChangeKind = iota
	TableRowBelow
	TableDeleteRow
	TableColLeft
	TableColRight
	TableDeleteCol
	TableAlignNone
	TableAlignLeft
	TableAlignCenter
	TableAlignRight
)

// TableCellMeta 描述光标当前所处的合法表格单元格上下文，供排版与悬浮工具栏使用。
type TableCellMeta struct {
	Row   int
	Col   int
	Cols  int
	Align Align
}

// StripQuotePrefix 剥离行首至多 limit 层引用前缀（`>` 及其前导至多 3 个空格、后随至多 1 个空格），
// 返回（跳过的字节数, 剥离的引用层数）。
func StripQuotePrefix(line string, limit int) (int, int) {
	i := 0
	depth := 0
	for depth < limit {
		spaces := 0
		for spaces < 3 && i+spaces < len(line) && line[i+spaces] == ' ' {
			spaces++
		}
		if i+spaces >= len(line) || line[i+spaces] != '>' {
			break
		}
		i += spaces + 1
		if i < len(line) && line[i] == ' ' {
			i++
		}
		depth++
	}
	return i, depth
}

func tableQuotePrefix(line string) int {
	n, _ := StripQuotePrefix(line, len(line)+1)
	return n
}

func tableRowPrefix(line string) string {
	qp := tableQuotePrefix(line)
	rest := strings.TrimLeft(line[qp:], " \t")
	return line[:len(line)-len(rest)]
}

// IsTableRowBlank 判断剥离行首引用前缀后该行是否为空白行。
func IsTableRowBlank(line string) bool {
	return strings.TrimSpace(line[tableQuotePrefix(line):]) == ""
}

// tableMathRanges 扫描单行内的 `$...$` 行内数学公式范围，避免其中的 `|` 误切分表格单元格。
func tableMathRanges(line string) [][2]int {
	var ranges [][2]int
	i := 0
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if line[i] == '`' {
			ticks := 0
			for i+ticks < len(line) && line[i+ticks] == '`' {
				ticks++
			}
			closeIdx := findMatchingBackticks(line, i+ticks, ticks)
			if closeIdx >= 0 {
				i = closeIdx + ticks
				continue
			}
			i += ticks
			continue
		}
		if line[i] != '$' {
			i++
			continue
		}
		// 仅识别单个未转义 `$` 开启、未以空白紧邻的行内公式（$$ 除外）。
		if i+1 < len(line) && line[i+1] == '$' {
			i += 2
			continue
		}
		if i+1 >= len(line) || line[i+1] == ' ' || line[i+1] == '\t' {
			i++
			continue
		}
		j := i + 1
		found := -1
		for j < len(line) {
			if line[j] == '\\' && j+1 < len(line) {
				j += 2
				continue
			}
			if line[j] == '$' && (j == i+1 || (line[j-1] != ' ' && line[j-1] != '\t')) {
				if j+1 >= len(line) || line[j+1] < '0' || line[j+1] > '9' {
					found = j
					break
				}
			}
			j++
		}
		if found > i+1 {
			ranges = append(ranges, [2]int{i, found + 1})
			i = found + 1
			continue
		}
		i++
	}
	return ranges
}

func findMatchingBackticks(s string, from, n int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		run := 0
		for i+run < len(s) && s[i+run] == '`' {
			run++
		}
		if run == n {
			return i
		}
		i += run
	}
	return -1
}

func splitTableSegments(line string, mathRanges [][2]int) [][2]int {
	prefix := tableQuotePrefix(line)
	lead := prefix + (len(line[prefix:]) - len(strings.TrimLeft(line[prefix:], " \t")))
	trail := len(strings.TrimRight(line, " \t\r"))

	piped := lead < len(line) && line[lead] == '|'
	segStart := lead
	if piped {
		segStart++
	}
	at := segStart
	escaped := false
	mathIdx := 0

	var segs [][2]int
	for at < len(line) {
		b := line[at]
		pos := at
		at++
		for mathIdx < len(mathRanges) && mathRanges[mathIdx][1] <= pos {
			mathIdx++
		}
		inMath := mathIdx < len(mathRanges) && pos >= mathRanges[mathIdx][0] && pos < mathRanges[mathIdx][1]
		if b == '|' && !escaped && !inMath {
			segs = append(segs, [2]int{segStart, pos})
			segStart = at
			piped = true
			escaped = false
			continue
		}
		escaped = b == '\\' && !escaped
	}
	if !piped || segStart != trail || segStart == lead+1 {
		end := max(segStart, trail)
		segs = append(segs, [2]int{segStart, end})
	}
	return segs
}

func cellsWithMath(line string, mathRanges [][2]int) []TableCellSpan {
	segs := splitTableSegments(line, mathRanges)
	out := make([]TableCellSpan, 0, len(segs))
	for _, seg := range segs {
		start, end := seg[0], seg[1]
		inner := line[start:end]
		trimmed := strings.TrimSpace(inner)
		var cStart, cEnd int
		if trimmed == "" {
			at := min(start+1, end)
			cStart, cEnd = at, at
		} else {
			left := len(inner) - len(strings.TrimLeft(inner, " \t"))
			right := len(strings.TrimRight(inner, " \t\r"))
			cStart = start + left
			cEnd = start + right
		}
		out = append(out, TableCellSpan{
			SegStart:     start,
			SegEnd:       end,
			ContentStart: cStart,
			ContentEnd:   cEnd,
		})
	}
	return out
}

// SplitTableCells 切分 GFM 表格单行为单元格区间列表（尊重 `\|` 与行内 `$...$`）。
func SplitTableCells(line string) []TableCellSpan {
	return cellsWithMath(line, tableMathRanges(line))
}

func rawTableColCount(line string) int {
	return len(splitTableSegments(line, nil))
}

// SplitTableCellsForCols 切分表头为 tableCols 列的表格行，公式跨列吞掉分隔符时回退原生 GFM 切分。
func SplitTableCellsForCols(line string, tableCols int) []TableCellSpan {
	masked := SplitTableCells(line)
	if len(masked) < tableCols && rawTableColCount(line) == tableCols {
		return cellsWithMath(line, nil)
	}
	return masked
}

// TableCellVisibleRange 对齐 Winc table.rs::cell_content：
// 返回单元格原文 segment（两条 `|` 之间）在活动光标 caret（相对 segment 起点）下的可见范围。
// 紧贴 `|` 的各 1 个空格作为隐藏边距不显示；光标落入首尾多余空格时扩展显示范围，
// 使在单元格开头、末尾或空单元格内继续键入空格时光标可见前进，而在单空格边距内移动时不跳动。
func TableCellVisibleRange(segment string, caret int) (start, end int, empty bool) {
	n := len(segment)
	if n == 0 {
		return 0, 0, true
	}
	lead := n - len(strings.TrimLeft(segment, " \t"))
	trail := len(strings.TrimRight(segment, " \t\r"))

	head := 0
	if segment[0] == ' ' {
		head = 1
	}
	tail := n
	if segment[n-1] == ' ' {
		tail = n - 1
	}
	if tail < head {
		tail = head
	}

	if trail <= lead {
		// 全空白单元格：默认停在首个边距空格之后形成空锚点；若继续键入多余空格且光标在其后则显式露出空白。
		anchor := min(head, n)
		at := clampInt(caret, anchor, max(anchor, tail))
		if at > anchor {
			return anchor, at, false
		}
		return anchor, anchor, true
	}

	at := clampInt(caret, head, tail)
	start = lead
	if at <= lead {
		start = head
	}
	end = max(trail, at)
	return start, end, false
}

// IsTableDelimiter 判断是否为表头分隔行（`|---|:--:|`）。
func IsTableDelimiter(line string) bool {
	segs := splitTableSegments(line, nil)
	if len(segs) == 0 {
		return false
	}
	for _, seg := range segs {
		t := strings.TrimSpace(line[seg[0]:seg[1]])
		t = strings.TrimPrefix(t, ":")
		t = strings.TrimSuffix(t, ":")
		if len(t) == 0 {
			return false
		}
		for i := 0; i < len(t); i++ {
			if t[i] != '-' {
				return false
			}
		}
	}
	return true
}

// TableStep 计算表格原文 tableSrc 中光标 caret（相对表格起点）按 step 移动的目标单元格与可选行补齐/新增。
func TableStep(tableSrc string, caret int, step TableStepKind) (TableStepResult, bool) {
	lines := strings.Split(tableSrc, "\n")
	if len(lines) < 2 || !IsTableDelimiter(lines[1]) {
		return TableStepResult{}, false
	}
	delimiter := lines[1]
	tableCols := rawTableColCount(delimiter)

	type rowInfo struct {
		offset int
		cells  []TableCellSpan
		line   string
	}
	var rows []rowInfo
	hereRow, hereCol := -1, -1
	start := 0
	for i, line := range lines {
		end := start + len(line)
		onLine := caret >= start && caret <= end
		if i == 1 {
			if onLine {
				return TableStepResult{}, false
			}
		} else if !IsTableRowBlank(line) {
			cells := SplitTableCellsForCols(line, tableCols)
			if len(cells) > 0 {
				if onLine {
					col := len(cells) - 1
					for ci, c := range cells {
						if caret-start <= c.SegEnd {
							col = ci
							break
						}
					}
					hereRow = len(rows)
					hereCol = col
				}
				rows = append(rows, rowInfo{offset: start, cells: cells, line: line})
			}
		}
		start = end + 1
	}
	if hereRow < 0 {
		return TableStepResult{}, false
	}

	atCell := func(r, c int) (int, int) {
		ri := rows[r]
		cell := ri.cells[min(c, len(ri.cells)-1)]
		return ri.offset + cell.ContentStart, ri.offset + cell.ContentEnd
	}
	padRow := func(ri rowInfo, cols, targetCol int) TableStepResult {
		missing := max(1, cols-len(ri.cells))
		lastEnd := tableQuotePrefix(ri.line)
		if len(ri.cells) > 0 {
			lastEnd = ri.cells[len(ri.cells)-1].SegEnd
		}
		hasPipe := lastEnd < len(ri.line) && ri.line[lastEnd] == '|'
		insertAt := ri.offset + lastEnd
		if hasPipe {
			insertAt++
		}
		var pad string
		lead := 2
		if hasPipe {
			pad = strings.Repeat("  |", missing)
			lead = 1
		} else {
			pad = "|" + strings.Repeat("  |", missing)
		}
		addedIdx := max(0, targetCol-len(ri.cells))
		cPos := insertAt + lead + 3*addedIdx
		return TableStepResult{
			HasInsert: true,
			InsertAt:  insertAt,
			Insert:    pad,
			SelStart:  cPos,
			SelEnd:    cPos,
		}
	}
	appendRow := func(ri rowInfo, cols, col int) TableStepResult {
		cols = max(1, max(cols, len(ri.cells)))
		quote := tableRowPrefix(delimiter)
		off, line := ri.offset, ri.line
		if off == 0 {
			off = len(line) + 1
			line = delimiter
		}
		end := off + len(strings.TrimRight(line, "\r"))
		rowStr := "\n" + quote + "|" + strings.Repeat("  |", cols)
		cPos := end + 3 + len(quote) + 3*min(col, cols-1)
		return TableStepResult{
			HasInsert: true,
			InsertAt:  end,
			Insert:    rowStr,
			SelStart:  cPos,
			SelEnd:    cPos,
		}
	}

	rowCols := len(rows[hereRow].cells)
	cols := tableCols
	if len(rows) > 0 {
		cols = max(cols, len(rows[0].cells))
	}
	hasNextRow := hereRow+1 < len(rows)

	switch step {
	case TableStepNext:
		if hereCol+1 < rowCols {
			s0, e0 := atCell(hereRow, hereCol+1)
			return TableStepResult{SelStart: s0, SelEnd: e0}, true
		}
		if hereCol+1 < cols {
			return padRow(rows[hereRow], cols, hereCol+1), true
		}
		if hasNextRow {
			s0, e0 := atCell(hereRow+1, 0)
			return TableStepResult{SelStart: s0, SelEnd: e0}, true
		}
		return appendRow(rows[hereRow], cols, 0), true

	case TableStepPrev:
		if hereCol > 0 {
			s0, e0 := atCell(hereRow, hereCol-1)
			return TableStepResult{SelStart: s0, SelEnd: e0}, true
		}
		if hereRow > 0 {
			s0, e0 := atCell(hereRow-1, len(rows[hereRow-1].cells)-1)
			return TableStepResult{SelStart: s0, SelEnd: e0}, true
		}
		s0, e0 := atCell(hereRow, 0)
		return TableStepResult{SelStart: s0, SelEnd: e0}, true

	case TableStepDown:
		if hasNextRow {
			nextR := rows[hereRow+1]
			if hereCol < len(nextR.cells) {
				s0, e0 := atCell(hereRow+1, hereCol)
				return TableStepResult{SelStart: s0, SelEnd: e0}, true
			}
			if hereCol < cols {
				return padRow(nextR, cols, hereCol), true
			}
			s0, e0 := atCell(hereRow+1, hereCol)
			return TableStepResult{SelStart: s0, SelEnd: e0}, true
		}
		return appendRow(rows[hereRow], cols, hereCol), true
	}
	return TableStepResult{}, false
}

// TableCellContext 检验 caret 是否位于 tableSrc 的合法表头或数据单元格内（排除分隔线行与空行），
// 并返回所在行列号、总列数及该列当前对齐方式。
func TableCellContext(tableSrc string, caret int) (TableCellMeta, bool) {
	lines, starts, end, tableCols, ok := parseTableLines(tableSrc)
	if !ok {
		return TableCellMeta{}, false
	}
	const delim = 1
	here := -1
	for i := range end {
		if caret >= starts[i] && caret <= starts[i]+len(lines[i]) {
			here = i
			break
		}
	}
	if here < 0 || here == delim {
		return TableCellMeta{}, false
	}
	row := SplitTableCellsForCols(lines[here], tableCols)
	if len(row) == 0 {
		return TableCellMeta{}, false
	}
	rel := caret - starts[here]
	col := len(row) - 1
	for ci, c := range row {
		if rel <= c.SegEnd {
			col = ci
			break
		}
	}
	delimCells := SplitTableCellsForCols(lines[delim], tableCols)
	align := AlignNone
	if col < len(delimCells) {
		align = parseTableDelimiterAlign(lines[delim][delimCells[col].SegStart:delimCells[col].SegEnd])
	}
	return TableCellMeta{
		Row:   here,
		Col:   col,
		Cols:  tableCols,
		Align: align,
	}, true
}

func parseTableLines(tableSrc string) (lines []string, starts []int, end, tableCols int, ok bool) {
	lines = strings.Split(tableSrc, "\n")
	starts = make([]int, len(lines))
	at := 0
	for i, ln := range lines {
		starts[i] = at
		at += len(ln) + 1
	}
	end = len(lines)
	for i, ln := range lines {
		if IsTableRowBlank(ln) {
			end = i
			break
		}
	}
	const delim = 1
	if end <= delim || !IsTableDelimiter(lines[delim]) {
		return nil, nil, 0, 0, false
	}
	tableCols = rawTableColCount(lines[delim])
	if tableCols <= 0 {
		return nil, nil, 0, 0, false
	}
	return lines, starts, end, tableCols, true
}

func parseTableDelimiterAlign(seg string) Align {
	core := strings.TrimSpace(seg)
	left := strings.HasPrefix(core, ":")
	right := strings.HasSuffix(core, ":")
	switch {
	case left && right:
		return AlignCenter
	case left:
		return AlignLeft
	case right:
		return AlignRight
	default:
		return AlignNone
	}
}

func formatDelimiterCell(seg string, align Align) string {
	trimmedLeft := strings.TrimLeft(seg, " \t")
	lead := seg[:len(seg)-len(trimmedLeft)]
	core := strings.TrimRight(trimmedLeft, " \t")
	trail := trimmedLeft[len(core):]
	dashes := max(3, strings.Count(core, "-"))
	body := strings.Repeat("-", dashes)
	switch align {
	case AlignLeft:
		body = ":" + body
	case AlignCenter:
		body = ":" + body + ":"
	case AlignRight:
		body = body + ":"
	}
	return lead + body + trail
}

func rewriteTableRowColumns(line string, tableCols int, mutate func([]string) []string) string {
	body, hasCR := strings.CutSuffix(line, "\r")
	prefix := tableRowPrefix(body)
	rest := body[len(prefix):]
	trimmed := strings.TrimSpace(rest)
	hasLeadPipe := strings.HasPrefix(trimmed, "|")
	hasTrailPipe := strings.HasSuffix(trimmed, "|") && !isEscapedPipeAt(trimmed, len(trimmed)-1)

	cells := SplitTableCellsForCols(body, tableCols)
	segs := make([]string, len(cells))
	for i, c := range cells {
		segs[i] = body[c.SegStart:c.SegEnd]
	}
	for len(segs) < tableCols {
		segs = append(segs, "  ")
	}

	next := mutate(segs)
	if len(next) == 1 && !hasLeadPipe && !hasTrailPipe {
		hasLeadPipe = true
		hasTrailPipe = true
	}
	// 无边界竖线的 GFM 表格在首列左侧或末列右侧插入空白单元格时，必须补齐对应边界竖线，
	// 否则 splitTableSegments 会把首尾空白当成缩进/尾随空白吞掉，导致表头与数据行少算 1 列。
	if len(next) > 0 && !hasLeadPipe && strings.TrimSpace(next[0]) == "" {
		hasLeadPipe = true
	}
	if len(next) > 0 && !hasTrailPipe && strings.TrimSpace(next[len(next)-1]) == "" {
		hasTrailPipe = true
	}

	var b strings.Builder
	b.WriteString(prefix)
	if hasLeadPipe {
		b.WriteByte('|')
	}
	for i, seg := range next {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(seg)
		// 防止无尾竖线行末尾自带奇数个反斜杠时，新追加的 `|` 被转义成普通字符破坏表格结构。
		if (i < len(next)-1 || hasTrailPipe) && hasOddTrailingBackslashes(seg) {
			b.WriteByte(' ')
		}
	}
	if hasTrailPipe {
		b.WriteByte('|')
	}
	if hasCR {
		b.WriteByte('\r')
	}
	return b.String()
}

func hasOddTrailingBackslashes(s string) bool {
	bs := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 1
}

func isEscapedPipeAt(s string, idx int) bool {
	bs := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 1
}

// TableChangeEdits 在表格原文中执行行列增删与列对齐改写，直接按已知列号与单元格边界输出
// 精确的非重叠 []text.Change（相对文档起点 tableStart）以及改写后的新光标相对偏移。
// 这样即使两列文本相同或无竖线表格删列补齐边界 `|`，也不会误伤同文档其他窗格在未改单元格上的选区。
func TableChangeEdits(tableStart int, tableSrc string, caret int, kind TableChangeKind) (changes []text.Change, newCaret int, ok bool) {
	lines, starts, end, tableCols, valid := parseTableLines(tableSrc)
	if !valid {
		return nil, 0, false
	}
	const delim = 1

	here := -1
	for i := range end {
		if caret >= starts[i] && caret <= starts[i]+len(lines[i]) {
			here = i
			break
		}
	}
	if here < 0 || here == delim {
		return nil, 0, false
	}
	row := SplitTableCellsForCols(lines[here], tableCols)
	if len(row) == 0 {
		return nil, 0, false
	}
	rel := caret - starts[here]
	col := len(row) - 1
	for ci, c := range row {
		if rel <= c.SegEnd {
			col = ci
			break
		}
	}

	switch kind {
	case TableColLeft, TableColRight:
		insCol := col
		if kind == TableColRight {
			insCol = col + 1
		}
		out := append([]string(nil), lines...)
		for i := range end {
			filler := "  "
			if i == delim {
				filler = " --- "
			}
			lineChanges, updatedLine := rowInsertColEdits(tableStart+starts[i], lines[i], tableCols, insCol, filler)
			changes = append(changes, lineChanges...)
			out[i] = updatedLine
		}
		return changes, tableCaretOffset(out, delim, here, insCol), true

	case TableDeleteCol:
		if tableCols <= 1 {
			return nil, 0, false
		}
		out := append([]string(nil), lines...)
		for i := range end {
			lineChanges, updatedLine := rowDeleteColEdits(tableStart+starts[i], lines[i], tableCols, col)
			changes = append(changes, lineChanges...)
			out[i] = updatedLine
		}
		return changes, tableCaretOffset(out, delim, here, min(col, tableCols-2)), true

	default:
		updated, nc, changed := TableChange(tableSrc, caret, kind)
		if !changed {
			return nil, 0, false
		}
		return TableTextChanges(tableStart, tableSrc, updated), nc, true
	}
}

func tableCaretOffset(out []string, delim, targetLine, targetCol int) int {
	lineOff := 0
	for i := range targetLine {
		lineOff += len(out[i]) + 1
	}
	newCols := rawTableColCount(out[delim])
	cells := SplitTableCellsForCols(out[targetLine], newCols)
	if len(cells) == 0 {
		return lineOff
	}
	cell := cells[min(targetCol, len(cells)-1)]
	return lineOff + cell.ContentStart
}

func applyLocalLineChanges(lineOff int, line string, changes []text.Change) string {
	if len(changes) == 0 {
		return line
	}
	var b strings.Builder
	cur := 0
	for _, ch := range changes {
		s0 := ch.Start - lineOff
		e0 := ch.End - lineOff
		b.WriteString(line[cur:s0])
		b.WriteString(ch.Insert)
		cur = e0
	}
	b.WriteString(line[cur:])
	return b.String()
}

func rowInsertColEdits(lineOff int, line string, tableCols, insCol int, filler string) ([]text.Change, string) {
	body, _ := strings.CutSuffix(line, "\r")
	prefix := tableRowPrefix(body)
	pLen := len(prefix)
	trimmed := strings.TrimSpace(body[pLen:])
	hasLeadPipe := strings.HasPrefix(trimmed, "|")
	hasTrailPipe := strings.HasSuffix(trimmed, "|") && !isEscapedPipeAt(trimmed, len(trimmed)-1)
	cells := SplitTableCellsForCols(body, tableCols)
	if len(cells) < tableCols {
		// 极少见的短行缺列场景：先按现有规则补齐再生成行级变更。
		updated := rewriteTableRowColumns(line, tableCols, func(segs []string) []string {
			pos := min(insCol, len(segs))
			res := make([]string, 0, len(segs)+1)
			res = append(res, segs[:pos]...)
			res = append(res, filler)
			res = append(res, segs[pos:]...)
			return res
		})
		if updated == line {
			return nil, line
		}
		return []text.Change{minimalLineChangeSuffixFirst(lineOff, line, updated)}, updated
	}

	var changes []text.Change
	switch {
	case insCol <= 0:
		if hasLeadPipe {
			at := lineOff + cells[0].SegStart
			changes = append(changes, text.Change{Start: at, End: at, Insert: filler + "|"})
		} else {
			at := lineOff + pLen
			ins := filler + "|"
			if strings.TrimSpace(filler) == "" {
				ins = "|" + ins
			}
			changes = append(changes, text.Change{Start: at, End: at, Insert: ins})
		}
	case insCol < len(cells):
		// 精确插在目标列左侧已有 `|` 之前，不触碰左右相邻单元格正文。
		at := lineOff + cells[insCol-1].SegEnd
		changes = append(changes, text.Change{Start: at, End: at, Insert: "|" + filler})
	default:
		last := cells[len(cells)-1]
		at := lineOff + last.SegEnd
		ins := "|" + filler
		if hasOddTrailingBackslashes(body[last.SegStart:last.SegEnd]) {
			ins = " " + ins
		}
		if !hasTrailPipe && strings.TrimSpace(filler) == "" {
			ins += "|"
		}
		changes = append(changes, text.Change{Start: at, End: at, Insert: ins})
	}
	return changes, applyLocalLineChanges(lineOff, line, changes)
}

func rowDeleteColEdits(lineOff int, line string, tableCols, col int) ([]text.Change, string) {
	body, _ := strings.CutSuffix(line, "\r")
	prefix := tableRowPrefix(body)
	pLen := len(prefix)
	trimmed := strings.TrimSpace(body[pLen:])
	hasLeadPipe := strings.HasPrefix(trimmed, "|")
	hasTrailPipe := strings.HasSuffix(trimmed, "|") && !isEscapedPipeAt(trimmed, len(trimmed)-1)
	cells := SplitTableCellsForCols(body, tableCols)
	if len(cells) < tableCols || col < 0 || col >= len(cells) {
		updated := rewriteTableRowColumns(line, tableCols, func(segs []string) []string {
			if col < 0 || col >= len(segs) {
				return segs
			}
			res := make([]string, 0, len(segs)-1)
			res = append(res, segs[:col]...)
			res = append(res, segs[col+1:]...)
			return res
		})
		if updated == line {
			return nil, line
		}
		return []text.Change{minimalLineChangeSuffixFirst(lineOff, line, updated)}, updated
	}

	remain := len(cells) - 1
	remFirst := 0
	if col == 0 {
		remFirst = 1
	}
	remLast := len(cells) - 1
	if col == len(cells)-1 {
		remLast = len(cells) - 2
	}
	needLead := !hasLeadPipe && (remain == 1 || strings.TrimSpace(body[cells[remFirst].SegStart:cells[remFirst].SegEnd]) == "")
	needTrail := !hasTrailPipe && (remain == 1 || strings.TrimSpace(body[cells[remLast].SegStart:cells[remLast].SegEnd]) == "")

	var changes []text.Change
	if col == 0 {
		delS := cells[0].SegStart
		delE := cells[0].SegEnd + 1 // 连同第 0 列右侧分隔 `|` 一并删除
		leadIns := ""
		if needLead {
			leadIns = "|"
		}
		changes = append(changes, text.Change{Start: lineOff + delS, End: lineOff + delE, Insert: leadIns})
		if needTrail {
			last := cells[remLast]
			at := lineOff + last.SegEnd
			trailIns := "|"
			if hasOddTrailingBackslashes(body[last.SegStart:last.SegEnd]) {
				trailIns = " |"
			}
			changes = append(changes, text.Change{Start: at, End: at, Insert: trailIns})
		}
	} else {
		if needLead {
			at := lineOff + pLen
			changes = append(changes, text.Change{Start: at, End: at, Insert: "|"})
		}
		delS := cells[col].SegStart - 1 // 连同目标列左侧分隔 `|` 一并删除
		delE := cells[col].SegEnd
		if col == len(cells)-1 && needTrail {
			prev := cells[remLast]
			trailIns := "|"
			if hasOddTrailingBackslashes(body[prev.SegStart:prev.SegEnd]) {
				trailIns = " |"
			}
			changes = append(changes, text.Change{Start: lineOff + delS, End: lineOff + delE, Insert: trailIns})
		} else {
			changes = append(changes, text.Change{Start: lineOff + delS, End: lineOff + delE, Insert: ""})
			if needTrail {
				last := cells[remLast]
				at := lineOff + last.SegEnd
				trailIns := "|"
				if hasOddTrailingBackslashes(body[last.SegStart:last.SegEnd]) {
					trailIns = " |"
				}
				changes = append(changes, text.Change{Start: at, End: at, Insert: trailIns})
			}
		}
	}
	return changes, applyLocalLineChanges(lineOff, line, changes)
}

// TableChange 在表格原文中执行行列增删与列对齐改写，返回修改后的全文切片与新光标相对偏移。
func TableChange(tableSrc string, caret int, kind TableChangeKind) (string, int, bool) {
	lines, starts, end, tableCols, ok := parseTableLines(tableSrc)
	if !ok {
		return "", 0, false
	}
	const delim = 1
	quote := tableRowPrefix(lines[delim])

	here := -1
	for i := range end {
		if caret >= starts[i] && caret <= starts[i]+len(lines[i]) {
			here = i
			break
		}
	}
	if here < 0 || here == delim {
		return "", 0, false
	}
	row := SplitTableCellsForCols(lines[here], tableCols)
	if len(row) == 0 {
		return "", 0, false
	}
	rel := caret - starts[here]
	col := len(row) - 1
	for ci, c := range row {
		if rel <= c.SegEnd {
			col = ci
			break
		}
	}

	out := append([]string(nil), lines...)
	var targetLine, targetCol int
	switch kind {
	case TableRowAbove, TableRowBelow:
		below := kind == TableRowBelow
		if !below && here == 0 {
			return "", 0, false
		}
		insAt := here
		if below {
			if here == 0 {
				insAt = delim + 1
			} else {
				insAt = here + 1
			}
		}
		cols := max(tableCols, len(row))
		newLine := quote + "|" + strings.Repeat("  |", cols)
		if strings.HasSuffix(lines[delim], "\r") {
			newLine += "\r"
		}
		out = append(out[:insAt], append([]string{newLine}, out[insAt:]...)...)
		targetLine, targetCol = insAt, col

	case TableDeleteRow:
		if here == 0 {
			return "", 0, false
		}
		out = append(out[:here], out[here+1:]...)
		ln := here
		if here+1 >= end {
			ln = here - 1
		}
		if ln == delim {
			ln = 0
		}
		targetLine, targetCol = ln, col

	case TableColLeft, TableColRight:
		insCol := col
		if kind == TableColRight {
			insCol = col + 1
		}
		for i := range end {
			filler := "  "
			if i == delim {
				filler = " --- "
			}
			out[i] = rewriteTableRowColumns(out[i], tableCols, func(segs []string) []string {
				pos := min(insCol, len(segs))
				res := make([]string, 0, len(segs)+1)
				res = append(res, segs[:pos]...)
				res = append(res, filler)
				res = append(res, segs[pos:]...)
				return res
			})
		}
		targetLine, targetCol = here, insCol

	case TableDeleteCol:
		if tableCols <= 1 {
			return "", 0, false
		}
		for i := range end {
			out[i] = rewriteTableRowColumns(out[i], tableCols, func(segs []string) []string {
				if col >= len(segs) {
					return segs
				}
				res := make([]string, 0, len(segs)-1)
				res = append(res, segs[:col]...)
				res = append(res, segs[col+1:]...)
				return res
			})
		}
		targetLine, targetCol = here, min(col, tableCols-2)

	case TableAlignNone, TableAlignLeft, TableAlignCenter, TableAlignRight:
		align := AlignNone
		switch kind {
		case TableAlignLeft:
			align = AlignLeft
		case TableAlignCenter:
			align = AlignCenter
		case TableAlignRight:
			align = AlignRight
		}
		oldDelimLen := len(out[delim])
		out[delim] = rewriteTableRowColumns(out[delim], tableCols, func(segs []string) []string {
			if col >= len(segs) {
				return segs
			}
			segs[col] = formatDelimiterCell(segs[col], align)
			return segs
		})
		newCaret := caret
		if here > delim {
			newCaret += len(out[delim]) - oldDelimLen
		}
		return strings.Join(out, "\n"), max(0, newCaret), true

	default:
		return "", 0, false
	}

	lineOff := 0
	for i := range targetLine {
		lineOff += len(out[i]) + 1
	}
	newCols := rawTableColCount(out[delim])
	cells := SplitTableCellsForCols(out[targetLine], newCols)
	if len(cells) == 0 {
		return "", 0, false
	}
	cell := cells[min(targetCol, len(cells)-1)]
	return strings.Join(out, "\n"), lineOff + cell.ContentStart, true
}

// TableDeleteRange 计算删除整张表格 [start, end) 时的实际删除字节区间与新光标偏移
// （对齐 Winc live/replace.rs::after_table_removal：正确吸收行首引用/缩进前缀，避免前缀残留并粘连到下一行）。
func TableDeleteRange(src string, start, end int) (delStart, delEnd, newCaret int, ok bool) {
	if start < 0 || end <= start || end > len(src) {
		return 0, 0, 0, false
	}
	lineStart := strings.LastIndexByte(src[:start], '\n') + 1
	firstLineEnd := end
	if rel := strings.IndexByte(src[lineStart:end], '\n'); rel >= 0 {
		firstLineEnd = lineStart + rel
	}
	firstFullLine := src[lineStart:firstLineEnd]
	rowPrefix := tableRowPrefix(firstFullLine)
	leadBeforeTable := src[lineStart:start]

	delStart, delEnd = start, end
	hasPrefix := rowPrefix != ""
	// 若表格起点前方仅包含行首引用/列表缩进前缀，一并纳入删除区间，防止删除后残留 `> ` 或空白粘连下一行。
	prefixOwned := true
	if leadBeforeTable != "" {
		if len(rowPrefix) >= len(leadBeforeTable) {
			delStart = lineStart
		} else {
			// 例如紧接在 `- ` 列表标记同行右侧的表格：保留 `- `，并按非空后继保留换行防粘连。
			hasPrefix = true
			prefixOwned = false
		}
	}

	nextEnd := delEnd
	if nextEnd < len(src) && src[nextEnd] == '\r' {
		nextEnd++
	}
	if nextEnd < len(src) && src[nextEnd] == '\n' {
		afterNL := nextEnd + 1
		keepNL := false
		if !prefixOwned && afterNL < len(src) {
			nextLine := src[afterNL:]
			if nl := strings.IndexByte(nextLine, '\n'); nl >= 0 {
				nextLine = nextLine[:nl]
			}
			if !IsTableRowBlank(nextLine) {
				keepNL = true
			}
		}
		if !keepNL {
			delEnd = afterNL
			// 若为顶层无前缀表格且前方已处于文首或已带段落空行，一并吞掉紧随其后的单个多余空行，避免删表留下三连换行。
			if !hasPrefix && (delStart == 0 || strings.HasSuffix(src[:delStart], "\n\n")) {
				blankEnd := delEnd
				if blankEnd < len(src) && src[blankEnd] == '\r' {
					blankEnd++
				}
				if blankEnd < len(src) && src[blankEnd] == '\n' {
					delEnd = blankEnd + 1
				}
			}
		}
	}
	newCaret = min(delStart, len(src)-(delEnd-delStart))
	return delStart, delEnd, max(0, newCaret), true
}

// TableTextChanges 为表格改写生成按行最小非重叠变更列表：
// 行数不变的列增删与对齐操作逐行生成独立 text.Change（后缀优先锚定在竖线边界），
// 使单次 Transaction 既支持单步撤销，又保留同文档其他窗格在未改单元格上的光标与选区；
// 行数变化的行增删继续走单区间最小变更。
func TableTextChanges(start int, oldStr, newStr string) []text.Change {
	if oldStr == newStr {
		return nil
	}
	oldLines := strings.Split(oldStr, "\n")
	newLines := strings.Split(newStr, "\n")
	if len(oldLines) != len(newLines) {
		return minimalTextChanges(start, oldStr, newStr)
	}
	changes := make([]text.Change, 0, len(oldLines))
	off := start
	for i, oldLn := range oldLines {
		newLn := newLines[i]
		if oldLn != newLn {
			changes = append(changes, minimalLineChangeSuffixFirst(off, oldLn, newLn))
		}
		off += len(oldLn) + 1
	}
	return changes
}

func minimalLineChangeSuffixFirst(start int, oldStr, newStr string) text.Change {
	suffix := 0
	minLen := min(len(oldStr), len(newStr))
	for suffix < minLen && oldStr[len(oldStr)-1-suffix] == newStr[len(newStr)-1-suffix] {
		suffix++
	}
	for suffix > 0 && (!isRuneBoundaryAt(oldStr, len(oldStr)-suffix) || !isRuneBoundaryAt(newStr, len(newStr)-suffix)) {
		suffix--
	}
	prefix := 0
	maxPre := min(len(oldStr)-suffix, len(newStr)-suffix)
	for prefix < maxPre && oldStr[prefix] == newStr[prefix] {
		prefix++
	}
	prefix = snapStringBoundary(oldStr, prefix)
	return text.Change{
		Start:  start + prefix,
		End:    start + len(oldStr) - suffix,
		Insert: newStr[prefix : len(newStr)-suffix],
	}
}

// MinimalTextChanges 将 start 处的 oldStr 替换为 newStr，返回首尾去公共前后缀后的最小变更切片。
func MinimalTextChanges(start int, oldStr, newStr string) []text.Change {
	return minimalTextChanges(start, oldStr, newStr)
}

// minimalTextChanges 将 start 处的 old 替换为 new，仅返回首尾去公共前后缀后的最小单个 text.Change。
func minimalTextChanges(start int, oldStr, newStr string) []text.Change {
	if oldStr == newStr {
		return nil
	}
	prefix := 0
	minLen := min(len(oldStr), len(newStr))
	for prefix < minLen && oldStr[prefix] == newStr[prefix] {
		prefix++
	}
	prefix = snapStringBoundary(oldStr, prefix)
	suffix := 0
	for suffix < len(oldStr)-prefix && suffix < len(newStr)-prefix &&
		oldStr[len(oldStr)-1-suffix] == newStr[len(newStr)-1-suffix] {
		suffix++
	}
	// 对齐 UTF-8 字符边界避免切开多字节汉字。
	for suffix > 0 && !isRuneBoundaryAt(oldStr, len(oldStr)-suffix) {
		suffix--
	}
	return []text.Change{{
		Start:  start + prefix,
		End:    start + len(oldStr) - suffix,
		Insert: newStr[prefix : len(newStr)-suffix],
	}}
}

func isRuneBoundaryAt(s string, off int) bool {
	if off <= 0 || off >= len(s) {
		return true
	}
	return s[off]&0xC0 != 0x80
}
