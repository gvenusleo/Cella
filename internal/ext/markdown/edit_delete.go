package markdown

import (
	"strconv"
	"strings"

	"cella/internal/core/text"
)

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

// DeleteChanges 生成退格（forward=false）或前向删除（forward=true）的原子变更。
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
