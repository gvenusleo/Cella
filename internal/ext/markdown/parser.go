package markdown

import (
	"cmp"
	"encoding/binary"
	"hash/fnv"
	"slices"
	"strings"

	"cella/internal/core/text"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	// baseExtensions 启用首版规范所需的全部无 GUI Markdown 语法扩展（docs/modules/01-markdown-editor.md §3.1）。
	baseExtensions = parser.GFM | parser.ExtFootnotes | parser.ExtAlerts | parser.ExtMath | parser.ExtDollarMath
	maxFenceLine   = 256
)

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

// buildDocument 从 parser.Document 与真实源码 src 构造完全不可变、行边界规范化的 Document 快照。
func buildDocument(pdoc *parser.Document, src string, rev uint64, fm frontmatterSpec) *Document {
	dl := indexDocLines(src)
	linkDefs, defSpans := extractLinkDefs(src, fm)

	var rawBlocks []Block
	if pdoc != nil && pdoc.Block(0) != nil {
		for idx := range pdoc.Children(0) {
			b, ok := convertBlock(pdoc, idx, src, dl, fm, 0)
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
			rawBlocks = append(rawBlocks, makeLinkDefBlock(src, ds.start, ds.end, dl))
		}
	}
	slices.SortFunc(rawBlocks, func(a, b Block) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}
		return cmp.Compare(a.End, b.End)
	})

	// 保留文首空行与块间多余空行（第 2 个及以上连续空行），对齐 Winc blank.rs。
	blocks := insertBlankLineBlocks(rawBlocks, src, dl)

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

func convertBlock(pdoc *parser.Document, idx int, src string, dl docLines, fm frontmatterSpec, depth int) (Block, bool) {
	pb := pdoc.Block(idx)
	if pb == nil {
		return Block{}, false
	}

	start, end := normalizeBlockSpan(pb, src, fm)
	line := dl.lineOf(start)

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
				flattenChildren(pdoc, cidx, src, dl, fm, &children)
				continue
			}
			if cb, ok := convertBlock(pdoc, cidx, src, dl, fm, depth+1); ok {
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
					flattenChildren(pdoc, gidx, src, dl, fm, &subBlocks)
					continue
				}
				if sb, ok := convertBlock(pdoc, gidx, src, dl, fm, depth+1); ok {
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
				subBlocks = []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, firstLineEnd, dl.lineOf(itStart))}
			}

			// 2. 对齐 Winc empty_sublist() 并补全 CommonMark §5.2 禁止空列表项打断段落的场景：
			//    (a) `- 测试\n  - ` / `- 测试\n  -` 会被误判为 Setext H2；
			//    (b) `1. 测试\n   1. ` / `* 测试\n  * ` / `+ 测试\n  + ` 会被并入父段落末尾。
			//    逐块还原为「父段 + 嵌套子列表」，并在紧邻同类型子列表时合并为同一紧凑列表。
			subBlocks = rescueItemEmptySublists(subBlocks, parentLinePrefix, src, dl)

			// 3. 对齐 Winc empty_item()：区分裸记号（`-` / `1.`，无后续空格 -> Bare=true 原样贴左渲染）
			//    与有效空项（`- ` / `1. ` / `-   ` -> Bare=false 绘制圆点/序号，放入空锚点或空白段落）。
			bare := false
			if len(subBlocks) == 0 {
				if taskPtr == nil && prefix.Marker == nil {
					bare = true
					trimStart := itStart + len(prefix.Quote) + len(prefix.Indent)
					trimStart = clampInt(trimStart, itStart, firstLineEnd)
					subBlocks = []Block{makeLiteralParagraphBlock(src, trimStart, firstLineEnd, dl.lineOf(itStart))}
				} else {
					contentStart := clampInt(itStart+prefix.ContentOffset(), itStart, firstLineEnd)
					subBlocks = []Block{makeEmptyOrWhitespaceParagraph(src, contentStart, firstLineEnd, dl.lineOf(itStart))}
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
			var cellRanges [][2]int
			for cidx := range pdoc.Children(ridx) {
				cb := pdoc.Block(cidx)
				if cb == nil || cb.Kind != parser.TableCell {
					continue
				}
				cStart := clampInt(cb.Start, 0, len(src))
				cEnd := clampInt(cb.End, cStart, len(src))
				cells = append(cells, buildInline(pdoc.Inlines(cidx), src, cStart, cEnd, true))
				cellRanges = append(cellRanges, [2]int{cStart, cEnd})
			}
			rows = append(rows, TableRow{
				Start:      rStart,
				End:        rEnd,
				Header:     rb.Header,
				Cells:      cells,
				CellRanges: cellRanges,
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
			if cb, ok := convertBlock(pdoc, cidx, src, dl, fm, min(depth+1, maxNesting-1)); ok {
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

func flattenChildren(pdoc *parser.Document, idx int, src string, dl docLines, fm frontmatterSpec, out *[]Block) {
	pb := pdoc.Block(idx)
	if pb == nil {
		return
	}
	if pb.Kind == parser.Quote || pb.Kind == parser.List || pb.Kind == parser.Item {
		for cidx := range pdoc.Children(idx) {
			flattenChildren(pdoc, cidx, src, dl, fm, out)
		}
		return
	}
	if b, ok := convertBlock(pdoc, idx, src, dl, fm, maxNesting); ok {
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
	dl := indexDocLines(leafSrc)
	for idx := range pdoc.Children(0) {
		pb := pdoc.Block(idx)
		if pb == nil || pb.Start >= len(leafSrc) {
			break
		}
		b, ok := convertBlock(pdoc, idx, leafSrc, dl, frontmatterSpec{}, 0)
		if ok {
			return b, true
		}
	}
	return Block{}, false
}
