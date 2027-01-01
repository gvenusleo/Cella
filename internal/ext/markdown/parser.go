package markdown

import (
	"cmp"
	"encoding/binary"
	"hash/fnv"
	"slices"
	"strings"
	"unicode/utf8"

	"cella/internal/core/text"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	// baseExtensions 启用首版规范所需的全部无 GUI Markdown 语法扩展（docs/modules/01-markdown-editor.md §3.1）。
	baseExtensions = parser.GFM | parser.ExtFootnotes | parser.ExtAlerts | parser.ExtMath | parser.ExtDollarMath
	maxFenceLine   = 256
)

type frontmatterSpec struct {
	valid        bool
	closingStart int  // 闭合行 `---` 或 `...` 的起始字节偏移
	closingDots  bool // 闭合行是否为 `...`
	end          int  // 闭合行末尾（不含 \n）
	bodyStart    int  // 元数据正文起始字节偏移
	bodyEnd      int  // 元数据正文结束字节偏移
}

// Engine 持有单份文档的增量解析器实例，负责在主线程或独立后台快照任务中产出不可变 Document。
// Engine 本身非并发安全；后台解析应创建独立 Engine 实例。
type Engine struct {
	pdoc    *parser.Document
	fm      frontmatterSpec
	lastRev uint64
}

// NewEngine 创建空的 Markdown 增量解析引擎。
func NewEngine() *Engine {
	return &Engine{}
}

// Parse 对完整文本快照执行全量解析并返回不可变 Document。
func (e *Engine) Parse(snap *text.Snapshot) *Document {
	if snap == nil {
		return &Document{}
	}
	return e.rebuild(snap.Text, snap.Revision)
}

// ApplyEdit 在上一次解析结果基础上应用增量事务；若可能影响 Frontmatter 边界则自动重建。
func (e *Engine) ApplyEdit(snap *text.Snapshot, tx text.Transaction) *Document {
	if snap == nil {
		return &Document{}
	}
	if e.pdoc == nil || len(tx.Changes) == 0 {
		return e.rebuild(snap.Text, snap.Revision)
	}

	newFM := scanFrontmatter(snap.Text)
	if newFM.valid != e.fm.valid || newFM.closingDots != e.fm.closingDots ||
		(e.fm.valid && touchesFrontmatter(tx.Changes, e.fm.end)) ||
		(newFM.valid && touchesFrontmatter(tx.Changes, newFM.end)) {
		return e.rebuild(snap.Text, snap.Revision)
	}

	// 校验旧文档长度与事务前置状态匹配；不匹配时安全回退全量重建。
	delta := 0
	for _, ch := range tx.Changes {
		delta += len(ch.Insert) - (ch.End - ch.Start)
	}
	if e.pdoc.Len()+delta != len(snap.Text) {
		return e.rebuild(snap.Text, snap.Revision)
	}

	// 按旧快照区间从后向前应用增量编辑，保持前面区间坐标稳定。
	for i := len(tx.Changes) - 1; i >= 0; i-- {
		ch := tx.Changes[i]
		if ch.Start < 0 || ch.End < ch.Start || ch.End > e.pdoc.Len() {
			return e.rebuild(snap.Text, snap.Revision)
		}
		e.pdoc.Edit(ch.Start, ch.End, ch.Insert)
	}

	// 同步 Frontmatter 闭合行补丁后仍应与真实快照等长；若意外偏离则立刻重建兜底。
	e.fm = newFM
	e.lastRev = snap.Revision
	return buildDocument(e.pdoc, snap.Text, snap.Revision, e.fm)
}

func (e *Engine) rebuild(src string, rev uint64) *Document {
	fm := scanFrontmatter(src)
	extFlags := baseExtensions
	parseInput := src
	if fm.valid {
		extFlags |= parser.ExtFrontmatter
		if fm.closingDots {
			parseInput = patchDotsFrontmatter(src, fm.closingStart)
		}
	}
	pdoc := parser.New(extFlags)
	pdoc.Set(parseInput)

	e.pdoc = pdoc
	e.fm = fm
	e.lastRev = rev
	return buildDocument(pdoc, src, rev, fm)
}

func touchesFrontmatter(changes []text.Change, fmEnd int) bool {
	limit := fmEnd + 4
	for _, ch := range changes {
		if ch.Start <= limit {
			return true
		}
	}
	return false
}

// scanFrontmatter 严格按文档 §3.1 判定文首 YAML Frontmatter：
// 仅接受从字节 0 开始（显式排除 UTF-8 BOM）的独立 `---` 行（<=256 字节），
// 并匹配首个合法的 `---` 或 `...` 闭合行。
func scanFrontmatter(src string) frontmatterSpec {
	if len(src) < 3 || src[0] != '-' {
		return frontmatterSpec{}
	}
	nl := strings.IndexByte(src, '\n')
	if nl < 0 || nl > maxFenceLine {
		return frontmatterSpec{}
	}
	if !isExactFence(src[:nl], "---") {
		return frontmatterSpec{}
	}

	pos := nl + 1
	bodyStart := pos
	for pos < len(src) {
		end := len(src)
		next := len(src)
		if rel := strings.IndexByte(src[pos:], '\n'); rel >= 0 {
			end = pos + rel
			next = end + 1
		}
		line := src[pos:end]
		if len(line) <= maxFenceLine {
			if isExactFence(line, "---") {
				return frontmatterSpec{
					valid:        true,
					closingStart: pos,
					closingDots:  false,
					end:          end,
					bodyStart:    bodyStart,
					bodyEnd:      pos,
				}
			}
			if isExactFence(line, "...") {
				return frontmatterSpec{
					valid:        true,
					closingStart: pos,
					closingDots:  true,
					end:          end,
					bodyStart:    bodyStart,
					bodyEnd:      pos,
				}
			}
		}
		pos = next
	}
	return frontmatterSpec{}
}

func isExactFence(line, marker string) bool {
	if !strings.HasPrefix(line, marker) {
		return false
	}
	for i := len(marker); i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return false
		}
	}
	return true
}

func patchDotsFrontmatter(src string, closingStart int) string {
	b := []byte(src)
	b[closingStart] = '-'
	b[closingStart+1] = '-'
	b[closingStart+2] = '-'
	return string(b)
}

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

// buildDocument 从 parser.Document 与真实源码 src 构造完全不可变、行边界规范化的 Document 快照。
func buildDocument(pdoc *parser.Document, src string, rev uint64, fm frontmatterSpec) *Document {
	lineStarts := computeLineStarts(src)
	linkDefs, defSpans := extractLinkDefs(src, fm)

	var rawBlocks []Block
	if pdoc != nil && pdoc.Block(0) != nil {
		for idx := range pdoc.Children(0) {
			b, ok := convertBlock(pdoc, idx, src, lineStarts, fm, 0)
			if !ok {
				continue
			}
			rawBlocks = append(rawBlocks, b)
		}
	}

	// 将跨空行的 <details>...</details> 合并为结构化折叠块。
	rawBlocks = pairDetailsBlocks(rawBlocks, src, 0)

	// 补回被 parser 吞掉的纯引用链接定义块。
	for _, ds := range defSpans {
		if !isCoveredByBlocks(rawBlocks, ds.start, ds.end) {
			rawBlocks = append(rawBlocks, makeLinkDefBlock(src, ds.start, ds.end, lineStarts))
		}
	}
	slices.SortFunc(rawBlocks, func(a, b Block) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}
		return cmp.Compare(a.End, b.End)
	})

	// 保留文首空行与块间多余空行（第 2 个及以上连续空行），对齐 Winc blank.rs。
	blocks := insertBlankLineBlocks(rawBlocks, src, lineStarts)

	doc := &Document{
		Revision:    rev,
		Len:         len(src),
		Blocks:      blocks,
		BlockHashes: make([]uint64, len(blocks)),
		Ranges:      make([]text.ByteRange, len(blocks)),
		Lines:       make([]int, len(blocks)),
		LinkDefs:    linkDefs,
	}

	for i := range blocks {
		b := &doc.Blocks[i]
		doc.Ranges[i] = text.ByteRange{Start: b.Start, End: b.End}
		doc.Lines[i] = b.Line
		doc.BlockHashes[i] = hashBlock(b, src)
		collectLeaves(b, i, src, &doc.Leaves)
	}

	// 保障 Leaves 严格升序且互不重叠。
	doc.Leaves = normalizeLeaves(doc.Leaves, len(src))
	return doc
}

func computeLineStarts(src string) []int {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func lineOfOffset(lineStarts []int, off int) int {
	if len(lineStarts) == 0 {
		return 0
	}
	idx, ok := slices.BinarySearch(lineStarts, off)
	if ok {
		return idx
	}
	return max(0, idx-1)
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

func convertBlock(pdoc *parser.Document, idx int, src string, lineStarts []int, fm frontmatterSpec, depth int) (Block, bool) {
	pb := pdoc.Block(idx)
	if pb == nil {
		return Block{}, false
	}

	start, end := normalizeBlockSpan(pb, src, fm)
	line := lineOfOffset(lineStarts, start)

	switch pb.Kind {
	case parser.Frontmatter:
		body := ""
		bodyStart := start
		if fm.valid && fm.bodyStart <= fm.bodyEnd && fm.bodyEnd <= len(src) {
			body = src[fm.bodyStart:fm.bodyEnd]
			bodyStart = fm.bodyStart
		}
		return Block{
			Kind:            BlockFrontmatter,
			Start:           start,
			End:             end,
			Line:            line,
			Lang:            "yaml",
			FrontmatterBody: body,
			FrontProps:      parseFrontmatterProps(body, bodyStart),
			CodeLines:       splitLineSpans(src, start, end, true),
		}, true

	case parser.Paragraph:
		// ExtAlerts 对独立 [!NOTE] 首行会遗留 0 行空 Paragraph，过滤之避免出现空幽灵段。
		if pdoc.LineCount(idx) == 0 && len(pdoc.Inlines(idx)) == 0 {
			return Block{}, false
		}
		inl := buildInline(pdoc.Inlines(idx), src, start, end, false)
		return Block{
			Kind:   BlockParagraph,
			Start:  start,
			End:    end,
			Line:   line,
			Inline: inl,
		}, true

	case parser.Heading:
		// 对齐 Winc bare_marks(b'#')：仅含 `#`..`######` 且后无空白的空标题退回普通段落，
		// 直至键入空格（`# `）才即时转为标题。
		if isBareHashesLine(src[start:end]) {
			return makeLiteralParagraphBlock(src, start, end, line), true
		}
		inl := buildInline(pdoc.Inlines(idx), src, start, end, false)
		return Block{
			Kind:   BlockHeading,
			Start:  start,
			End:    end,
			Line:   line,
			Level:  clampInt(pb.Level, 1, 6),
			Inline: inl,
		}, true

	case parser.CodeBlock:
		lines := splitLineSpans(src, start, end, pb.Fenced)
		var codeText strings.Builder
		for _, ls := range lines {
			if pb.Fenced && ls.IsFence {
				continue
			}
			if codeText.Len() > 0 {
				codeText.WriteByte('\n')
			}
			codeText.WriteString(src[ls.ContentOff:ls.End])
		}
		return Block{
			Kind:      BlockCode,
			Start:     start,
			End:       end,
			Line:      line,
			Lang:      pb.Language(),
			Fenced:    pb.Fenced,
			CodeText:  codeText.String(),
			CodeLines: lines,
		}, true

	case parser.MathBlock:
		lines := splitLineSpans(src, start, end, true)
		return Block{
			Kind:      BlockMath,
			Start:     start,
			End:       end,
			Line:      line,
			Lang:      "latex",
			CodeText:  strings.TrimRight(pdoc.Lines(idx), "\n"),
			CodeLines: lines,
		}, true

	case parser.HTMLBlock:
		lines := splitLineSpans(src, start, end, false)
		return Block{
			Kind:      BlockHTML,
			Start:     start,
			End:       end,
			Line:      line,
			Lang:      "html",
			CodeText:  src[start:end],
			CodeLines: lines,
		}, true

	case parser.ThematicBreak:
		return Block{
			Kind:  BlockRule,
			Start: start,
			End:   end,
			Line:  line,
		}, true

	case parser.Quote:
		var children []Block
		for cidx := range pdoc.Children(idx) {
			if depth+1 >= maxNesting {
				// 超过最大嵌套深度时扁平落入当前容器，防止深层栈溢出。
				flattenChildren(pdoc, cidx, src, lineStarts, fm, &children)
				continue
			}
			if cb, ok := convertBlock(pdoc, cidx, src, lineStarts, fm, depth+1); ok {
				children = append(children, cb)
			}
		}
		if len(children) == 0 && pb.Alert == parser.NoAlert {
			rawLine := safeSlice(src, start, end)
			// 对齐 Winc bare_marks(b'>')：裸 `>`（无后续空格）显示为普通段落；
			// 带空格的 `> ` 保留引用竖条并放入可落点锚点段落（追加空格则保留空白段落让光标前进）。
			if isBareQuoteLine(rawLine) {
				return makeLiteralParagraphBlock(src, start, end, line), true
			}
			p := ParseLinePrefix(rawLine)
			contentStart := clampInt(start+len(p.Quote), start, end)
			children = []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, end, line)}
		}
		for _, ch := range children {
			end = max(end, ch.End)
		}
		return Block{
			Kind:     BlockQuote,
			Start:    start,
			End:      end,
			Line:     line,
			Alert:    convertAlert(pb.Alert),
			Children: children,
		}, true

	case parser.List:
		var items []ListItem
		for cidx := range pdoc.Children(idx) {
			itemBlock := pdoc.Block(cidx)
			if itemBlock == nil || itemBlock.Kind != parser.Item {
				continue
			}
			itStart, itEnd := normalizeBlockSpan(itemBlock, src, fm)
			firstLineStart, firstLineEnd := lineBoundsAt(src, itStart)
			firstLineEnd = min(firstLineEnd, itEnd)
			rawFirstLine := safeSlice(src, itStart, firstLineEnd)
			prefix := ParseLinePrefix(rawFirstLine)
			// 嵌套子项的 itemBlock.Start 指向记号字符而非行首，比较子缩进时需取整行前缀。
			parentLinePrefix := ParseLinePrefix(safeSlice(src, firstLineStart, firstLineEnd))

			var taskPtr *bool
			taskSrc := -1
			if itemBlock.Task != parser.NoTask {
				checked := itemBlock.Task == parser.Checked
				taskPtr = &checked
				taskSrc = findTaskBracket(src, itStart, firstLineEnd)
			}

			var subBlocks []Block
			for gidx := range pdoc.Children(cidx) {
				if depth+1 >= maxNesting {
					flattenChildren(pdoc, gidx, src, lineStarts, fm, &subBlocks)
					continue
				}
				if sb, ok := convertBlock(pdoc, gidx, src, lineStarts, fm, depth+1); ok {
					subBlocks = append(subBlocks, sb)
				}
			}

			// 1. 对齐 Winc bare_task()：mygo/ui/markdown/parser 严格遵循 GFM 要求任务框后必须有非空正文，
			//    导致刚键入的 `- [ ]` / `- [ ] ` 被降级为普通段落；此处识别并还原为任务项与空锚点。
			if taskPtr == nil && prefix.Marker != nil && prefix.Marker.Task &&
				strings.TrimSpace(prefix.Rest) == "" &&
				len(subBlocks) <= 1 && (len(subBlocks) == 0 || (subBlocks[0].Kind == BlockParagraph && !strings.ContainsRune(safeSlice(src, subBlocks[0].Start, subBlocks[0].End), '\n'))) {
				checked := prefix.Marker.Checked
				taskPtr = &checked
				taskSrc = itStart + prefix.TaskOffset()
				contentStart := clampInt(itStart+prefix.ContentOffset(), itStart, firstLineEnd)
				subBlocks = []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, firstLineEnd, lineOfOffset(lineStarts, itStart))}
			}

			// 2. 对齐 Winc empty_sublist() 并补全 CommonMark §5.2 禁止空列表项打断段落的场景：
			//    (a) `- 测试\n  - ` / `- 测试\n  -` 会被误判为 Setext H2；
			//    (b) `1. 测试\n   1. ` / `* 测试\n  * ` / `+ 测试\n  + ` 会被并入父段落末尾。
			//    逐块还原为「父段 + 嵌套子列表」，并在紧邻同类型子列表时合并为同一紧凑列表。
			subBlocks = rescueItemEmptySublists(subBlocks, parentLinePrefix, src, lineStarts)

			// 3. 对齐 Winc empty_item()：区分裸记号（`-` / `1.`，无后续空格 -> Bare=true 原样贴左渲染）
			//    与有效空项（`- ` / `1. ` / `-   ` -> Bare=false 绘制圆点/序号，放入空锚点或空白段落）。
			bare := false
			if len(subBlocks) == 0 {
				if taskPtr == nil && prefix.Marker == nil {
					bare = true
					trimStart := itStart + len(prefix.Quote) + len(prefix.Indent)
					trimStart = clampInt(trimStart, itStart, firstLineEnd)
					subBlocks = []Block{makeLiteralParagraphBlock(src, trimStart, firstLineEnd, lineOfOffset(lineStarts, itStart))}
				} else {
					contentStart := clampInt(itStart+prefix.ContentOffset(), itStart, firstLineEnd)
					subBlocks = []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, firstLineEnd, lineOfOffset(lineStarts, itStart))}
				}
			}

			for _, sb := range subBlocks {
				itEnd = max(itEnd, sb.End)
			}
			items = append(items, ListItem{
				Start:      itStart,
				End:        itEnd,
				Task:       taskPtr,
				TaskSource: taskSrc,
				Bare:       bare,
				Blocks:     subBlocks,
			})
		}
		for _, it := range items {
			end = max(end, it.End)
		}
		return Block{
			Kind:        BlockList,
			Start:       start,
			End:         end,
			Line:        line,
			Ordered:     pb.Ordered,
			StartNumber: max(1, pb.Number),
			Tight:       pb.Tight,
			Items:       items,
		}, true

	case parser.Table:
		aligns := make([]Align, len(pb.Align))
		for i, a := range pb.Align {
			aligns[i] = convertAlign(a)
		}
		var rows []TableRow
		for ridx := range pdoc.Children(idx) {
			rb := pdoc.Block(ridx)
			if rb == nil || rb.Kind != parser.TableRow {
				continue
			}
			rStart, rEnd := normalizeBlockSpan(rb, src, fm)
			var cells []Inline
			for cidx := range pdoc.Children(ridx) {
				cb := pdoc.Block(cidx)
				if cb == nil || cb.Kind != parser.TableCell {
					continue
				}
				cStart := clampInt(cb.Start, 0, len(src))
				cEnd := clampInt(cb.End, cStart, len(src))
				cells = append(cells, buildInline(pdoc.Inlines(cidx), src, cStart, cEnd, true))
			}
			rows = append(rows, TableRow{
				Start:  rStart,
				End:    rEnd,
				Header: rb.Header,
				Cells:  cells,
			})
		}
		for _, r := range rows {
			end = max(end, r.End)
		}
		return Block{
			Kind:   BlockTable,
			Start:  start,
			End:    end,
			Line:   line,
			Aligns: aligns,
			Rows:   rows,
		}, true

	case parser.FootnoteDefinition:
		var children []Block
		for cidx := range pdoc.Children(idx) {
			if cb, ok := convertBlock(pdoc, cidx, src, lineStarts, fm, min(depth+1, maxNesting-1)); ok {
				children = append(children, cb)
			}
		}
		for _, ch := range children {
			end = max(end, ch.End)
		}
		return Block{
			Kind:     BlockFootnote,
			Start:    start,
			End:      end,
			Line:     line,
			Label:    pb.Label(),
			Children: children,
		}, true

	default:
		return Block{}, false
	}
}

func flattenChildren(pdoc *parser.Document, idx int, src string, lineStarts []int, fm frontmatterSpec, out *[]Block) {
	pb := pdoc.Block(idx)
	if pb == nil {
		return
	}
	if pb.Kind == parser.Quote || pb.Kind == parser.List || pb.Kind == parser.Item {
		for cidx := range pdoc.Children(idx) {
			flattenChildren(pdoc, cidx, src, lineStarts, fm, out)
		}
		return
	}
	if b, ok := convertBlock(pdoc, idx, src, lineStarts, fm, maxNesting); ok {
		*out = append(*out, b)
	}
}

// normalizeBlockSpan 将 parser.Block.Start..End 修正为完整源码行区间，
// 补齐 Setext 标题下划线、ATX 闭合 ###、表格行末 |、空引用及缩进代码块前导空格。
func normalizeBlockSpan(pb *parser.Block, src string, fm frontmatterSpec) (int, int) {
	if pb.Kind == parser.Frontmatter && fm.valid {
		return 0, fm.end
	}
	start := clampInt(pb.Start, 0, len(src))
	end := clampInt(pb.End, start, len(src))

	// 拉回所在行首（涵盖缩进代码块前导 4 空格、空引用 `>` 等）。
	lineStart, lineEnd := lineBoundsAt(src, start)
	if pb.Kind == parser.CodeBlock && !pb.Fenced {
		start = lineStart
	}
	if pb.Kind == parser.Quote && start == end {
		start = lineStart
		end = lineEnd
	}
	if end > start {
		// 延伸至末行行尾（修复 ATX 标题闭合 ` ###`、表格尾 `|` 等截断）。
		probe := end
		if probe > start && src[probe-1] == '\n' {
			probe--
		}
		_, tailLineEnd := lineBoundsAt(src, probe)
		if tailLineEnd > end {
			end = tailLineEnd
		}
	} else {
		end = lineEnd
	}

	// Setext 标题的 parser.Block.End 在 finalize 被截断到标题文本末尾，此处补齐紧随的 === / --- 行。
	if pb.Kind == parser.Heading && pb.Level <= 2 && !isATXHeadingStart(src[start:min(lineEnd, len(src))]) {
		if end < len(src) && src[end] == '\n' {
			nextStart := end + 1
			_, nextEnd := lineBoundsAt(src, nextStart)
			if isSetextUnderlineForLevel(src[nextStart:nextEnd], pb.Level) {
				end = nextEnd
			}
		}
	}

	return start, end
}

func isATXHeadingStart(s string) bool {
	trimmed := strings.TrimLeft(s, " ")
	hashes := 0
	for hashes < len(trimmed) && hashes < 7 && trimmed[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes > 6 {
		return false
	}
	return hashes == len(trimmed) || trimmed[hashes] == ' ' || trimmed[hashes] == '\t'
}

func isSetextUnderlineForLevel(line string, level int) bool {
	// 剥离引用前缀（如 `> ---`、`> > ===`），使引用块内的 Setext 标题也能准确延伸至下划线行尾。
	rest := line
	for {
		trimmed := strings.TrimLeft(rest, " ")
		if len(rest)-len(trimmed) > 3 || len(trimmed) == 0 || trimmed[0] != '>' {
			break
		}
		rest = trimmed[1:]
		if len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
			rest = rest[1:]
		}
	}
	trimmed := strings.TrimSpace(rest)
	if len(trimmed) == 0 {
		return false
	}
	want := byte('-')
	if level == 1 {
		want = '='
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != want {
			return false
		}
	}
	return true
}

func splitLineSpans(src string, start, end int, fenced bool) []LineSpan {
	var lines []LineSpan
	pos := start
	for pos <= end && pos <= len(src) {
		le := end
		if rel := strings.IndexByte(src[pos:end], '\n'); rel >= 0 {
			le = pos + rel
		}
		lineEnd := le
		if le < len(src) && src[le] == '\n' {
			lineEnd = le + 1
		}
		contentOff := pos
		if !fenced {
			// 缩进代码块剥离最多 4 个前导空格或 1 个制表符。
			spaces := 0
			for contentOff < le && spaces < 4 {
				if src[contentOff] == ' ' {
					contentOff++
					spaces++
				} else if src[contentOff] == '\t' {
					contentOff++
					break
				} else {
					break
				}
			}
		}
		lines = append(lines, LineSpan{
			Start:      pos,
			End:        le,
			LineEnd:    lineEnd,
			ContentOff: contentOff,
		})
		if le >= end {
			break
		}
		pos = le + 1
	}

	if fenced && len(lines) > 0 {
		first := strings.TrimLeft(src[lines[0].Start:lines[0].End], " ")
		if fc, fn, ok := parseOpeningFenceLine(first); ok {
			lines[0].IsFence = true
			if len(lines) > 1 {
				last := strings.TrimLeft(src[lines[len(lines)-1].Start:lines[len(lines)-1].End], " ")
				if isClosingFenceLine(last, fc, fn) {
					lines[len(lines)-1].IsFence = true
				}
			}
		} else if strings.HasPrefix(first, "$$") || strings.HasPrefix(first, `\[`) || strings.HasPrefix(first, "---") {
			lines[0].IsFence = true
			if len(lines) > 1 {
				last := strings.TrimSpace(src[lines[len(lines)-1].Start:lines[len(lines)-1].End])
				if last == "$$" || last == `\]` || last == "---" || last == "..." {
					lines[len(lines)-1].IsFence = true
				}
			}
		}
	}
	return lines
}

func findTaskBracket(src string, start, end int) int {
	sub := src[start:end]
	if nl := strings.IndexByte(sub, '\n'); nl >= 0 {
		sub = sub[:nl]
	}
	for i := 0; i+2 < len(sub); i++ {
		if sub[i] == '[' && sub[i+2] == ']' && (sub[i+1] == ' ' || sub[i+1] == 'x' || sub[i+1] == 'X') {
			return start + i
		}
	}
	return -1
}

func convertAlert(a parser.Alert) AlertKind {
	switch a {
	case parser.AlertNote:
		return AlertNote
	case parser.AlertTip:
		return AlertTip
	case parser.AlertImportant:
		return AlertImportant
	case parser.AlertWarning:
		return AlertWarning
	case parser.AlertCaution:
		return AlertCaution
	default:
		return AlertNone
	}
}

func convertAlign(a parser.Align) Align {
	switch a {
	case parser.AlignLeft:
		return AlignLeft
	case parser.AlignCenter:
		return AlignCenter
	case parser.AlignRight:
		return AlignRight
	default:
		return AlignNone
	}
}

func isCoveredByBlocks(blocks []Block, start, end int) bool {
	for _, b := range blocks {
		if start >= b.Start && end <= b.End {
			return true
		}
	}
	return false
}

func makeLinkDefBlock(src string, start, end int, lineStarts []int) Block {
	raw := src[start:end]
	var sm SourceMap
	sm.Push(0, 0, uint32(len(raw)))
	return Block{
		Kind:  BlockLinkDef,
		Start: start,
		End:   end,
		Line:  lineOfOffset(lineStarts, start),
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

// parseFrontmatterProps 解析文档顶部简单 YAML Frontmatter 属性，支持标量、行内数组 `[a, b]`
// 与单层多行列表（`- item`）；遇嵌套映射或块标量（`|`/`>`）时返回 nil，由视图回退为 YAML 代码卡片。
func parseFrontmatterProps(body string, bodyStart int) []FrontmatterProp {
	var props []FrontmatterProp
	acceptListItem := false

	pos := 0
	for pos <= len(body) {
		end := len(body)
		if rel := strings.IndexByte(body[pos:], '\n'); rel >= 0 {
			end = pos + rel
		}
		rawLine := strings.TrimRight(body[pos:end], "\r")
		lineStartAbs := bodyStart + pos
		lineEndAbs := bodyStart + pos + len(rawLine)
		trimmed := strings.TrimSpace(rawLine)

		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if end >= len(body) {
				break
			}
			pos = end + 1
			continue
		}

		// 单层 YAML 列表项（`- item` 或缩进 `  - item`），归属紧邻的前一个空值键。
		if strings.HasPrefix(trimmed, "-") && (len(trimmed) == 1 || trimmed[1] == ' ' || trimmed[1] == '\t') {
			if !acceptListItem || len(props) == 0 {
				return nil
			}
			itemText := strings.TrimSpace(trimmed[1:])
			// 若列表项自身包含嵌套键值或块标量则保守退回 YAML 卡片。
			if strings.HasPrefix(itemText, "{") || strings.HasPrefix(itemText, "[") || itemText == "|" || itemText == ">" {
				return nil
			}
			last := &props[len(props)-1]
			last.IsList = true
			if itemText != "" {
				last.Items = append(last.Items, unquoteYAMLString(itemText))
			}
			if end >= len(body) {
				break
			}
			pos = end + 1
			continue
		}

		// 非列表项的缩进行说明存在嵌套映射或折行块标量，回退 YAML 卡片。
		if rawLine[0] == ' ' || rawLine[0] == '\t' {
			return nil
		}

		key, val, ok := strings.Cut(rawLine, ":")
		if !ok {
			return nil
		}
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, " \t") {
			return nil
		}
		val = strings.TrimSpace(val)

		// YAML 块标量（| / >）或行内映射（{...}）退回 YAML 卡片，避免误解析。
		if val == "|" || val == ">" || val == "|-" || val == ">-" || val == "|+" || val == ">+" ||
			strings.HasPrefix(val, "{") {
			return nil
		}

		if val == "" {
			props = append(props, FrontmatterProp{
				Key:       key,
				LineStart: lineStartAbs,
				LineEnd:   lineEndAbs,
			})
			acceptListItem = true
		} else if len(val) >= 2 && val[0] == '[' && val[len(val)-1] == ']' && !strings.HasPrefix(val, "[[") {
			items, validList := parseYAMLInlineList(val[1 : len(val)-1])
			if !validList {
				return nil
			}
			props = append(props, FrontmatterProp{
				Key:       key,
				Items:     items,
				IsList:    true,
				LineStart: lineStartAbs,
				LineEnd:   lineEndAbs,
			})
			acceptListItem = false
		} else {
			props = append(props, FrontmatterProp{
				Key:       key,
				Value:     unquoteYAMLString(val),
				LineStart: lineStartAbs,
				LineEnd:   lineEndAbs,
			})
			acceptListItem = false
		}

		if end >= len(body) {
			break
		}
		pos = end + 1
	}
	if len(props) == 0 {
		return nil
	}
	return props
}

func unquoteYAMLString(v string) string {
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	return v
}

func parseYAMLInlineList(inner string) ([]string, bool) {
	if strings.TrimSpace(inner) == "" {
		return nil, true
	}
	var (
		items []string
		cur   strings.Builder
		quote byte
	)
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(inner) {
				i++
				cur.WriteByte(inner[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
			cur.WriteByte(ch)
		case '[', ']', '{', '}':
			return nil, false
		case ',':
			item := strings.TrimSpace(cur.String())
			if item != "" {
				items = append(items, unquoteYAMLString(item))
			}
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil, false
	}
	if tail := strings.TrimSpace(cur.String()); tail != "" {
		items = append(items, unquoteYAMLString(tail))
	}
	return items, true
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
func rescueItemEmptySublists(subBlocks []Block, parentLinePrefix LinePrefix, src string, lineStarts []int) []Block {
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
				rescued, ok = rescueSetextEmptySublist(sb, src, lineStarts)
			}
		case BlockParagraph:
			rescued, ok = rescueParagraphEmptySublist(sb, parentLinePrefix, src, lineStarts)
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
func rescueSetextEmptySublist(h Block, src string, lineStarts []int) ([]Block, bool) {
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

	subLine := lineOfOffset(lineStarts, dashLineStart)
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
func rescueParagraphEmptySublist(para Block, parentLinePrefix LinePrefix, src string, lineStarts []int) ([]Block, bool) {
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
	subLine := lineOfOffset(lineStarts, subLineStart)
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
func insertBlankLineBlocks(blocks []Block, src string, lineStarts []int) []Block {
	if len(src) == 0 {
		return blocks
	}
	dl := docLines{src: src, starts: lineStarts}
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

// ---- Inline 与基于原文切片的 Wiki 双链切分 ----

type inlineBuilder struct {
	src        string
	blockStart int
	blockEnd   int
	inTable    bool
	nextBoxID  uint32

	text     strings.Builder
	runs     []Run
	sm       SourceMap
	elements []SyntaxSpan
	firstSrc int
	hasSrc   bool
}

func buildInline(inlines []parser.Inline, src string, blockStart, blockEnd int, inTable bool) Inline {
	b := &inlineBuilder{
		src:        src,
		blockStart: blockStart,
		blockEnd:   blockEnd,
		inTable:    inTable,
		nextBoxID:  1,
	}
	b.walkRange(inlines, 0, len(inlines), 0, "", "", "", "")
	return Inline{
		Text:         b.text.String(),
		Runs:         b.runs,
		Map:          b.sm,
		SourceOffset: b.firstSrc,
		Elements:     b.elements,
	}
}

func (b *inlineBuilder) rel(abs int) int {
	return clampInt(abs-b.blockStart, 0, b.blockEnd-b.blockStart)
}

func (b *inlineBuilder) recordFirstSrc(rel int) {
	if !b.hasSrc {
		b.firstSrc = rel
		b.hasSrc = true
	}
}

func (b *inlineBuilder) appendRun(s string, st InlineStyle, dest, title, target, anchor string, box uint32, obj bool, alt string) {
	if len(s) == 0 {
		return
	}
	start := b.text.Len()
	b.text.WriteString(s)
	end := b.text.Len()
	b.runs = append(b.runs, Run{
		Start:   start,
		End:     end,
		Style:   st,
		Dest:    dest,
		Title:   title,
		Target:  target,
		Anchor:  anchor,
		Box:     box,
		Object:  obj,
		AltText: alt,
	})
}

func (b *inlineBuilder) walkRange(inlines []parser.Inline, from, to int, curStyle InlineStyle, dest, title, target, anchor string) {
	for i := from; i < to; {
		inl := inlines[i]
		next := inl.Next
		if next <= i {
			next = i + 1
		}
		if next > to {
			next = to
		}

		switch inl.Kind {
		case parser.Text:
			if curStyle&(StyleLink|StyleImage|StyleCode|StyleMath) == 0 {
				// CommonMark 解析器会在每个未闭合 `[` / `!` 处切分相邻 Text 节点，
				// 且同名引用定义或自动链接会把 `[[ref]]` 拆为 Text + Link + Text。
				// 合并连续的文本原文片段后再统一扫描 Wiki 双链，确保零漏识且转义准确。
				rawStart := inl.Start
				rawEnd := inl.End
				j := next
				for j < to {
					nxt := inlines[j]
					nxtEnd := nxt.Next
					if nxtEnd <= j {
						nxtEnd = j + 1
					}
					if nxtEnd > to {
						nxtEnd = to
					}
					if nxt.Kind == parser.Text && (nxt.Start == rawEnd || (nxt.Start == rawEnd+1 && rawEnd < len(b.src) && b.src[rawEnd] == '\\')) {
						rawEnd = nxt.End
						j = nxtEnd
						continue
					}
					if nxt.Kind == parser.Link && nxt.Start == rawEnd && b.isBracketedWikiLink(rawStart, nxt.Start, nxt.End) {
						rawEnd = nxt.End
						j = nxtEnd
						continue
					}
					break
				}
				b.emitRawRangeWithWiki(rawStart, rawEnd, curStyle, dest, title, target, anchor)
				i = j
				continue
			}
			b.emitTextSlice(inl.Start, inl.End, curStyle, dest, title, target, anchor)

		case parser.SoftBreak:
			rel := b.rel(inl.Start)
			b.recordFirstSrc(rel)
			tPos := uint32(b.text.Len())
			b.appendRun(" ", curStyle, dest, title, target, anchor, 0, false, "")
			b.sm.Push(tPos, uint32(rel), 0)

		case parser.LineBreak:
			rel := b.rel(inl.Start)
			b.recordFirstSrc(rel)
			tPos := uint32(b.text.Len())
			b.appendRun("\n", curStyle, dest, title, target, anchor, 0, false, "")
			b.sm.Push(tPos, uint32(rel), 0)

		case parser.Code:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleCode})
			boxID := b.nextBoxID
			b.nextBoxID++
			b.emitAlignedCode(inl.Text, inl.Start, inl.End, curStyle|StyleCode, boxID)

		case parser.Strong:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleStrong})
			b.walkRange(inlines, i+1, next, curStyle|StyleStrong, dest, title, target, anchor)

		case parser.Emphasis:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleEmphasis})
			b.walkRange(inlines, i+1, next, curStyle|StyleEmphasis, dest, title, target, anchor)

		case parser.Strikethrough:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleStrike})
			b.walkRange(inlines, i+1, next, curStyle|StyleStrike, dest, title, target, anchor)

		case parser.Link:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleLink, Dest: inl.Dest})
			b.walkRange(inlines, i+1, next, curStyle|StyleLink, inl.Dest, inl.Title, "", "")

		case parser.Image:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			alt := parser.PlainText(inlines[i+1 : next])
			b.elements = append(b.elements, SyntaxSpan{
				Start:   relStart,
				End:     relEnd,
				Style:   StyleImage,
				Image:   true,
				Dest:    inl.Dest,
				AltText: alt,
			})
			tPos := uint32(b.text.Len())
			b.appendRun(ImageObjectRune, curStyle|StyleImage, inl.Dest, inl.Title, "", "", 0, true, alt)
			b.sm.Push(tPos, uint32(relStart), 0)

		case parser.Math:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleMath})
			boxID := b.nextBoxID
			b.nextBoxID++
			b.emitAlignedCode(inl.Text, inl.Start, inl.End, curStyle|StyleMath, boxID)

		case parser.HTML:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			raw := inl.Text
			lower := strings.ToLower(strings.TrimSpace(raw))
			switch {
			case strings.HasPrefix(lower, "<!--"):
				// HTML 注释在所见即所得态隐藏，光标触碰时由 Reveal 显现。
				b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleHTML, Own: true})
			case lower == "<br>" || lower == "<br/>" || lower == "<br />":
				b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleHTML})
				tPos := uint32(b.text.Len())
				b.appendRun("\n", curStyle, dest, title, target, anchor, 0, false, "")
				b.sm.Push(tPos, uint32(relStart), 0)
			default:
				// 轻量行内标签与未识别 HTML 保留记录以便触碰显现。
				b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleHTML})
				b.emitRawSlice(inl.Start, inl.End, curStyle|StyleHTML, dest, title, target, anchor)
			}

		case parser.FootnoteRef:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleFootnoteRef, Own: true})
			badge := "[" + inl.Text + "]"
			tPos := uint32(b.text.Len())
			b.appendRun(badge, curStyle|StyleFootnoteRef|StyleSup, "", "", inl.Text, "", 0, false, "")
			b.sm.Push(tPos, uint32(relStart), 0)

		default:
			b.emitRawSlice(inl.Start, inl.End, curStyle, dest, title, target, anchor)
		}

		i = next
	}
}

// isBracketedWikiLink 识别因同名引用链接（[foo]: url）或 ExtAutolinks 被拆分为 Link 节点的 `[[...]]` / `![[...]]`。
func (b *inlineBuilder) isBracketedWikiLink(rawStart, linkStart, linkEnd int) bool {
	if linkStart < rawStart || linkEnd > b.blockEnd || linkStart >= linkEnd {
		return false
	}
	if strings.ContainsRune(b.src[linkStart:linkEnd], '\n') {
		return false
	}
	// 情形 1：同名引用定义使 `[[ref]]` 中间生成覆盖 `[ref]` 的 Link。
	if linkStart > rawStart && linkEnd < b.blockEnd &&
		b.src[linkStart-1] == '[' && b.src[linkStart] == '[' &&
		b.src[linkEnd-1] == ']' && b.src[linkEnd] == ']' &&
		!isEscapedBefore(b.src, linkStart-1) {
		return true
	}
	// 情形 2：自动链接使 `[[https://...]]` 中间生成覆盖 URL 的 Link。
	if linkStart >= rawStart+2 && linkEnd+2 <= b.blockEnd &&
		b.src[linkStart-2:linkStart] == "[[" && b.src[linkEnd:linkEnd+2] == "]]" &&
		!isEscapedBefore(b.src, linkStart-2) {
		return true
	}
	return false
}

// emitRawRangeWithWiki 直接扫描连续原文切片 b.src[absStart:absEnd]，识别未转义的 [[双链]] 与 ![[嵌入]]，
// 并精确保留块内原文字节偏移。
func (b *inlineBuilder) emitRawRangeWithWiki(absStart, absEnd int, curStyle InlineStyle, dest, title, target, anchor string) {
	raw := safeSlice(b.src, absStart, absEnd)
	if !strings.Contains(raw, "[[") {
		b.emitTextSlice(absStart, absEnd, curStyle, dest, title, target, anchor)
		return
	}

	pos := 0
	for pos < len(raw) {
		idx := strings.Index(raw[pos:], "[[")
		if idx < 0 {
			b.emitTextSlice(absStart+pos, absEnd, curStyle, dest, title, target, anchor)
			return
		}
		openPos := pos + idx
		embed := openPos > 0 && raw[openPos-1] == '!'
		tokenStart := openPos
		if embed {
			tokenStart = openPos - 1
		}
		// 若 `[[` 或 `![[` 前存在奇数个反斜杠转义（如 \[[foo]]），按普通文本处理。
		if isEscapedBefore(b.src, absStart+tokenStart) || (embed && isEscapedBefore(b.src, absStart+openPos)) {
			b.emitTextSlice(absStart+pos, absStart+openPos+2, curStyle, dest, title, target, anchor)
			pos = openPos + 2
			continue
		}

		// 查找匹配的未转义闭合 `]]`（不允许跨换行或嵌套 `[[`）。
		closePos := findWikiClose(raw, openPos+2)
		if closePos < 0 {
			b.emitTextSlice(absStart+pos, absStart+openPos+2, curStyle, dest, title, target, anchor)
			pos = openPos + 2
			continue
		}

		if tokenStart > pos {
			b.emitTextSlice(absStart+pos, absStart+tokenStart, curStyle, dest, title, target, anchor)
		}
		b.emitWikiToken(absStart+tokenStart, absStart+closePos+2, embed, curStyle)
		pos = closePos + 2
	}
}

func isEscapedBefore(s string, idx int) bool {
	slashes := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		slashes++
	}
	return slashes%2 == 1
}

func findWikiClose(s string, from int) int {
	for i := from; i+1 < len(s); i++ {
		if s[i] == '\n' {
			return -1
		}
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '[' && s[i+1] == '[' {
			return -1
		}
		if s[i] == ']' && s[i+1] == ']' {
			if i > from {
				return i
			}
			return -1
		}
	}
	return -1
}

func (b *inlineBuilder) emitWikiToken(absStart, absEnd int, embed bool, curStyle InlineStyle) {
	relStart, relEnd := b.rel(absStart), b.rel(absEnd)
	b.recordFirstSrc(relStart)

	innerStart := absStart + 2
	if embed {
		innerStart = absStart + 3
	}
	innerEnd := absEnd - 2
	inner := safeSlice(b.src, innerStart, innerEnd)

	// 切分 [[target#anchor|display]]；在表格单元格内兼容 `\|` 转义为分隔符。
	pipeIdx, pipeLen := findWikiPipe(inner, b.inTable)
	targetPart := inner
	displayPart := ""
	displayAbsStart := innerStart
	if pipeIdx >= 0 {
		targetPart = inner[:pipeIdx]
		displayPart = inner[pipeIdx+pipeLen:]
		displayAbsStart = innerStart + pipeIdx + pipeLen
	}
	targetPart = strings.TrimSpace(targetPart)
	target, anchor, _ := strings.Cut(targetPart, "#")
	target = strings.TrimSpace(target)
	anchor = strings.TrimSpace(anchor)

	st := curStyle | StyleWikiLink
	if embed {
		st = curStyle | StyleEmbed
	}
	b.elements = append(b.elements, SyntaxSpan{
		Start:   relStart,
		End:     relEnd,
		Style:   st,
		Dest:    target,
		Image:   embed && isImageTarget(target),
		Own:     false,
		AltText: displayPart,
	})

	if embed && isImageTarget(target) {
		tPos := uint32(b.text.Len())
		b.appendRun(ImageObjectRune, st|StyleImage, target, "", target, anchor, 0, true, displayPart)
		b.sm.Push(tPos, uint32(relStart), 0)
		return
	}

	if pipeIdx >= 0 && displayPart != "" {
		// 显示自定义别名并 1:1 映射回原文别名字节。
		tPos := uint32(b.text.Len())
		b.appendRun(displayPart, st, target, "", target, anchor, 0, false, "")
		b.sm.Push(tPos, uint32(b.rel(displayAbsStart)), uint32(len(displayPart)))
		return
	}

	// 无别名时显示 targetPart 原文，1:1 映射回原文偏移。
	tPos := uint32(b.text.Len())
	b.appendRun(targetPart, st, target, "", target, anchor, 0, false, "")
	trimOff := strings.Index(inner, targetPart)
	if trimOff < 0 {
		trimOff = 0
	}
	b.sm.Push(tPos, uint32(b.rel(innerStart+trimOff)), uint32(len(targetPart)))
}

func findWikiPipe(inner string, inTable bool) (int, int) {
	for i := 0; i < len(inner); i++ {
		if inTable && inner[i] == '\\' && i+1 < len(inner) && inner[i+1] == '|' {
			return i, 2
		}
		if inner[i] == '\\' && i+1 < len(inner) {
			i++
			continue
		}
		if inner[i] == '|' {
			return i, 1
		}
	}
	return -1, 0
}

func isImageTarget(target string) bool {
	lower := strings.ToLower(target)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// emitTextSlice 解析原文片段中的反斜杠转义、表格 \| 转义与 HTML 实体，同时保持字符级精确 SourceMap。
func (b *inlineBuilder) emitTextSlice(absStart, absEnd int, curStyle InlineStyle, dest, title, target, anchor string) {
	raw := safeSlice(b.src, absStart, absEnd)
	if len(raw) == 0 {
		return
	}
	b.recordFirstSrc(b.rel(absStart))

	var plain strings.Builder
	plain.Grow(len(raw))
	baseTextOff := b.text.Len()

	i := 0
	for i < len(raw) {
		ch := raw[i]
		// CommonMark 反斜杠转义 ASCII 标点（含表格内的 \|）。
		if ch == '\\' && i+1 < len(raw) && isASCIIPunct(raw[i+1]) {
			outOff := uint32(baseTextOff + plain.Len())
			plain.WriteByte(raw[i+1])
			b.sm.Push(outOff, uint32(b.rel(absStart+i+1)), 1)
			i += 2
			continue
		}
		// HTML 命名/数字实体解码。
		if ch == '&' {
			if n, decoded := parser.Entity(raw[i:]); n > 0 {
				outOff := uint32(baseTextOff + plain.Len())
				plain.WriteString(decoded)
				b.sm.Push(outOff, uint32(b.rel(absStart+i)), 0)
				i += n
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(raw[i:])
		if size <= 0 {
			size = 1
		}
		outOff := uint32(baseTextOff + plain.Len())
		plain.WriteString(raw[i : i+size])
		b.sm.Push(outOff, uint32(b.rel(absStart+i)), uint32(size))
		i += size
	}

	b.appendRun(plain.String(), curStyle, dest, title, target, anchor, 0, false, "")
}

func (b *inlineBuilder) emitRawSlice(absStart, absEnd int, curStyle InlineStyle, dest, title, target, anchor string) {
	raw := safeSlice(b.src, absStart, absEnd)
	if len(raw) == 0 {
		return
	}
	rel := b.rel(absStart)
	b.recordFirstSrc(rel)
	tPos := uint32(b.text.Len())
	b.appendRun(raw, curStyle, dest, title, target, anchor, 0, false, "")
	b.sm.Push(tPos, uint32(rel), uint32(len(raw)))
}

func (b *inlineBuilder) emitAlignedCode(code string, absStart, absEnd int, curStyle InlineStyle, boxID uint32) {
	if len(code) == 0 {
		return
	}
	tPos := uint32(b.text.Len())
	b.appendRun(code, curStyle, "", "", "", "", boxID, false, "")
	raw := safeSlice(b.src, absStart, absEnd)
	if idx := strings.Index(raw, code); idx >= 0 {
		b.sm.Push(tPos, uint32(b.rel(absStart+idx)), uint32(len(code)))
		return
	}
	// 行内代码跨换行被折叠为空格时，逐字节回退锚定到起点。
	b.sm.Push(tPos, uint32(b.rel(absStart)), 0)
}

func isASCIIPunct(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

func safeSlice(s string, start, end int) string {
	start = clampInt(start, 0, len(s))
	end = clampInt(end, start, len(s))
	return s[start:end]
}

// ---- Leaves 收集与内容哈希 ----

func collectLeaves(b *Block, topIdx int, src string, out *[]LeafRange) {
	switch b.Kind {
	case BlockParagraph:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: contentStartOfLine(src, b.Start, b.End),
			Kind:         LeafProse,
			BlockIndex:   topIdx,
		})
	case BlockHeading:
		// 对齐 Winc budget.rs：标题叶子起点包含 `# `（hidden == 0），左右方向键可逐字步进编辑标题级别。
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafProse,
			BlockIndex:   topIdx,
			HeadingLevel: b.Level,
		})
	case BlockCode:
		cs := b.Start
		if b.Fenced && len(b.CodeLines) > 1 && b.CodeLines[0].IsFence {
			cs = b.CodeLines[1].Start
		}
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: cs,
			Kind:         LeafCode,
			BlockIndex:   topIdx,
		})
	case BlockMath:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafMath,
			BlockIndex:   topIdx,
		})
	case BlockHTML:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafHTML,
			BlockIndex:   topIdx,
		})
	case BlockRule:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafRule,
			BlockIndex:   topIdx,
		})
	case BlockFrontmatter:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafFrontmatter,
			BlockIndex:   topIdx,
		})
	case BlockTable:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafTable,
			BlockIndex:   topIdx,
		})
	case BlockBlankLine:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafBlankLine,
			BlockIndex:   topIdx,
		})
	case BlockLinkDef:
		*out = append(*out, LeafRange{
			Start:        b.Start,
			End:          b.End,
			ContentStart: b.Start,
			Kind:         LeafLinkDef,
			BlockIndex:   topIdx,
		})
	case BlockQuote, BlockFootnote, BlockDetails:
		if len(b.Children) == 0 {
			// 空引用（> ）插入零长可编辑叶子锚点，确保光标可见。
			*out = append(*out, LeafRange{
				Start:        b.Start,
				End:          b.End,
				ContentStart: contentStartOfLine(src, b.Start, b.End),
				Kind:         LeafProse,
				BlockIndex:   topIdx,
				Bare:         true,
			})
			return
		}
		for i := range b.Children {
			collectLeaves(&b.Children[i], topIdx, src, out)
		}
	case BlockList:
		for i := range b.Items {
			it := &b.Items[i]
			if len(it.Blocks) == 0 {
				*out = append(*out, LeafRange{
					Start:        it.Start,
					End:          it.End,
					ContentStart: listItemContentStart(src, it.Start, it.End),
					Kind:         LeafProse,
					BlockIndex:   topIdx,
					Bare:         true,
				})
				continue
			}
			for j := range it.Blocks {
				collectLeaves(&it.Blocks[j], topIdx, src, out)
			}
		}
	}
}

func contentStartOfLine(src string, start, end int) int {
	pos := clampInt(start, 0, len(src))
	limit := clampInt(end, pos, len(src))
	for pos < limit {
		if src[pos] == ' ' || src[pos] == '\t' {
			pos++
			continue
		}
		if src[pos] == '>' {
			pos++
			if pos < limit && src[pos] == ' ' {
				pos++
			}
			continue
		}
		break
	}
	return pos
}

func listItemContentStart(src string, start, end int) int {
	pos := contentStartOfLine(src, start, end)
	limit := clampInt(end, pos, len(src))
	if pos >= limit {
		return pos
	}
	// 无序列表标记 - / * / +
	if (src[pos] == '-' || src[pos] == '*' || src[pos] == '+') && pos+1 < limit && (src[pos+1] == ' ' || src[pos+1] == '\t') {
		pos += 2
	} else if src[pos] >= '0' && src[pos] <= '9' {
		p := pos
		for p < limit && src[p] >= '0' && src[p] <= '9' {
			p++
		}
		if p < limit && (src[p] == '.' || src[p] == ')') && p+1 < limit && (src[p+1] == ' ' || src[p+1] == '\t') {
			pos = p + 2
		}
	}
	// 可选任务复选框 `[ ] ` / `[x] `
	if pos+3 <= limit && src[pos] == '[' && (src[pos+1] == ' ' || src[pos+1] == 'x' || src[pos+1] == 'X') && src[pos+2] == ']' {
		pos += 3
		if pos < limit && (src[pos] == ' ' || src[pos] == '\t') {
			pos++
		}
	}
	return pos
}

func normalizeLeaves(leaves []LeafRange, docLen int) []LeafRange {
	if len(leaves) == 0 {
		return nil
	}
	slices.SortFunc(leaves, func(a, b LeafRange) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}
		return cmp.Compare(a.End, b.End)
	})
	out := make([]LeafRange, 0, len(leaves))
	for _, lf := range leaves {
		lf.Start = clampInt(lf.Start, 0, docLen)
		lf.End = clampInt(lf.End, lf.Start, docLen)
		lf.ContentStart = clampInt(lf.ContentStart, lf.Start, lf.End)
		if len(out) > 0 && lf.Start < out[len(out)-1].End {
			continue
		}
		out = append(out, lf)
	}
	return out
}

func hashBlock(b *Block, src string) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	buf[0] = byte(b.Kind)
	buf[1] = byte(b.Level)
	buf[2] = byte(b.Alert)
	if b.Fenced {
		buf[3] = 1
	}
	if b.Ordered {
		buf[4] = 1
	}
	if b.Tight {
		buf[5] = 1
	}
	_, _ = h.Write(buf[:6])
	binary.LittleEndian.PutUint64(buf[:], uint64(b.StartNumber))
	_, _ = h.Write(buf[:])
	_, _ = h.Write([]byte(b.Lang))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(b.Label))
	_, _ = h.Write([]byte{0})
	// 仅对块原文切片求哈希，不包含绝对位置，保证后续未改动块在上方编辑后持续命中排版缓存。
	_, _ = h.Write([]byte(safeSlice(src, b.Start, b.End)))
	return h.Sum64()
}

// parseSingleLeafText 供 reveal.go 同步解析单个活动正文叶子块，复用同一解析器配置。
func parseSingleLeafText(leafSrc, linkDefs string) (Block, bool) {
	input := leafSrc
	if linkDefs != "" {
		input = leafSrc + "\n\n" + linkDefs
	}
	pdoc := parser.New(baseExtensions)
	pdoc.Set(input)
	if pdoc.Block(0) == nil {
		return Block{}, false
	}
	lineStarts := computeLineStarts(leafSrc)
	for idx := range pdoc.Children(0) {
		pb := pdoc.Block(idx)
		if pb == nil || pb.Start >= len(leafSrc) {
			break
		}
		b, ok := convertBlock(pdoc, idx, leafSrc, lineStarts, frontmatterSpec{}, 0)
		if ok {
			return b, true
		}
	}
	return Block{}, false
}
