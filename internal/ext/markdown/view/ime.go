package view

import (
	"unicode/utf8"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// imeClient 实现 MyGo 1.0 的 ui.TextInputClient 及可选扩展接口（Command、SetTextSelection、
// TextInputOptions、PointerCursor、PrimarySelectionText），提供完整的中文 IME 闭环。
type imeClient struct {
	b *editorBinding
}

var (
	_ ui.TextInputClient          = (*imeClient)(nil)
	_ ui.TextInputSelectionSetter = (*imeClient)(nil)
	_ ui.TextInputOptions         = (*imeClient)(nil)
)

func (c *imeClient) NoInputMethod() bool { return false }

func (c *imeClient) ReadOnly() bool { return c.b.st.locked }

func (c *imeClient) PrimarySelectionText() string {
	st := c.b.st
	if st.buf == nil || st.sel.Empty() {
		return ""
	}
	return st.buf.Slice(st.sel.Min(), st.sel.Max())
}

// PointerCursor 按悬停位置返回对应系统光标（复选框与可点击链接为手型，滚动条为默认箭头，正文为 I-beam）。
func (c *imeClient) PointerCursor(x, y float32) s.CursorShape {
	st := c.b.st
	box := c.b.canvasEl.Bounds()
	if _, ok := st.scrollbarRect(box); ok && x >= box.W-16 {
		return s.CursorDefault
	}
	if _, _, _, ok := st.hitTestTableBar(x, y); ok {
		return s.CursorDefault
	}
	if st.hitTestFrontmatterToggle(x, y) {
		return s.CursorDefault
	}
	if fl, ok := st.hitTestFrontmatterLink(x, y); ok {
		if !ext.IsExternalURL(fl.target) || (c.b.ctx != nil && c.b.ctx.Modifiers()&ui.Cmd != 0) {
			return s.CursorPointer
		}
	}
	if c.b.ctx != nil && c.b.ctx.Modifiers()&ui.Cmd != 0 {
		if _, ok := st.hitTestBodyLink(x, y); ok {
			return s.CursorPointer
		}
	}
	if _, ok := st.hitTestTaskCheckbox(x, y); ok {
		return s.CursorPointer
	}
	return s.CursorText
}

// Command 承接 macOS 编辑菜单与系统级 ⌘C / ⌘X / ⌘V / ⌘A / ⌘Z / ⇧⌘Z 命令派发。
func (c *imeClient) Command(name string, run bool) bool {
	st := c.b.st
	if st.buf == nil {
		return false
	}
	if run {
		c.b.touchInput(true)
	}
	switch name {
	case "copy":
		if st.composing || st.sel.Empty() {
			return false
		}
		if run {
			c.b.cmdCopy()
		}
		return true
	case "cut":
		if st.locked || st.composing || st.sel.Empty() {
			return false
		}
		if run {
			c.b.cmdCut()
		}
		return true
	case "paste":
		if st.locked || !c.b.canPaste() {
			return false
		}
		if run {
			c.b.cmdPaste()
		}
		return true
	case "selectAll":
		if st.buf.Len() == 0 {
			return false
		}
		if run {
			c.b.cmdSelectAll()
		}
		return true
	case "undo":
		if st.locked || st.composing {
			return false
		}
		sess := c.b.proj.ctrl.Session(st.docPath)
		if sess == nil || sess.History == nil || !sess.History.CanUndo() {
			return false
		}
		if run {
			c.b.cmdUndo()
		}
		return true
	case "redo":
		if st.locked || st.composing {
			return false
		}
		sess := c.b.proj.ctrl.Session(st.docPath)
		if sess == nil || sess.History == nil || !sess.History.CanRedo() {
			return false
		}
		if run {
			c.b.cmdRedo()
		}
		return true
	case "delete":
		if st.locked || st.composing || st.sel.Empty() {
			return false
		}
		if run {
			c.b.deleteStep(false, false, false)
		}
		return true
	default:
		return false
	}
}

func (c *imeClient) TextForRange(r ui.TextInputRange) (string, ui.TextInputRange) {
	return c.b.st.logicalTextForRange(r)
}

func (c *imeClient) Selection() ui.TextInputSelection {
	st := c.b.st
	if st.buf == nil {
		return ui.TextInputSelection{}
	}
	if st.composing {
		base := st.buf.ByteToUTF16(st.replaceOriginSel.Min())
		s0 := ui.UTF16Len(st.preedit[:min(st.preeditSel[0], len(st.preedit))])
		s1 := ui.UTF16Len(st.preedit[:min(st.preeditSel[1], len(st.preedit))])
		return ui.TextInputSelection{
			Range: ui.TextInputRange{Start: base + s0, End: base + s1},
		}
	}
	return ui.TextInputSelection{
		Range: ui.TextInputRange{
			Start: st.buf.ByteToUTF16(st.sel.Min()),
			End:   st.buf.ByteToUTF16(st.sel.Max()),
		},
		Reversed: st.sel.Reversed(),
	}
}

func (c *imeClient) MarkedRange() (ui.TextInputRange, bool) {
	st := c.b.st
	if !st.composing || st.buf == nil {
		return ui.TextInputRange{}, false
	}
	base := st.buf.ByteToUTF16(st.replaceOriginSel.Min())
	return ui.TextInputRange{Start: base, End: base + ui.UTF16Len(st.preedit)}, true
}

func (c *imeClient) SetMarkedText(r *ui.TextInputRange, txt string, selected ui.TextInputRange) {
	st := c.b.st
	if st.locked || st.buf == nil {
		return
	}
	c.b.touchInput(true)

	// Esc 取消组字（空串且 r == nil）：完整恢复初始选区与正文，不改写 Buffer、不留撤销步并恢复自动保存。
	if txt == "" && r == nil {
		if st.composing {
			c.b.cancelComposing()
		}
		return
	}

	st.active = true
	origTxt := txt
	keepBeforeU16 := 0
	if !st.composing {
		if r != nil {
			bS, bE, _, _, _ := st.resolveLogicalRangeToBuffer(*r)
			st.replaceOriginSel = text.Selection{Anchor: bS, Head: bE}
		} else {
			st.replaceOriginSel = st.sel
		}
		st.composing = true
		c.b.proj.ctrl.Dispatch(app.SetDocComposingCmd{DocPath: st.docPath, Composing: true})
	} else if r != nil {
		// 在组字过程中输入法给出显式替换范围：将逻辑文档范围重新收敛到原选区区间，并保留前缀 UTF-16 偏移。
		bS, bE, keepBefore, keepAfter, _ := st.resolveLogicalRangeToBuffer(*r)
		st.replaceOriginSel = text.Selection{Anchor: bS, Head: bE}
		keepBeforeU16 = ui.UTF16Len(keepBefore)
		txt = keepBefore + txt + keepAfter
	}

	st.preedit = txt
	selNorm := normalizeRange(selected)
	origU16Len := ui.UTF16Len(origTxt)
	selNorm.Start = keepBeforeU16 + min(selNorm.Start, origU16Len)
	selNorm.End = keepBeforeU16 + min(selNorm.End, origU16Len)
	st.preeditSel = [2]int{
		ui.UTF16ByteOffset(txt, selNorm.Start),
		ui.UTF16ByteOffset(txt, selNorm.End),
	}

	st.laidValid = false
	c.b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	c.b.repaint()
}

func (c *imeClient) ReplaceText(r *ui.TextInputRange, txt string) {
	st := c.b.st
	if st.locked || st.buf == nil {
		return
	}
	txt = text.NormalizeNewlines(txt)
	st.active = true
	wasComposing := st.composing
	coalesce := false

	var (
		start, end int
		beforeSel  text.Selection
		repl       = txt
		merge      = text.MergeNone
	)

	switch {
	case r != nil:
		bS, bE, keepBefore, keepAfter, _ := st.resolveLogicalRangeToBuffer(*r)
		start, end = bS, bE
		repl = keepBefore + txt + keepAfter
		beforeSel = st.sel
		if wasComposing {
			beforeSel = st.replaceOriginSel
		} else if st.unmarkCoalesce && st.buf.Revision() == st.unmarkRev && start == st.unmarkRange[0] && end == st.unmarkRange[1] {
			// 兼容 GTK / Windows IMM32 先 UnmarkText 再 ReplaceText(&oldMarkedRange, committed) 的提交序列。
			coalesce = true
		}

	case wasComposing:
		beforeSel = st.replaceOriginSel
		start, end = st.replaceOriginSel.Min(), st.replaceOriginSel.Max()

	default:
		// MyGo 平台层在 GTK / Windows IMM32 先 UnmarkText 再提交时始终传入显式非空 r（见 platform/text_input.go），
		// 因此 r == nil 一律视为独立普通输入，绝不能借用 unmarkRange 覆盖上一段已提交正文。
		beforeSel = st.sel
		start, end = st.sel.Min(), st.sel.Max()
		if start == end && utf8.RuneCountInString(txt) == 1 {
			merge = text.MergeInsert
		}
	}

	st.clearComposingLocal()
	c.b.touchInput(false)

	var (
		changes []text.Change
		after   text.Selection
		handled bool
	)
	if !st.sourceMode && !st.isParsePending() && st.doc != nil && !wasComposing && !coalesce && r == nil {
		switch {
		case start < end && len(repl) == 1:
			// 单行非空选区键入成对标点（* / ~ / ` / [）自动包裹选区。
			if ch, aSel, ok := markdown.WrapSelectionChanges(st.buf, beforeSel, repl); ok {
				changes, after, handled, merge = ch, aSel, true, text.MergeNone
			}
		case start == end && repl == " ":
			// 行首任务简写与全角中文标点简写（[] / 【】 / 》 / 1。 / 1） + 空格）。
			if ch, aSel, ok := markdown.SpaceShorthandChanges(st.doc, &st.drift, st.buf, text.Caret(start)); ok {
				changes, after, handled, merge = ch, aSel, true, text.MergeNone
			}
		case start == end && (repl == "`" || repl == "~"):
			// 行首恰好键入第 3 个反引号或波浪号立即补全闭围栏（对齐 Winc code.rs）。
			if ch, aSel, ok := markdown.AutoCloseFenceChanges(st.doc, &st.drift, st.buf, text.Caret(start), repl, st.isSoftBreakAt(start)); ok {
				changes, after, handled, merge = ch, aSel, true, text.MergeNone
			}
		}
		if !handled && start == end {
			changes, after = markdown.InsertTextChanges(st.doc, &st.drift, st.buf, text.Caret(start), repl, st.isSoftBreakAt(start))
			handled = true
		}
	}
	if !handled {
		repl = text.NormalizeNewlines(repl)
		changes = []text.Change{{Start: start, End: end, Insert: repl}}
		after = text.Caret(start + len(repl))
	}
	st.clearSoftBreak()

	if len(changes) > 0 && !(changes[0].Start == changes[0].End && changes[0].Insert == "") {
		c.b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
			OriginPaneID:     st.paneID,
			DocPath:          st.docPath,
			Changes:          changes,
			BeforeSel:        beforeSel,
			AfterSel:         after,
			Merge:            merge,
			CoalescePrevUndo: coalesce,
		})
		c.b.syncNow()
	} else {
		st.sel = after
	}

	if wasComposing {
		c.b.proj.ctrl.Dispatch(app.SetDocComposingCmd{DocPath: st.docPath, Composing: false})
	}

	st.hasGoalX = false
	st.laidValid = false
	c.b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	c.b.repaint()
}

func (c *imeClient) UnmarkText() {
	if !c.b.st.composing {
		return
	}
	c.b.commitComposingAsIs(true)
}

func (b *editorBinding) cancelComposing() {
	st := b.st
	if !st.composing {
		return
	}
	orig := clampSelection(st.replaceOriginSel, st.buf)
	st.clearComposingLocal()
	st.sel = orig
	st.laidValid = false
	b.proj.ctrl.Dispatch(app.SetDocComposingCmd{DocPath: st.docPath, Composing: false})
	b.ensureLayoutNow(true)
	b.repaint()
}

// commitComposingAsIs 将当前组字按原样落入 Buffer；keepCoalesce 为 true 时保留短时合并标记，
// 使 GTK / Windows IMM32 紧随其后的 ReplaceText(&oldMarkedRange, committed) 合并为单步撤销。
func (b *editorBinding) commitComposingAsIs(keepCoalesce bool) {
	st := b.st
	if !st.composing || st.buf == nil {
		return
	}
	origSel := st.replaceOriginSel
	pre := st.preedit
	start, end := origSel.Min(), origSel.Max()
	st.clearComposingLocal()

	if pre != "" || start != end {
		after := text.Caret(start + len(pre))
		b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
			OriginPaneID: st.paneID,
			DocPath:      st.docPath,
			Changes:      []text.Change{{Start: start, End: end, Insert: pre}},
			BeforeSel:    origSel,
			AfterSel:     after,
			Merge:        text.MergeNone,
		})
		// MyGo 事件处理器运行在 reactive.Handle 批处理内，ui.Watch 会延迟到批末执行；
		// 立即同步 st.doc 与 st.sel，避免紧随其后的点击/粘贴/表格工具栏读到过期文档快照触发越界。
		b.syncNow()
		if keepCoalesce {
			st.unmarkCoalesce = true
			st.unmarkRev = st.buf.Revision()
			st.unmarkRange = [2]int{start, start + len(pre)}
		}
	}
	b.proj.ctrl.Dispatch(app.SetDocComposingCmd{DocPath: st.docPath, Composing: false})
	st.laidValid = false
	b.ensureLayoutNow(true)
	b.repaint()
}

func (c *imeClient) SetTextSelection(r ui.TextInputRange) {
	st := c.b.st
	if st.buf == nil {
		return
	}
	r = normalizeRange(r)
	if st.composing && r == c.Selection().Range {
		return
	}
	if st.composing {
		c.b.commitComposingAsIs(false)
	}
	c.b.touchInput(true)
	st.active = true
	bS := st.buf.UTF16ToByte(r.Start)
	bE := st.buf.UTF16ToByte(r.End)
	st.sel = text.Selection{Anchor: bS, Head: bE}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	st.laidValid = false
	c.b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	c.b.repaint()
}

// BoundsForRange 返回逻辑 UTF-16 范围在元素坐标系下的单行矩形，滚出视口时返回 ok=false。
func (c *imeClient) BoundsForRange(r ui.TextInputRange) (ui.Rect, ui.TextInputRange, bool) {
	st := c.b.st
	if st.buf == nil {
		return ui.Rect{}, ui.TextInputRange{}, false
	}
	c.b.ensureLayoutNow(false)
	r = normalizeRange(r)
	total := st.logicalUTF16Len()
	r.Start = min(r.Start, total)
	r.End = min(r.End, total)

	// 确定首尾在片段内的字符位置（跨行范围按 MyGo 规范钳制至首行）。
	bS, _, _, _, touchesPre := st.resolveLogicalRangeToBuffer(ui.TextInputRange{Start: r.Start, End: r.Start})
	ei, fi, fr := st.findFragmentForDocByteIdx(bS)
	if ei < 0 || fr == nil || fr.layout == nil {
		return ui.Rect{}, ui.TextInputRange{}, false
	}
	ent := st.laid[ei]
	var sx float32
	if sc, inSc := ent.block.scrollerForFrag(fi); inSc {
		sx = st.tableScrollOffset(sc)
	}

	var rIdx int
	if touchesPre && st.composing && fr.gapPreeditE > fr.gapPreeditS {
		compStartU16 := st.buf.ByteToUTF16(st.replaceOriginSel.Min())
		pOff := ui.UTF16ByteOffset(st.preedit, max(0, r.Start-compStartU16))
		rIdx = byteToRuneIndex(fr.text, min(fr.gapPreeditS+pOff, fr.gapPreeditE))
	} else {
		rIdx = fr.docByteToRune(bS, false, 0)
	}

	cx, cy, ch := fr.layout.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
	if ch <= 0 {
		ch = fr.lineHeight
	}
	rect := ui.Rect{
		X: fr.x + cx - sx,
		Y: ent.y + fr.y + cy - st.scrollY,
		W: 2,
		H: ch,
	}

	// 若请求非空范围且末点位于同一视觉行，扩展矩形宽度并钳制返回范围。
	actual := ui.TextInputRange{Start: r.Start, End: r.Start}
	if r.End > r.Start {
		bE, _, _, _, touchesPreE := st.resolveLogicalRangeToBuffer(ui.TextInputRange{Start: r.End, End: r.End})
		var rEndIdx int
		if touchesPreE && st.composing && fr.gapPreeditE > fr.gapPreeditS {
			compStartU16 := st.buf.ByteToUTF16(st.replaceOriginSel.Min())
			pOff := ui.UTF16ByteOffset(st.preedit, max(0, r.End-compStartU16))
			rEndIdx = byteToRuneIndex(fr.text, min(fr.gapPreeditS+pOff, fr.gapPreeditE))
		} else if bE >= fr.docStart && bE <= fr.docEnd {
			rEndIdx = fr.docByteToRune(bE, false, 0)
		} else {
			rEndIdx = len(fr.layout.Runes)
		}
		if rEndIdx > rIdx {
			startLine := fr.layout.LineAt(rIdx)
			if startLine >= 0 && startLine < len(fr.layout.Lines) {
				lineEndRune := fr.layout.Lines[startLine].End
				if rEndIdx > lineEndRune {
					rEndIdx = lineEndRune
				}
			}
			ex, _, _ := fr.layout.CaretAt(ui.TextCaretPosition{Index: rEndIdx, Affinity: ui.TextUpstream})
			if ex > cx {
				rect.W = ex - cx
			}
			if touchesPreE && st.composing && fr.gapPreeditE > fr.gapPreeditS {
				endByteInFrag := runeToByteIndex(fr.text, rEndIdx)
				if endByteInFrag >= fr.gapPreeditS && endByteInFrag <= fr.gapPreeditE {
					compStartU16 := st.buf.ByteToUTF16(st.replaceOriginSel.Min())
					actual.End = min(r.End, compStartU16+ui.UTF16Len(fr.text[fr.gapPreeditS:endByteInFrag]))
				} else {
					actual.End = min(r.End, st.docByteToLogicalUTF16(fr.runeToDocByte(rEndIdx)))
				}
			} else {
				actual.End = min(r.End, st.docByteToLogicalUTF16(fr.runeToDocByte(rEndIdx)))
			}
			actual.End = max(actual.Start, min(actual.End, total))
		}
	}

	// 滚出视口时返回 ok=false，防止候选框漂浮在窗口外。
	if rect.Y+rect.H < 0 || rect.Y > st.viewportH {
		return ui.Rect{}, actual, false
	}
	return rect, actual, true
}

func (st *editorSession) docByteToLogicalUTF16(docByte int) int {
	if st.buf == nil {
		return 0
	}
	docByte = max(0, min(docByte, st.buf.Len()))
	if !st.composing {
		return st.buf.ByteToUTF16(docByte)
	}
	origS, origE := st.replaceOriginSel.Min(), st.replaceOriginSel.Max()
	if docByte <= origS {
		return st.buf.ByteToUTF16(docByte)
	}
	if docByte >= origE {
		compU16 := ui.UTF16Len(st.preedit)
		origRemovedU16 := st.buf.ByteToUTF16(origE) - st.buf.ByteToUTF16(origS)
		return st.buf.ByteToUTF16(docByte) - origRemovedU16 + compU16
	}
	return st.buf.ByteToUTF16(origS)
}

func (c *imeClient) IndexForPoint(pt ui.Point) (int, bool) {
	st := c.b.st
	if st.buf == nil {
		return 0, false
	}
	c.b.ensureLayoutNow(false)
	docByte, _, ok := st.hitTestPoint(pt.X, pt.Y)
	if !ok {
		return 0, false
	}
	return st.docByteToLogicalUTF16(docByte), true
}

// fillAccessText 为屏幕阅读器与自动化工具按需填充无障碍文本与选区。
func (b *editorBinding) fillAccessText(t *ui.AccessText) {
	st := b.st
	if st.buf == nil {
		return
	}
	txt, _ := st.logicalTextForRange(ui.TextInputRange{Start: 0, End: st.logicalUTF16Len()})
	t.Value = txt
	t.Placeholder = "开始写作…"
	sel := (&imeClient{b: b}).Selection()
	t.SelStart = utf8.RuneCountInString(txt[:ui.UTF16ByteOffset(txt, sel.Range.Start)])
	t.SelEnd = utf8.RuneCountInString(txt[:ui.UTF16ByteOffset(txt, sel.Range.End)])
}
