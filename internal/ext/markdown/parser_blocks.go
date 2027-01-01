package markdown

import "strings"

type linkDefSpan struct {
	start int
	end   int
}

// extractLinkDefs 独立扫描原文中的 CommonMark 引用式链接定义（[label]: dest "title"），
// 弥补 mygo/ui/markdown/parser 不导出 refs/defs 且移除纯定义段落的行为。
func extractLinkDefs(src string, fm frontmatterSpec) (string, []linkDefSpan) {
	pos := 0
	if fm.valid {
		pos = fm.end
		if pos < len(src) && src[pos] == '\n' {
			pos++
		}
	}

	var (
		defs   strings.Builder
		spans  []linkDefSpan
		inCode bool
		fenceC byte
		fenceN int
	)

	for pos < len(src) {
		lineEnd := len(src)
		next := len(src)
		if rel := strings.IndexByte(src[pos:], '\n'); rel >= 0 {
			lineEnd = pos + rel
			next = lineEnd + 1
		}
		line := src[pos:lineEnd]
		trimmed, indent := trimLeadingSpaces(line, 4)

		if inCode {
			if indent < 4 && isClosingFenceLine(trimmed, fenceC, fenceN) {
				inCode = false
			}
			pos = next
			continue
		}

		if indent < 4 {
			if fc, fn, ok := parseOpeningFenceLine(trimmed); ok {
				inCode = true
				fenceC, fenceN = fc, fn
				pos = next
				continue
			}
			if defEnd, ok := matchLinkDefAt(src, pos, lineEnd); ok {
				if defs.Len() > 0 {
					defs.WriteByte('\n')
				}
				defs.WriteString(src[pos:defEnd])
				spans = append(spans, linkDefSpan{start: pos, end: defEnd})
				pos = defEnd
				if pos < len(src) && src[pos] == '\n' {
					pos++
				}
				continue
			}
		}
		pos = next
	}

	return defs.String(), spans
}

func trimLeadingSpaces(s string, maxSpaces int) (string, int) {
	n := 0
	for n < len(s) && n < maxSpaces && s[n] == ' ' {
		n++
	}
	return s[n:], n
}

func parseOpeningFenceLine(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	c := trimmed[0]
	if c != '`' && c != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == c {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	// 反引号围栏的 info 字符串不能包含反引号（CommonMark §4.5）。
	if c == '`' && strings.IndexByte(trimmed[n:], '`') >= 0 {
		return 0, 0, false
	}
	return c, n, true
}

func isClosingFenceLine(trimmed string, fenceC byte, fenceN int) bool {
	n := 0
	for n < len(trimmed) && trimmed[n] == fenceC {
		n++
	}
	if n < fenceN {
		return false
	}
	for i := n; i < len(trimmed); i++ {
		if trimmed[i] != ' ' && trimmed[i] != '\t' {
			return false
		}
	}
	return true
}

// matchLinkDefAt 判断 pos 处是否为合法的单行引用链接定义（含可选标题）。
func matchLinkDefAt(src string, pos, lineEnd int) (int, bool) {
	line := src[pos:lineEnd]
	trimmed, indent := trimLeadingSpaces(line, 3)
	if indent > 3 || len(trimmed) < 5 || trimmed[0] != '[' {
		return 0, false
	}
	// 排除脚注定义 [^id]: 与双链 [[...]]。
	if trimmed[1] == '^' || trimmed[1] == '[' {
		return 0, false
	}
	closeBracket := -1
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] == '\\' && i+1 < len(trimmed) {
			i++
			continue
		}
		if trimmed[i] == '[' {
			return 0, false
		}
		if trimmed[i] == ']' {
			closeBracket = i
			break
		}
	}
	if closeBracket <= 1 || closeBracket+1 >= len(trimmed) || trimmed[closeBracket+1] != ':' {
		return 0, false
	}
	if strings.TrimSpace(trimmed[1:closeBracket]) == "" {
		return 0, false
	}
	rest := strings.TrimLeft(trimmed[closeBracket+2:], " \t")
	if rest == "" {
		return 0, false
	}
	// 目标 URL：尖括号形式或无空白连续串。
	destEnd := 0
	if rest[0] == '<' {
		gt := strings.IndexByte(rest[1:], '>')
		if gt < 0 {
			return 0, false
		}
		destEnd = gt + 2
	} else {
		for destEnd < len(rest) && rest[destEnd] != ' ' && rest[destEnd] != '\t' {
			if rest[destEnd] < 0x20 || rest[destEnd] == 0x7f {
				return 0, false
			}
			destEnd++
		}
	}
	if destEnd == 0 {
		return 0, false
	}
	tail := strings.TrimSpace(rest[destEnd:])
	if tail != "" {
		// 可选标题必须由 "..."、'...' 或 (...) 包裹。
		first, last := tail[0], tail[len(tail)-1]
		validTitle := len(tail) >= 2 &&
			((first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '(' && last == ')'))
		if !validTitle {
			return 0, false
		}
	}
	return lineEnd, true
}

func isCoveredByBlocks(blocks []Block, start, end int) bool {
	for _, b := range blocks {
		if start >= b.Start && end <= b.End {
			return true
		}
	}
	return false
}

func makeLinkDefBlock(src string, start, end int, dl docLines) Block {
	raw := src[start:end]
	var sm SourceMap
	sm.Push(0, 0, uint32(len(raw)))
	return Block{
		Kind:  BlockLinkDef,
		Start: start,
		End:   end,
		Line:  dl.lineOf(start),
		Inline: Inline{
			Text: raw,
			Runs: []Run{{Start: 0, End: len(raw), Style: StyleSyntax}},
			Map:  sm,
		},
	}
}

// pairDetailsBlocks 将跨空行的 <details>...</details> HTML 块重新配对为折叠容器（受 maxNesting 保护）。
func pairDetailsBlocks(blocks []Block, src string, depth int) []Block {
	if depth >= maxNesting || len(blocks) == 0 {
		return blocks
	}
	out := make([]Block, 0, len(blocks))
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		if b.Kind != BlockHTML || !isDetailsOpen(b.CodeText) || isDetailsClose(b.CodeText) {
			out = append(out, b)
			continue
		}
		nest := 1
		closeIdx := -1
		for j := i + 1; j < len(blocks); j++ {
			if blocks[j].Kind == BlockHTML {
				if isDetailsOpen(blocks[j].CodeText) && !isDetailsClose(blocks[j].CodeText) {
					nest++
				} else if isDetailsClose(blocks[j].CodeText) {
					nest--
					if nest == 0 {
						closeIdx = j
						break
					}
				}
			}
		}
		if closeIdx < 0 {
			out = append(out, b)
			continue
		}
		inner := pairDetailsBlocks(blocks[i+1:closeIdx], src, depth+1)
		detailsEnd := blocks[closeIdx].End
		for _, ch := range inner {
			detailsEnd = max(detailsEnd, ch.End)
		}
		out = append(out, Block{
			Kind:     BlockDetails,
			Start:    b.Start,
			End:      detailsEnd,
			Line:     b.Line,
			Summary:  extractSummary(b.CodeText),
			Open:     strings.Contains(strings.ToLower(b.CodeText), " open"),
			Children: inner,
		})
		i = closeIdx
	}
	return out
}

func isDetailsOpen(html string) bool {
	lower := strings.ToLower(strings.TrimSpace(html))
	return strings.HasPrefix(lower, "<details") && (len(lower) == 8 || lower[8] == '>' || lower[8] == ' ' || lower[8] == '\t' || lower[8] == '\n')
}

func isDetailsClose(html string) bool {
	return strings.Contains(strings.ToLower(html), "</details>")
}

func extractSummary(html string) string {
	lower := strings.ToLower(html)
	s := strings.Index(lower, "<summary>")
	if s < 0 {
		return "详细信息"
	}
	s += len("<summary>")
	e := strings.Index(lower[s:], "</summary>")
	if e < 0 {
		return "详细信息"
	}
	title := strings.TrimSpace(html[s : s+e])
	if title == "" {
		return "详细信息"
	}
	return title
}

func isBareHashesLine(s string) bool {
	if strings.ContainsRune(s, '\n') {
		return false
	}
	body := strings.TrimLeft(s, " ")
	if len(s)-len(body) > 3 || len(body) == 0 || len(body) > 6 {
		return false
	}
	for i := 0; i < len(body); i++ {
		if body[i] != '#' {
			return false
		}
	}
	return true
}

func isBareQuoteLine(s string) bool {
	if strings.ContainsRune(s, '\n') || s == "" {
		return false
	}
	last := s[len(s)-1]
	return last != ' ' && last != '\t'
}

func makeLiteralParagraphBlock(src string, start, end, line int) Block {
	raw := safeSlice(src, start, end)
	var sm SourceMap
	var runs []Run
	if len(raw) > 0 {
		sm.Push(0, 0, uint32(len(raw)))
		runs = []Run{{Start: 0, End: len(raw)}}
	} else {
		sm.Push(0, 0, 0)
	}
	return Block{
		Kind:  BlockParagraph,
		Start: start,
		End:   end,
		Line:  line,
		Inline: Inline{
			Text: raw,
			Runs: runs,
			Map:  sm,
		},
	}
}

func makeEmptyOrWhitespaceParagraph(src string, contentStart, lineEnd, line int) Block {
	if contentStart < lineEnd {
		rest := safeSlice(src, contentStart, lineEnd)
		if strings.TrimSpace(rest) == "" {
			var sm SourceMap
			sm.Push(0, 0, uint32(len(rest)))
			return Block{
				Kind:  BlockParagraph,
				Start: contentStart,
				End:   lineEnd,
				Line:  line,
				Inline: Inline{
					Text: rest,
					Runs: []Run{{Start: 0, End: len(rest)}},
					Map:  sm,
				},
			}
		}
	}
	var sm SourceMap
	sm.Push(0, 0, 0)
	return Block{
		Kind:   BlockParagraph,
		Start:  lineEnd,
		End:    lineEnd,
		Line:   line,
		Inline: Inline{Map: sm},
	}
}

func indentVisualWidth(s string) int {
	w := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\t' {
			w += 4 - (w % 4)
		} else {
			w++
		}
	}
	return w
}

// rescueItemEmptySublists 还原列表项内因空子项被误判为 Setext H2 或被并入父段落的场景，
// 若还原出的空子列表紧接同类型子列表且中间无空行（如 `- 第一\n  - \n  - 子2`），合并为同一紧凑子列表。
func rescueItemEmptySublists(subBlocks []Block, parentLinePrefix LinePrefix, src string, dl docLines) []Block {
	if len(subBlocks) == 0 {
		return subBlocks
	}
	var out []Block
	changed := false
	for i := 0; i < len(subBlocks); i++ {
		sb := subBlocks[i]
		var rescued []Block
		var ok bool
		switch sb.Kind {
		case BlockHeading:
			if sb.Level == 2 {
				rescued, ok = rescueSetextEmptySublist(sb, src, dl)
			}
		case BlockParagraph:
			rescued, ok = rescueParagraphEmptySublist(sb, parentLinePrefix, src, dl)
		}
		if !ok {
			if changed {
				out = append(out, sb)
			}
			continue
		}
		if !changed {
			out = make([]Block, 0, len(subBlocks)+1)
			out = append(out, subBlocks[:i]...)
			changed = true
		}
		// 若紧随块是同类型紧凑子列表（如在已有子项上方回车并 Tab 插入空子项），合并至同一子列表。
		if len(rescued) == 2 && rescued[1].Kind == BlockList && !rescued[1].Items[0].Bare && i+1 < len(subBlocks) {
			next := subBlocks[i+1]
			if next.Kind == BlockList && next.Ordered == rescued[1].Ordered &&
				!strings.Contains(safeSlice(src, rescued[1].End, next.Start), "\n\n") {
				rescued[1].Items = append(rescued[1].Items, next.Items...)
				rescued[1].End = max(rescued[1].End, next.End)
				rescued[1].Tight = rescued[1].Tight && next.Tight
				i++
			}
		}
		out = append(out, rescued...)
	}
	if !changed {
		return subBlocks
	}
	return out
}

// rescueSetextEmptySublist 识别列表项内因次行仅含单个 `-`（如 `  -` 或 `  - `）而被误判为 Setext H2 的场景，
// 还原为父段 + 子列表项，并按 Winc empty_item() 规则区分裸 `-` 与带空格的空子项 `- `。
func rescueSetextEmptySublist(h Block, src string, dl docLines) ([]Block, bool) {
	raw := safeSlice(src, h.Start, h.End)
	trimmed := strings.TrimRight(raw, " \t\r\n")
	if !strings.HasSuffix(trimmed, "-") {
		return nil, false
	}
	nl := strings.LastIndexByte(trimmed, '\n')
	if nl < 0 {
		return nil, false
	}
	beforeDash := trimmed[nl+1 : len(trimmed)-1]
	for i := 0; i < len(beforeDash); i++ {
		if beforeDash[i] != ' ' && beforeDash[i] != '\t' && beforeDash[i] != '>' {
			return nil, false
		}
	}

	parentEnd := h.Start + nl
	dashLineStart := parentEnd + 1
	dashPos := h.Start + len(trimmed) - 1
	dashEnd := h.End

	// Setext 标题的行内内容仅涵盖下划线之前的文本，直接转为段落即可保留文档级引用链接与行内映射。
	parentBlk := Block{
		Kind:   BlockParagraph,
		Start:  h.Start,
		End:    parentEnd,
		Line:   h.Line,
		Inline: h.Inline,
	}

	subLine := dl.lineOf(dashLineStart)
	rawSubLine := strings.TrimRight(safeSlice(src, dashLineStart, dashEnd), "\r")
	subPrefix := ParseLinePrefix(rawSubLine)
	var subItem ListItem
	if subPrefix.Marker == nil {
		subItem = ListItem{
			Start:  dashPos,
			End:    dashEnd,
			Bare:   true,
			Blocks: []Block{makeLiteralParagraphBlock(src, dashPos, dashEnd, subLine)},
		}
	} else {
		contentStart := clampInt(dashLineStart+subPrefix.ContentOffset(), dashLineStart, dashEnd)
		subItem = ListItem{
			Start:  dashPos,
			End:    dashEnd,
			Bare:   false,
			Blocks: []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, dashEnd, subLine)},
		}
	}
	subList := Block{
		Kind:        BlockList,
		Start:       dashPos,
		End:         dashEnd,
		Line:        subLine,
		StartNumber: 1,
		Tight:       true,
		Items:       []ListItem{subItem},
	}
	return []Block{parentBlk, subList}, true
}

// rescueParagraphEmptySublist 识别被 CommonMark §5.2 吞进父段落末尾的空缩进子列表项
// （如 `1. 测试\n   1. `、`* 测试\n  * `、`+ 测试\n  + `、`- 测试\n  1. `），拆分为父段 + 嵌套子列表。
func rescueParagraphEmptySublist(para Block, parentLinePrefix LinePrefix, src string, dl docLines) ([]Block, bool) {
	raw := safeSlice(src, para.Start, para.End)
	nl := strings.LastIndexByte(raw, '\n')
	if nl < 0 {
		return nil, false
	}
	subLineStart := para.Start + nl + 1
	subLineEnd := para.End
	rawSubLine := strings.TrimRight(safeSlice(src, subLineStart, subLineEnd), "\r")
	subPrefix := ParseLinePrefix(rawSubLine)
	if subPrefix.Marker == nil || strings.TrimSpace(subPrefix.Rest) != "" {
		return nil, false
	}
	if subPrefix.QuoteDepth != parentLinePrefix.QuoteDepth ||
		indentVisualWidth(subPrefix.Indent) <= indentVisualWidth(parentLinePrefix.Indent) {
		return nil, false
	}

	parentEnd := para.Start + nl
	parentBlk, ok := parseSingleLeafText(safeSlice(src, para.Start, parentEnd), "")
	if ok && parentBlk.Kind == BlockParagraph {
		parentBlk.Start = para.Start
		parentBlk.End = parentEnd
		parentBlk.Line = para.Line
	} else {
		parentBlk = makeLiteralParagraphBlock(src, para.Start, parentEnd, para.Line)
	}

	markerPos := clampInt(subLineStart+len(subPrefix.Quote)+len(subPrefix.Indent), subLineStart, subLineEnd)
	subLine := dl.lineOf(subLineStart)
	var taskPtr *bool
	taskSrc := -1
	if subPrefix.Marker.Task {
		checked := subPrefix.Marker.Checked
		taskPtr = &checked
		taskSrc = subLineStart + subPrefix.TaskOffset()
	}
	contentStart := clampInt(subLineStart+subPrefix.ContentOffset(), subLineStart, subLineEnd)
	startNum := 1
	if n, ok := subPrefix.Marker.Number(); ok && n > 0 {
		startNum = int(n)
	}
	subList := Block{
		Kind:        BlockList,
		Start:       markerPos,
		End:         subLineEnd,
		Line:        subLine,
		Ordered:     subPrefix.Marker.Ordered(),
		StartNumber: startNum,
		Tight:       true,
		Items: []ListItem{{
			Start:      markerPos,
			End:        subLineEnd,
			Task:       taskPtr,
			TaskSource: taskSrc,
			Bare:       false,
			Blocks:     []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, subLineEnd, subLine)},
		}},
	}
	return []Block{parentBlk, subList}, true
}

// insertBlankLineBlocks 对齐 Winc blank.rs：
// 1. 顶层列表在相邻项间隔 >= 2 条连续空行时拆分为多个列表块（保持有序序号接续）；
// 2. 保留文首空行、块间第 2 个及以上连续空行以及文末 `\n\n` 产生的尾空行槽位。
func insertBlankLineBlocks(blocks []Block, src string, dl docLines) []Block {
	if len(src) == 0 {
		return blocks
	}
	nLines := dl.count()
	if nLines == 0 {
		return blocks
	}

	// 收集已有叶子覆盖的行，用于精准识别块间及列表项间的真实空行。
	leafCovered := make([]bool, nLines)
	var tmpLeaves []LeafRange
	for i := range blocks {
		collectLeaves(&blocks[i], i, src, &tmpLeaves)
	}
	markLineBounds := func(covered []bool, start, end int, trimBlank bool) {
		if start > len(src) {
			return
		}
		if end <= start {
			covered[dl.lineOf(start)] = true
			return
		}
		first := dl.lineOf(start)
		last := max(first, dl.lineOf(end-1))
		if trimBlank {
			for last > first && dl.isBlank(last) {
				last--
			}
		}
		for l := first; l <= last; l++ {
			covered[l] = true
		}
	}
	for _, lf := range tmpLeaves {
		markLineBounds(leafCovered, lf.Start, lf.End, lf.Kind == LeafProse)
	}

	// 顶层列表遇 >= 2 连续空行拆段，释放多余空行为顶层左对齐空行槽位。
	blocks = splitListsOnBlankLines(blocks, dl, leafCovered)

	covered := make([]bool, nLines)
	for _, b := range blocks {
		markLineBounds(covered, b.Start, b.End, true)
	}

	// 找出所有未覆盖且满足「文首空行 或 上一行也是空行」的空行槽位（含文末 `\n\n` 后的最终空行！）。
	var slots []int
	for l := range nLines {
		if !covered[l] && dl.isBlank(l) && (l == 0 || dl.isBlank(l-1)) {
			slots = append(slots, l)
		}
	}
	if len(slots) == 0 {
		return blocks
	}

	out := make([]Block, 0, len(blocks)+len(slots))
	sIdx := 0
	for _, b := range blocks {
		for sIdx < len(slots) && slots[sIdx] <= b.Line {
			l := slots[sIdx]
			out = append(out, makeBlankBlock(dl.start(l), dl.start(l), l))
			sIdx++
		}
		out = append(out, b)
	}
	for sIdx < len(slots) {
		l := slots[sIdx]
		out = append(out, makeBlankBlock(dl.start(l), dl.start(l), l))
		sIdx++
	}
	return out
}

func splitListsOnBlankLines(blocks []Block, dl docLines, leafCovered []bool) []Block {
	out := make([]Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind != BlockList || len(b.Items) < 2 {
			out = append(out, b)
			continue
		}
		type splitPt struct {
			itemIdx    int
			gapStart   int
			markerLine int
			startNum   int
		}
		var splits []splitPt
		prevLine := dl.lineOf(b.Items[0].Start)
		for idx := 1; idx < len(b.Items); idx++ {
			itemLine := dl.lineOf(b.Items[idx].Start)
			markerLine, ok := findItemMarkerLine(dl, prevLine, itemLine, b.Ordered)
			if !ok {
				prevLine = itemLine
				continue
			}
			gapStart := markerLine
			for gapStart > prevLine && !leafCovered[gapStart-1] && dl.isBlank(gapStart-1) {
				gapStart--
			}
			if markerLine-gapStart >= 2 {
				splits = append(splits, splitPt{
					itemIdx:    idx,
					gapStart:   gapStart,
					markerLine: markerLine,
					startNum:   b.StartNumber + idx,
				})
			}
			prevLine = markerLine
		}
		if len(splits) == 0 {
			out = append(out, b)
			continue
		}

		// 按切分点正序组装各段列表块。
		curStartIdx := 0
		curStartByte := b.Start
		curLine := b.Line
		curStartNum := b.StartNumber
		for _, sp := range splits {
			segItems := append([]ListItem(nil), b.Items[curStartIdx:sp.itemIdx]...)
			segEnd := dl.end(sp.gapStart - 1)
			if len(segItems) > 0 && segItems[len(segItems)-1].End < segEnd {
				segEnd = segItems[len(segItems)-1].End
			}
			out = append(out, Block{
				Kind:        BlockList,
				Start:       curStartByte,
				End:         max(curStartByte, segEnd),
				Line:        curLine,
				Ordered:     b.Ordered,
				StartNumber: curStartNum,
				Tight:       b.Tight,
				Items:       segItems,
			})
			curStartIdx = sp.itemIdx
			curStartByte = dl.start(sp.markerLine)
			curLine = sp.markerLine
			curStartNum = sp.startNum
		}
		tailItems := append([]ListItem(nil), b.Items[curStartIdx:]...)
		out = append(out, Block{
			Kind:        BlockList,
			Start:       curStartByte,
			End:         max(curStartByte, b.End),
			Line:        curLine,
			Ordered:     b.Ordered,
			StartNumber: curStartNum,
			Tight:       b.Tight,
			Items:       tailItems,
		})
	}
	return out
}

func findItemMarkerLine(dl docLines, prevLine, itemLine int, ordered bool) (int, bool) {
	markerLine := itemLine
	indent, ok := TopLevelListMarker(dl.text(markerLine), ordered)
	for markerLine > prevLine && !ok {
		markerLine--
		indent, ok = TopLevelListMarker(dl.text(markerLine), ordered)
	}
	if !ok || markerLine <= prevLine {
		return 0, false
	}
	for indent > 0 && markerLine > prevLine+1 {
		above := markerLine - 1
		if dl.isBlank(above) && above > prevLine+1 {
			above--
		}
		if outer, ok := TopLevelListMarker(dl.text(above), ordered); ok && outer < indent {
			markerLine = above
			indent = outer
		} else {
			break
		}
	}
	return markerLine, true
}

func makeBlankBlock(start, end, line int) Block {
	var sm SourceMap
	sm.Push(0, 0, 0)
	return Block{
		Kind:  BlockBlankLine,
		Start: start,
		End:   end,
		Line:  line,
		Inline: Inline{
			Map: sm,
		},
	}
}
