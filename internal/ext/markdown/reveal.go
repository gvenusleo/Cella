package markdown

import (
	"strings"
	"unicode/utf8"
)

// RevealOptions 描述单块同步局部 Reveal 的活动光标与 IME 组字状态。
type RevealOptions struct {
	Caret      int    // 全文绝对 UTF-8 字节偏移（冻结态下传入拖拽前光标）
	Preedit    string // 当前尚未上屏的 IME 组字文本
	PreeditSel [2]int // 组字内部选区（UTF-8 字节相对 Preedit）
	LinkDefs   string // 文档级引用式链接定义，确保活动段引用链接保持解析
	Active     bool   // false 时处于只读休眠态，不揭露任何语法符号
}

// CodeLineView 描述代码块中一行在渲染视图里的可见状态与源码范围。
type CodeLineView struct {
	Start      int
	End        int
	ContentOff int
	IsFence    bool
	Visible    bool
}

// CodeReveal 保存代码块（对齐 Winc 按围栏行触发）的可见行视图。
type CodeReveal struct {
	Lines []CodeLineView
}

// RevealCodeBlock 计算代码块各行可见性（严格对齐 Winc raw.rs:344-348）：
// 围栏首行与闭合行仅在光标落于该围栏行本身时才显现，光标点入代码正文时不展开顶行围栏，避免跳行。
func RevealCodeBlock(block Block, caret int, active bool) CodeReveal {
	out := CodeReveal{Lines: make([]CodeLineView, 0, len(block.CodeLines))}
	for _, ls := range block.CodeLines {
		visible := true
		if block.Fenced && ls.IsFence {
			visible = active && caret >= ls.Start && caret <= ls.End
		}
		out.Lines = append(out.Lines, CodeLineView{
			Start:      ls.Start,
			End:        ls.End,
			ContentOff: ls.ContentOff,
			IsFence:    ls.IsFence,
			Visible:    visible,
		})
	}
	return out
}

// RevealRule 报告分隔线（---）当前是否应以等宽淡色源码显现。
func RevealRule(block Block, caret int, active bool) bool {
	return active && block.Kind == BlockRule && caret >= block.Start && caret <= block.End
}

// strippedLine 记录多行引用/列表块剥离每行续行前缀后的映射。
type strippedLine struct {
	plainStart int // 在 stripped 字符串中的起始偏移
	srcStart   int // 在 leafSrc 中的起始偏移
	length     int // 本行剥离后长度（不含 \n）
}

type strippedLines struct {
	plain string
	lines []strippedLine
}

// stripLeafPrefixes 剥离活动段续行中的 `>` 引用前缀与缩进空白，同时保留精确的块内原文字节映射。
func stripLeafPrefixes(leafSrc string) strippedLines {
	if !strings.ContainsRune(leafSrc, '\n') {
		return strippedLines{
			plain: leafSrc,
			lines: []strippedLine{{plainStart: 0, srcStart: 0, length: len(leafSrc)}},
		}
	}
	var (
		b     strings.Builder
		lines []strippedLine
		pos   int
	)
	b.Grow(len(leafSrc))
	for pos <= len(leafSrc) {
		end := len(leafSrc)
		if rel := strings.IndexByte(leafSrc[pos:], '\n'); rel >= 0 {
			end = pos + rel
		}
		contentStart := pos
		if len(lines) > 0 {
			// 续行剥离前导 `>` 与空白缩进（首行保留，以便识别标题 `# ` 等前缀）。
			contentStart = contentStartOfLine(leafSrc, pos, end)
		}
		if len(lines) > 0 {
			b.WriteByte('\n')
		}
		pStart := b.Len()
		b.WriteString(leafSrc[contentStart:end])
		lines = append(lines, strippedLine{
			plainStart: pStart,
			srcStart:   contentStart,
			length:     end - contentStart,
		})
		if end >= len(leafSrc) {
			break
		}
		pos = end + 1
	}
	return strippedLines{plain: b.String(), lines: lines}
}

func (s strippedLines) toSource(plainOff int) int {
	if len(s.lines) == 0 {
		return 0
	}
	for i, ln := range s.lines {
		end := ln.plainStart + ln.length
		if plainOff <= end {
			return ln.srcStart + max(0, plainOff-ln.plainStart)
		}
		if i+1 < len(s.lines) && plainOff == end+1 {
			// 对应换行符自身。
			return ln.srcStart + ln.length + 1
		}
	}
	last := s.lines[len(s.lines)-1]
	return last.srcStart + last.length
}

func (s strippedLines) fromSource(srcOff int) int {
	if len(s.lines) == 0 {
		return 0
	}
	for _, ln := range s.lines {
		srcEnd := ln.srcStart + ln.length
		if srcOff <= ln.srcStart {
			return ln.plainStart
		}
		if srcOff <= srcEnd {
			return ln.plainStart + (srcOff - ln.srcStart)
		}
	}
	return len(s.plain)
}

// RevealProse 对活动正文叶子块（段落、标题、空行槽位、引用定义）执行主线程同步局部 Reveal，
// 保持比例排印与标题阶梯稳定，仅原地显现光标触碰到的语法符号并内联嵌入 IME 组字。
func RevealProse(src string, leaf LeafRange, opts RevealOptions) Inline {
	start := clampInt(leaf.Start, 0, len(src))
	end := clampInt(leaf.End, start, len(src))
	leafSrc := src[start:end]
	relCaret := clampInt(opts.Caret-start, 0, len(leafSrc))

	// 空行或空段落槽位：无正文，仅有可选 IME 组字与零长光标锚点。
	if len(leafSrc) == 0 {
		return buildEmptyInline(opts.Preedit, relCaret)
	}

	// 引用定义行或非激活态普通源码行直接按原文渲染。
	if leaf.Kind == LeafLinkDef {
		return buildVerbatimInline(leafSrc, StyleSyntax, relCaret, opts.Preedit, opts.Active)
	}

	stripped := stripLeafPrefixes(leafSrc)
	// 若剥离前缀后仅含空白（如空列表项追加的空格或裸 `> ` 行），逐字显示确保光标随空格前进。
	if strings.TrimSpace(stripped.plain) == "" {
		baseStyle := InlineStyle(0)
		if strings.Trim(leafSrc, " \t") != "" {
			baseStyle = StyleSyntax
		}
		return buildVerbatimInline(leafSrc, baseStyle, relCaret, opts.Preedit, opts.Active)
	}

	blk, ok := parseSingleLeafText(stripped.plain, opts.LinkDefs)
	if !ok || (blk.Kind != BlockParagraph && blk.Kind != BlockHeading) {
		return buildVerbatimInline(leafSrc, 0, relCaret, opts.Preedit, opts.Active)
	}

	base := blk.Inline
	// 只读休眠态（未激活且无组字）：直接返回已映射回 leafSrc 偏移的纯净渲染流。
	if !opts.Active && opts.Preedit == "" {
		return remapInlineToLeaf(base, stripped)
	}

	plainCaret := stripped.fromSource(relCaret)
	return assembleRevealedInline(stripped, base, blk.Kind == BlockHeading, plainCaret, relCaret, opts.Preedit)
}

func buildEmptyInline(preedit string, relCaret int) Inline {
	var (
		sm   SourceMap
		runs []Run
	)
	if preedit != "" {
		runs = []Run{{Start: 0, End: len(preedit), Style: StylePreedit}}
		sm.Push(0, uint32(relCaret), 0)
		sm.Push(uint32(len(preedit)), uint32(relCaret), 0)
		return Inline{Text: preedit, Runs: runs, Map: sm}
	}
	sm.Push(0, uint32(relCaret), 0)
	return Inline{Map: sm}
}

func buildVerbatimInline(leafSrc string, baseStyle InlineStyle, relCaret int, preedit string, active bool) Inline {
	if !active || preedit == "" {
		var sm SourceMap
		sm.Push(0, 0, uint32(len(leafSrc)))
		return Inline{
			Text: leafSrc,
			Runs: []Run{{Start: 0, End: len(leafSrc), Style: baseStyle}},
			Map:  sm,
		}
	}
	relCaret = snapStringBoundary(leafSrc, relCaret)
	var (
		b    strings.Builder
		runs []Run
		sm   SourceMap
	)
	b.Grow(len(leafSrc) + len(preedit))
	if relCaret > 0 {
		b.WriteString(leafSrc[:relCaret])
		runs = append(runs, Run{Start: 0, End: relCaret, Style: baseStyle})
		sm.Push(0, 0, uint32(relCaret))
	}
	pStart := b.Len()
	b.WriteString(preedit)
	runs = append(runs, Run{Start: pStart, End: b.Len(), Style: StylePreedit})
	sm.Push(uint32(pStart), uint32(relCaret), 0)
	if relCaret < len(leafSrc) {
		tailStart := b.Len()
		b.WriteString(leafSrc[relCaret:])
		runs = append(runs, Run{Start: tailStart, End: b.Len(), Style: baseStyle})
		sm.Push(uint32(tailStart), uint32(relCaret), uint32(len(leafSrc)-relCaret))
	}
	return Inline{Text: b.String(), Runs: runs, Map: sm}
}

func remapInlineToLeaf(in Inline, stripped strippedLines) Inline {
	if len(stripped.lines) <= 1 {
		return in
	}
	out := in
	out.Map = make(SourceMap, len(in.Map))
	for i, a := range in.Map {
		out.Map[i] = Anchor{
			Text:   a.Text,
			Source: uint32(stripped.toSource(int(a.Source))),
			Len:    a.Len,
		}
	}
	out.SourceOffset = stripped.toSource(in.SourceOffset)
	return out
}

type revealEmitter struct {
	stripped       strippedLines
	plain          string
	plainCaret     int
	relCaret       int
	preedit        string
	preeditEmitted bool

	text strings.Builder
	runs []Run
	sm   SourceMap
}

func (e *revealEmitter) maybeEmitPreeditAt(plainPos int) {
	if e.preedit == "" || e.preeditEmitted || plainPos != e.plainCaret {
		return
	}
	e.preeditEmitted = true
	tStart := e.text.Len()
	e.text.WriteString(e.preedit)
	e.runs = append(e.runs, Run{Start: tStart, End: e.text.Len(), Style: StylePreedit})
	e.sm.Push(uint32(tStart), uint32(e.relCaret), 0)
}

func (e *revealEmitter) emitPlainSpaces(from, to int) {
	from = clampInt(from, 0, len(e.plain))
	to = clampInt(to, from, len(e.plain))
	if from >= to {
		return
	}
	if e.preedit != "" && !e.preeditEmitted && e.plainCaret >= from && e.plainCaret <= to {
		split := snapStringBoundary(e.plain, e.plainCaret)
		if split > from {
			e.emitPlainSlice(from, split)
		}
		e.maybeEmitPreeditAt(e.plainCaret)
		if split < to {
			e.emitPlainSlice(split, to)
		}
		return
	}
	e.emitPlainSlice(from, to)
}

func (e *revealEmitter) emitPlainSlice(from, to int) {
	if from >= to {
		return
	}
	seg := e.plain[from:to]
	tStart := e.text.Len()
	e.text.WriteString(seg)
	e.runs = append(e.runs, Run{Start: tStart, End: e.text.Len(), Style: 0})
	e.sm.Push(uint32(tStart), uint32(e.stripped.toSource(from)), uint32(len(seg)))
}

func (e *revealEmitter) emitSyntaxGap(from, to int) {
	from = clampInt(from, 0, len(e.plain))
	to = clampInt(to, from, len(e.plain))
	if from >= to {
		return
	}
	// 若光标落在该语法间隙内，按光标位置劈分以插入内联 IME 组字。
	if e.preedit != "" && !e.preeditEmitted && e.plainCaret >= from && e.plainCaret <= to {
		split := snapStringBoundary(e.plain, e.plainCaret)
		if split > from {
			e.emitSyntaxSlice(from, split)
		}
		e.maybeEmitPreeditAt(e.plainCaret)
		if split < to {
			e.emitSyntaxSlice(split, to)
		}
		return
	}
	e.emitSyntaxSlice(from, to)
}

func (e *revealEmitter) emitSyntaxSlice(from, to int) {
	if from >= to {
		return
	}
	seg := e.plain[from:to]
	tStart := e.text.Len()
	e.text.WriteString(seg)
	e.runs = append(e.runs, Run{Start: tStart, End: e.text.Len(), Style: StyleSyntax})
	e.sm.Push(uint32(tStart), uint32(e.stripped.toSource(from)), uint32(len(seg)))
}

func (e *revealEmitter) emitStyledRun(base Inline, run Run, overrideStyle InlineStyle) {
	if run.Start >= run.End {
		return
	}
	seg := base.Text[run.Start:run.End]
	st := run.Style
	if overrideStyle != 0 {
		st = overrideStyle
	}

	// 在 run 范围内按原始 SourceMap 逐锚点重放，并在恰当位置插入 IME 组字。
	src0 := base.Map.SourceAt(run.Start)
	src1 := base.Map.SourceEndAt(run.End)
	if run.Object {
		tStart := e.text.Len()
		e.text.WriteString(seg)
		cp := run
		cp.Start = tStart
		cp.End = e.text.Len()
		cp.Style = st
		e.runs = append(e.runs, cp)
		e.sm.Push(uint32(tStart), uint32(e.stripped.toSource(src0)), 0)
		return
	}

	// 检查光标是否落在本 run 内部需要拆入组字。
	if e.preedit != "" && !e.preeditEmitted && e.plainCaret >= src0 && e.plainCaret <= src1 {
		splitText := clampInt(base.Map.TextAt(e.plainCaret, len(base.Text))-run.Start, 0, len(seg))
		splitText = snapStringBoundary(seg, splitText)
		if splitText > 0 {
			e.emitMappedSubrun(base, run, run.Start, run.Start+splitText, st)
		}
		e.maybeEmitPreeditAt(e.plainCaret)
		if splitText < len(seg) {
			e.emitMappedSubrun(base, run, run.Start+splitText, run.End, st)
		}
		return
	}

	e.emitMappedSubrun(base, run, run.Start, run.End, st)
}

func (e *revealEmitter) emitMappedSubrun(base Inline, orig Run, from, to int, st InlineStyle) {
	if from >= to {
		return
	}
	seg := base.Text[from:to]
	tBase := e.text.Len()
	e.text.WriteString(seg)
	cp := orig
	cp.Start = tBase
	cp.End = e.text.Len()
	cp.Style = st
	e.runs = append(e.runs, cp)

	// 复制 [from, to) 覆盖的锚点切片，并转换到新的输出文本坐标与 leafSrc 坐标。
	emitted := false
	for _, a := range base.Map {
		aStart := int(a.Text)
		aEnd := aStart + int(a.Len)
		if a.Len == 0 {
			if aStart >= from && aStart < to {
				e.sm.Push(uint32(tBase+(aStart-from)), uint32(e.stripped.toSource(int(a.Source))), 0)
				emitted = true
			}
			continue
		}
		ovStart := max(aStart, from)
		ovEnd := min(aEnd, to)
		if ovStart < ovEnd {
			srcOff := int(a.Source) + (ovStart - aStart)
			e.sm.Push(uint32(tBase+(ovStart-from)), uint32(e.stripped.toSource(srcOff)), uint32(ovEnd-ovStart))
			emitted = true
		}
	}
	if !emitted {
		src := base.Map.SourceAt(from)
		e.sm.Push(uint32(tBase), uint32(e.stripped.toSource(src)), 0)
	}
}

func assembleRevealedInline(stripped strippedLines, base Inline, isHeading bool, plainCaret, relCaret int, preedit string) Inline {
	plain := stripped.plain
	em := &revealEmitter{
		stripped:   stripped,
		plain:      plain,
		plainCaret: plainCaret,
		relCaret:   relCaret,
		preedit:    preedit,
	}

	// 判断每个语法元素是否被光标单点触碰（对齐 Winc touches(range, caret)）。
	touched := make([]bool, len(base.Elements))
	for i, el := range base.Elements {
		if plainCaret >= el.Start && plainCaret <= el.End {
			touched[i] = true
		}
	}
	isTouchedGap := func(gStart, gEnd int) bool {
		if gStart >= gEnd {
			return false
		}
		// 标题前导 `# `（位于首个内容字节之前）：光标触碰该区间时原地显现。
		if isHeading && gStart == 0 && plainCaret <= gEnd {
			return true
		}
		for i, el := range base.Elements {
			if !touched[i] {
				continue
			}
			if gStart >= el.Start && gEnd <= el.End {
				return true
			}
		}
		return false
	}

	findTouchedElement := func(srcPos int, match func(SyntaxSpan) bool) (SyntaxSpan, bool) {
		for i, el := range base.Elements {
			if touched[i] && srcPos >= el.Start && srcPos <= el.End && match(el) {
				return el, true
			}
		}
		return SyntaxSpan{}, false
	}

	// 追踪已被 Own/Image 完整输出的源码区间，避免重复输出。
	srcCursor := 0
	for _, run := range base.Runs {
		runSrcStart := base.Map.SourceAt(run.Start)
		runSrcEnd := base.Map.SourceEndAt(run.End)
		if runSrcEnd < runSrcStart {
			runSrcEnd = runSrcStart
		}

		// 若本 run 落在某个已触碰的图片元素上：上方输出完整源码并换行，下方继续保留图片对象（对齐 Winc reveal.rs:88-93）。
		if run.Object {
			if el, ok := findTouchedElement(runSrcStart, func(sp SyntaxSpan) bool { return sp.Image }); ok {
				if el.Start > srcCursor && isTouchedGap(srcCursor, el.Start) {
					em.emitSyntaxGap(srcCursor, el.Start)
				}
				em.emitSyntaxGap(el.Start, el.End)
				// 源码与图片之间插入硬换行，使图片紧随源码下方继续渲染；
				// 图片对象锚点保持单调指向 el.End，防止 SourceMap 回退到 el.Start 导致下方向键陷入死循环。
				nlPos := uint32(em.text.Len())
				em.text.WriteByte('\n')
				em.runs = append(em.runs, Run{Start: int(nlPos), End: em.text.Len()})
				endSrc := uint32(stripped.toSource(el.End))
				em.sm.Push(nlPos, endSrc, 0)
				objPos := uint32(em.text.Len())
				em.text.WriteString(base.Text[run.Start:run.End])
				cp := run
				cp.Start = int(objPos)
				cp.End = em.text.Len()
				em.runs = append(em.runs, cp)
				em.sm.Push(objPos, endSrc, 0)
				srcCursor = max(srcCursor, el.End)
				continue
			}
		}

		// 若本 run 落在某个已触碰的 Own 生成元素（如脚注引用 [^1]）：显示原文并隐藏生成徽标。
		if el, ok := findTouchedElement(runSrcStart, func(sp SyntaxSpan) bool { return sp.Own }); ok {
			if el.Start > srcCursor && isTouchedGap(srcCursor, el.Start) {
				em.emitSyntaxGap(srcCursor, el.Start)
			}
			em.emitSyntaxGap(el.Start, el.End)
			srcCursor = max(srcCursor, el.End)
			continue
		}

		// 先检查 srcCursor .. runSrcStart 之间是否存在需要揭露的语法间隙或隐藏注释。
		if runSrcStart > srcCursor {
			emitGapsBetween(em, base.Elements, touched, srcCursor, runSrcStart, isTouchedGap)
		}

		// 行内数学公式被光标触碰时，正文字体切为等宽代码样式（对齐 Winc reveal.rs:333-340）。
		var overrideStyle InlineStyle
		if run.Style&StyleMath != 0 {
			if _, ok := findTouchedElement(runSrcStart, func(sp SyntaxSpan) bool { return sp.Style&StyleMath != 0 }); ok {
				overrideStyle = (run.Style &^ StyleMath) | StyleCode
			}
		}

		em.emitStyledRun(base, run, overrideStyle)
		srcCursor = max(srcCursor, runSrcEnd)
	}

	// 处理行尾剩余语法间隙（如 `**bold**` 的尾部 `**`、`[link](url)` 的 `](url)` 或末尾隐藏注释）。
	if len(plain) > srcCursor {
		emitGapsBetween(em, base.Elements, touched, srcCursor, len(plain), isTouchedGap)
	}

	// 若尚未发射 IME 组字（例如光标恰在段尾隐藏符号处），追加至末尾确保组字永不丢失。
	if preedit != "" && !em.preeditEmitted {
		em.maybeEmitPreeditAt(plainCaret)
		if !em.preeditEmitted {
			tStart := em.text.Len()
			em.text.WriteString(preedit)
			em.runs = append(em.runs, Run{Start: tStart, End: em.text.Len(), Style: StylePreedit})
			em.sm.Push(uint32(tStart), uint32(relCaret), 0)
		}
	}

	return Inline{
		Text:         em.text.String(),
		Runs:         em.runs,
		Map:          em.sm,
		SourceOffset: base.SourceOffset,
		Elements:     base.Elements,
	}
}

// emitGapsBetween 在 [from, to) 源码间隙中，仅切出被触碰语法元素或标题前缀覆盖的子段输出。
func emitGapsBetween(em *revealEmitter, elements []SyntaxSpan, touched []bool, from, to int, isTouchedGap func(int, int) bool) {
	if isTouchedGap(from, to) {
		em.emitSyntaxGap(from, to)
		return
	}
	// 对齐 Winc reveal.rs:384-389：块首、块尾或行尾的纯空白间隙在光标触碰时显式输出，
	// 保证在正文末尾或行首键入空格时光标立即前进，同时保持续行缩进隐藏。
	if from < to && isWhitespaceOnly(em.plain[from:to]) &&
		em.plainCaret >= from && em.plainCaret <= to &&
		(from == 0 || to == len(em.plain) || (to < len(em.plain) && em.plain[to] == '\n')) {
		em.emitPlainSpaces(from, to)
		return
	}
	// 间隙可能横跨「未触碰内容 + 已触碰元素前半部分」（例如 `a **b**` 后接 `[c](u)`，光标在 `[c](u)`），
	// 精确切片出落在该间隙内的已触碰区间。
	type span struct{ s, e int }
	var hits []span
	for i, el := range elements {
		if !touched[i] {
			continue
		}
		ovS := max(from, el.Start)
		ovE := min(to, el.End)
		if ovS < ovE {
			hits = append(hits, span{s: ovS, e: ovE})
		}
	}
	if len(hits) == 0 {
		return
	}
	// 合并重叠区间后依次发射。
	merged := hits[:0]
	for _, h := range hits {
		if len(merged) == 0 || h.s > merged[len(merged)-1].e {
			merged = append(merged, h)
		} else if h.e > merged[len(merged)-1].e {
			merged[len(merged)-1].e = h.e
		}
	}
	for _, h := range merged {
		em.emitSyntaxGap(h.s, h.e)
	}
}

func isWhitespaceOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' {
			return false
		}
	}
	return true
}

func snapStringBoundary(s string, off int) int {
	off = clampInt(off, 0, len(s))
	for off > 0 && off < len(s) && !utf8.RuneStart(s[off]) {
		off--
	}
	return off
}

// ExpandDeletedLinks 对齐 Winc expand_deleted_links：
// 若删除区间 [delStart, delEnd) 完整覆盖某行内链接或双链的全部可见文字，
// 自动扩展删除区间以一并清除隐藏的链接外壳（`[...](url)` / `[[...]]`），防止残留不可见空壳。
func ExpandDeletedLinks(src string, leaf LeafRange, delStart, delEnd int, linkDefs string) (int, int) {
	if leaf.Kind != LeafProse || delStart >= delEnd {
		return delStart, delEnd
	}
	start := clampInt(leaf.Start, 0, len(src))
	end := clampInt(leaf.End, start, len(src))
	if delEnd <= start || delStart >= end {
		return delStart, delEnd
	}
	leafSrc := src[start:end]
	blk, ok := parseSingleLeafText(leafSrc, linkDefs)
	if !ok || (blk.Kind != BlockParagraph && blk.Kind != BlockHeading) {
		return delStart, delEnd
	}

	outStart, outEnd := delStart, delEnd
	relDelS := delStart - start
	relDelE := delEnd - start

	for _, el := range blk.Inline.Elements {
		if el.Style&(StyleLink|StyleWikiLink|StyleEmbed) == 0 || el.Image {
			continue
		}
		// 找到该元素内部所有可见文字覆盖的最小与最大源码偏移。
		visMin, visMax := -1, -1
		for _, a := range blk.Inline.Map {
			if a.Len == 0 {
				continue
			}
			aS := int(a.Source)
			aE := aS + int(a.Len)
			if aS >= el.Start && aE <= el.End {
				if visMin < 0 || aS < visMin {
					visMin = aS
				}
				if aE > visMax {
					visMax = aE
				}
			}
		}
		if visMin < 0 || visMin >= visMax {
			continue
		}
		if relDelS <= visMin && relDelE >= visMax {
			outStart = min(outStart, start+el.Start)
			outEnd = max(outEnd, start+el.End)
		}
	}
	return outStart, outEnd
}
