package view

import (
	"strings"
	"time"
	"unicode/utf8"

	"cella/internal/app"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
	"github.com/egoist/mygo/ui"
)

// editorBinding 将单个挂载的 Markdown 画布元素与其宿主控制器、投影和编辑器会话绑定。
type editorBinding struct {
	proj     *cellaProjAdapter
	st       *editorSession
	canvasEl ui.Element
	ctx      *ui.Context
}

// touchInput 记录一次编辑或导航活动，刷新光标常亮起点并清除已过期的 GTK/IMM32 合并标记。
func (b *editorBinding) touchInput(clearUnmark bool) {
	b.st.lastInputAt = time.Now()
	if clearUnmark {
		b.st.unmarkCoalesce = false
		b.st.unmarkRev = 0
		b.st.unmarkRange = [2]int{0, 0}
	}
}

func (b *editorBinding) ensureLayoutNow(stabilize bool) {
	if b.ctx == nil {
		return
	}
	bounds := b.canvasEl.Bounds()
	w, h := bounds.W, bounds.H
	if w <= 0 {
		w = b.st.viewportW
	}
	if h <= 0 {
		h = b.st.viewportH
	}
	pal, proseFont, monoFont, readingWidth := b.proj.appearance(b.ctx)
	b.st.ensureLayout(b.ctx.ShapeRichText, b.ctx.ShapeRichTextWith, pal, proseFont, monoFont, readingWidth, w, h, stabilize)
}

func (b *editorBinding) repaint() {
	if b.canvasEl.Valid() {
		b.canvasEl.Repaint()
	}
}

// ---- 指针、拖选冻结 Reveal、复选框点击与滚动 ----

func (b *editorBinding) handlePointer(ev ui.PointerEvent) {
	st := b.st
	b.ensureLayoutNow(false)
	box := b.canvasEl.Bounds()

	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		b.touchInput(true)

		// 1. 优先命中右侧滚动条轨道或滑块。
		if thumb, ok := st.scrollbarRect(box); ok && ev.X >= box.W-16 {
			if ev.Y >= thumb.Y && ev.Y <= thumb.Y+thumb.H {
				st.scrollDrag = true
				st.scrollDragY0 = ev.Y
				st.scrollDragS0 = st.scrollY
			} else {
				// 点击轨道空白处按比例跳转。
				frac := clampF32((ev.Y-thumb.H/2)/max(1, box.H-thumb.H), 0, 1)
				st.scrollY = frac * st.maxScrollY()
			}
			b.repaint()
			return
		}

		// 1b. 命中可横向滚动宽表的底部水平滚动条。
		if sc, thumb, trackSpan, ok := st.hitTestTableBar(ev.X, ev.Y); ok {
			maxSX := max(0, sc.contentW-sc.viewRect.W)
			if ev.X >= thumb.X && ev.X <= thumb.X+thumb.W {
				st.tableBarDrag = true
				st.tableBarDragKey = sc.key
				st.tableBarDragX0 = ev.X
				st.tableBarDragS0 = st.tableScrollOffset(sc)
				st.tableBarDragMax = maxSX
				st.tableBarDragSpan = trackSpan
			} else {
				frac := clampF32((ev.X-sc.barRect.X-thumb.W/2)/max(1, trackSpan), 0, 1)
				st.setTableScrollOffset(sc, frac*maxSX)
			}
			b.repaint()
			return
		}

		// 1c. 命中文档顶部 Frontmatter 属性区的折叠/展开标题行：纯切换折叠态，不强行切入 YAML 编辑。
		if st.hitTestFrontmatterToggle(ev.X, ev.Y) {
			st.frontmatterCollapsed = !st.frontmatterCollapsed
			st.laidValid = false
			b.ensureLayoutNow(false)
			b.repaint()
			return
		}

		// 2. 命中任务复选框：直接切换 `[ ]` / `[x]`，不强行唤醒编辑态（docs/modules/01-markdown-editor.md §6.2）。
		if tk, ok := st.hitTestTaskCheckbox(ev.X, ev.Y); ok {
			if st.composing {
				b.commitComposingAsIs(false)
				b.ensureLayoutNow(false)
				if refreshed, ok2 := st.hitTestTaskCheckbox(ev.X, ev.Y); ok2 {
					tk = refreshed
				} else {
					return
				}
			}
			b.toggleTaskCheckbox(tk)
			return
		}

		// 3. 若正在 IME 组字中点击别处，先提交当前组字。
		if st.composing {
			b.commitComposingAsIs(false)
			b.ensureLayoutNow(false)
		}

		b.canvasEl.Focus()
		st.focused = true
		st.active = true
		st.hasGoalX = false
		st.clearSoftBreak()

		// 点击末尾非正文块（代码块、表格、分隔线、公式块）下方空白区：自动追加 `\n\n` 新段落，避免无法落笔（对齐 Winc）。
		if !st.sourceMode && !st.locked && st.doc != nil && len(st.laid) > 0 && ev.Mods == 0 && ev.Clicks == 1 {
			lastEnt := st.laid[len(st.laid)-1]
			if ev.Y+st.scrollY > lastEnt.y+lastEnt.block.height+12 {
				if b.tryAppendBelowNonProse() {
					return
				}
			}
		}

		docByte, aff, ok := st.hitTestPoint(ev.X, ev.Y)
		if !ok {
			return
		}
		src := st.snapText()
		switch {
		case ev.Clicks >= 3:
			// 三击选中整行，但跳过列表/引用隐藏前缀（对齐 Winc live_caret.rs:552-559），以便直接改写内容不丢圆点。
			ls, le := lineBoundsAtByte(src, docByte)
			if !st.sourceMode && st.doc != nil {
				if lf, found := markdown.FindLeafAt(st.doc, &st.drift, st.buf, docByte); found && lf.Kind == markdown.LeafProse && lf.ContentStart > ls && lf.ContentStart <= le {
					ls = lf.ContentStart
				}
			}
			st.sel = text.Selection{Anchor: ls, Head: le}
			st.affinity = ui.TextDownstream
		case ev.Clicks == 2:
			// 双击按 CJK/拉丁词边界选中单词。
			ws := markdown.WordBoundary(st.buf, docByte, -1)
			we := markdown.WordBoundary(st.buf, docByte, +1)
			if we < ws {
				ws, we = we, ws
			}
			st.sel = text.Selection{Anchor: ws, Head: we}
			st.affinity = ui.TextDownstream
		case ev.Mods&ui.Shift != 0:
			st.sel.Head = docByte
			st.affinity = aff
		default:
			st.sel = text.Caret(docByte)
			st.affinity = aff
		}

		// 鼠标按下开始拖选期间冻结 Reveal 位置，避免拖拽途中语法符号闪烁引起文字跳动（对齐 Winc）。
		st.dragging = true
		st.dragFrozenCaret = st.sel.Head
		st.laidValid = false
		b.ensureLayoutNow(true)
		b.repaint()

	case ui.PointerMove:
		st.lastHoverPt = ui.Point{X: ev.X, Y: ev.Y}
		st.pointerIn = true

		if st.scrollDrag {
			if thumb, ok := st.scrollbarRect(box); ok {
				trackSpan := max(1, box.H-12-thumb.H)
				delta := (ev.Y - st.scrollDragY0) / trackSpan * st.maxScrollY()
				st.scrollY = clampF32(st.scrollDragS0+delta, 0, st.maxScrollY())
				b.repaint()
			}
			return
		}
		if st.tableBarDrag {
			delta := (ev.X - st.tableBarDragX0) / max(1, st.tableBarDragSpan) * st.tableBarDragMax
			next := clampF32(st.tableBarDragS0+delta, 0, st.tableBarDragMax)
			if st.tableScrollX == nil {
				st.tableScrollX = make(map[int]float32)
			}
			if next <= 0.5 {
				delete(st.tableScrollX, st.tableBarDragKey)
			} else {
				st.tableScrollX[st.tableBarDragKey] = next
			}
			b.repaint()
			return
		}
		if !st.dragging {
			onCode := st.hitTestCodeCard(ev.X, ev.Y)
			onBar := ev.X >= box.W-20
			onFM := st.hitTestFrontmatterToggle(ev.X, ev.Y)
			hoverTable := -1
			if sc, ok := st.hitTestTableScroller(ev.X, ev.Y); ok {
				hoverTable = sc.key
			}
			if onCode != st.hoverOnCodeCard || onBar != st.hoverOnScrollbar || onFM != st.hoverOnFMToggle || hoverTable != st.hoverTableKey {
				st.hoverOnCodeCard = onCode
				st.hoverOnScrollbar = onBar
				st.hoverOnFMToggle = onFM
				st.hoverTableKey = hoverTable
				b.repaint()
			}
			return
		}
		// 拖选接近视口上下边缘时自动平滑滚动。
		if ev.Y < 24 && st.scrollY > 0 {
			st.scrollY = clampF32(st.scrollY-18, 0, st.maxScrollY())
		} else if ev.Y > box.H-24 && st.scrollY < st.maxScrollY() {
			st.scrollY = clampF32(st.scrollY+18, 0, st.maxScrollY())
		}
		if docByte, aff, ok := st.hitTestPoint(ev.X, ev.Y); ok {
			if st.sel.Head != docByte || st.affinity != aff {
				st.sel.Head = docByte
				st.affinity = aff
				b.repaint()
			}
		}

	case ui.PointerRelease, ui.PointerCancel:
		if st.scrollDrag {
			st.scrollDrag = false
			b.repaint()
			return
		}
		if st.tableBarDrag {
			st.tableBarDrag = false
			b.repaint()
			return
		}
		if st.dragging {
			st.dragging = false
			// 拖选结束解冻 Reveal，并以滚动稳定补偿刷新活动元素。
			st.laidValid = false
			b.ensureLayoutNow(true)
			b.repaint()
		}
	}
}

func (b *editorBinding) handleHoverMove(x, y float32) {
	st := b.st
	st.lastHoverPt = ui.Point{X: x, Y: y}
	st.pointerIn = true
	if st.dragging || st.scrollDrag || st.tableBarDrag {
		return
	}
	box := b.canvasEl.Bounds()
	onCode := st.hitTestCodeCard(x, y)
	onBar := x >= box.W-20
	onFM := st.hitTestFrontmatterToggle(x, y)
	hoverTable := -1
	if sc, ok := st.hitTestTableScroller(x, y); ok {
		hoverTable = sc.key
	}
	if onCode != st.hoverOnCodeCard || onBar != st.hoverOnScrollbar || onFM != st.hoverOnFMToggle || hoverTable != st.hoverTableKey {
		st.hoverOnCodeCard = onCode
		st.hoverOnScrollbar = onBar
		st.hoverOnFMToggle = onFM
		st.hoverTableKey = hoverTable
		b.repaint()
	}
}

func (b *editorBinding) handleScroll(ev ui.ScrollEvent) bool {
	st := b.st
	b.ensureLayoutNow(false)
	dx, dy := ev.Distance()
	if ev.Mods&ui.Shift != 0 && dx == 0 && dy != 0 {
		dx, dy = dy, 0
	}
	moved := false
	overTable := false
	if dx != 0 {
		if sc, ok := st.hitTestTableScroller(ev.X, ev.Y); ok {
			overTable = true
			prev := st.tableScrollOffset(sc)
			next := st.setTableScrollOffset(sc, prev+dx)
			if next != prev {
				moved = true
			}
		}
	}
	if dy != 0 {
		prev := st.scrollY
		st.scrollY = clampF32(st.scrollY+dy, 0, st.maxScrollY())
		if st.scrollY != prev {
			moved = true
		}
	}
	if moved {
		b.repaint()
		return true
	}
	return overTable || (dy != 0 && st.maxScrollY() > 0)
}

func (b *editorBinding) toggleTaskCheckbox(tk taskHitArea) {
	st := b.st
	if st.locked || st.buf == nil {
		return
	}
	src := st.snapText()
	if tk.srcOff < 0 || tk.srcOff+3 > len(src) || src[tk.srcOff] != '[' || src[tk.srcOff+2] != ']' {
		return
	}
	repl := "[x]"
	if tk.checked {
		repl = "[ ]"
	}
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   st.docPath,
		Changes:   []text.Change{{Start: tk.srcOff, End: tk.srcOff + 3, Insert: repl}},
		BeforeSel: st.sel,
		AfterSel:  st.sel,
		Merge:     text.MergeNone,
	})
}

// ---- 键盘导航、基础文本编辑与编辑命令 ----

func (b *editorBinding) handleKey(ev ui.KeyEvent) bool {
	st := b.st
	if st.buf == nil {
		return false
	}
	// IME 组字进行中：仅拦截 Esc 回滚，其余按键交由系统输入法处理。
	if st.composing {
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			b.cancelComposing()
			return true
		}
		return false
	}

	cmdOnly := ev.Mods == ui.Cmd
	cmdShift := ev.Mods == (ui.Cmd | ui.Shift)
	shift := ev.Mods&ui.Shift != 0
	alt := ev.Mods&ui.Alt != 0
	cmd := ev.Mods&ui.Cmd != 0

	// 编辑与行内格式化快捷键（⌘B 加粗、⌘I 斜体、⌘E 行内代码、⇧⌘X 删除线、⌘K 插入链接）。
	switch {
	case cmdOnly && ev.Key == ui.KeyA:
		b.cmdSelectAll()
		return true
	case cmdOnly && ev.Key == ui.KeyC:
		b.cmdCopy()
		return true
	case cmdOnly && ev.Key == ui.KeyX:
		b.cmdCut()
		return true
	case cmdOnly && ev.Key == ui.KeyV:
		b.cmdPaste()
		return true
	case cmdOnly && ev.Key == ui.KeyZ:
		b.cmdUndo()
		return true
	case (cmdShift && ev.Key == ui.KeyZ) || (cmdOnly && ev.Key == ui.KeyY):
		b.cmdRedo()
		return true
	case cmdOnly && ev.Key == ui.KeyB:
		return b.applyFormatToggle("**")
	case cmdOnly && ev.Key == ui.KeyI:
		return b.applyFormatToggle("*")
	case cmdOnly && ev.Key == ui.KeyE:
		return b.applyFormatToggle("`")
	case cmdShift && ev.Key == ui.KeyX:
		return b.applyFormatToggle("~~")
	case cmdOnly && ev.Key == ui.KeyK:
		return b.applyInsertLink()
	}

	// 对齐 Winc live.rs:47-53：处于只读休眠态（未点击/未输入）时，方向键与翻页键仅平滑滚动视口，不唤醒编辑光标。
	if !st.active && !st.composing && !shift {
		switch ev.Key {
		case ui.KeyUp:
			if cmd {
				st.scrollY = 0
			} else {
				st.scrollY = clampF32(st.scrollY-48, 0, st.maxScrollY())
			}
			b.repaint()
			return true
		case ui.KeyDown:
			if cmd {
				st.scrollY = st.maxScrollY()
			} else {
				st.scrollY = clampF32(st.scrollY+48, 0, st.maxScrollY())
			}
			b.repaint()
			return true
		case ui.KeyPageUp:
			st.scrollY = clampF32(st.scrollY-max(120, st.viewportH*0.9), 0, st.maxScrollY())
			b.repaint()
			return true
		case ui.KeyPageDown:
			st.scrollY = clampF32(st.scrollY+max(120, st.viewportH*0.9), 0, st.maxScrollY())
			b.repaint()
			return true
		case ui.KeyHome:
			st.scrollY = 0
			b.repaint()
			return true
		case ui.KeyEnd:
			st.scrollY = st.maxScrollY()
			b.repaint()
			return true
		}
	}

	// 仅处理明确归属编辑器的导航与结构控制键；所有可打印键必须返回 false 交由 TextInputClient/IME。
	switch ev.Key {
	case ui.KeyLeft:
		b.wakeForKey()
		b.moveHorizontal(-1, shift, alt, cmd)
		return true
	case ui.KeyRight:
		b.wakeForKey()
		b.moveHorizontal(+1, shift, alt, cmd)
		return true
	case ui.KeyUp:
		b.wakeForKey()
		if cmd {
			b.moveToOffset(0, shift, ui.TextDownstream)
		} else {
			b.moveVertical(-1, shift)
		}
		return true
	case ui.KeyDown:
		b.wakeForKey()
		if cmd {
			b.moveToOffset(st.buf.Len(), shift, ui.TextDownstream)
		} else {
			b.moveVertical(+1, shift)
		}
		return true
	case ui.KeyHome:
		b.wakeForKey()
		if cmd || ev.Mods&ui.Ctrl != 0 {
			b.moveToOffset(0, shift, ui.TextDownstream)
		} else {
			b.moveLineBoundary(false, shift)
		}
		return true
	case ui.KeyEnd:
		b.wakeForKey()
		if cmd || ev.Mods&ui.Ctrl != 0 {
			b.moveToOffset(st.buf.Len(), shift, ui.TextDownstream)
		} else {
			b.moveLineBoundary(true, shift)
		}
		return true
	case ui.KeyPageUp:
		b.wakeForKey()
		b.movePage(-1, shift)
		return true
	case ui.KeyPageDown:
		b.wakeForKey()
		b.movePage(+1, shift)
		return true
	case ui.KeyBackspace:
		if st.locked {
			return true
		}
		b.wakeForKey()
		// 表格内 ⌘⇧⌫ 删除当前行（对齐 Winc table.rs:23）。
		if cmd && shift && !alt && b.tryDeleteTableRow() {
			return true
		}
		b.deleteStep(false, alt, cmd)
		return true
	case ui.KeyDelete:
		if st.locked {
			return true
		}
		b.wakeForKey()
		b.deleteStep(true, alt, cmd)
		return true
	case ui.KeyEnter:
		if st.locked {
			return true
		}
		b.wakeForKey()
		b.handleEnter(shift, cmd, alt)
		return true
	case ui.KeyTab:
		if st.locked {
			return true
		}
		b.wakeForKey()
		b.handleTab(shift)
		return true
	default:
		return false
	}
}

func (b *editorBinding) wakeForKey() {
	b.touchInput(true)
	if !b.st.active {
		b.st.active = true
		b.st.laidValid = false
	}
	b.ensureLayoutNow(true)
}

func (b *editorBinding) moveToOffset(off int, extend bool, aff ui.TextAffinity) {
	st := b.st
	off = st.buf.SnapToRuneBoundary(max(0, min(off, st.buf.Len())), false)
	if extend {
		st.sel.Head = off
	} else {
		st.sel = text.Caret(off)
	}
	st.affinity = aff
	st.hasGoalX = false
	st.laidValid = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

func (b *editorBinding) moveLineBoundary(toEnd, extend bool) {
	st := b.st
	b.ensureLayoutNow(false)
	ei, fr := st.findFragmentForDocByte(st.sel.Head)
	if ei >= 0 && fr != nil && fr.layout != nil && len(fr.layout.Lines) > 0 {
		rIdx := fr.docByteToRune(st.sel.Head, false, 0)
		lineIdx := fr.layout.CaretLine(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
		if lineIdx >= 0 && lineIdx < len(fr.layout.Lines) {
			ln := fr.layout.Lines[lineIdx]
			if !toEnd {
				off := fr.runeToDocByte(ln.Start)
				b.moveToOffset(off, extend, ui.TextDownstream)
				return
			}
			endRune := ln.End
			// 软折行末定位使用 TextUpstream，避免光标跳到下一视觉行行首。
			aff := ui.TextDownstream
			if lineIdx+1 < len(fr.layout.Lines) {
				aff = ui.TextUpstream
			}
			off := fr.runeToDocByte(endRune)
			b.moveToOffset(off, extend, aff)
			return
		}
	}
	src := st.snapText()
	ls, le := lineBoundsAtByte(src, st.sel.Head)
	if toEnd {
		b.moveToOffset(le, extend, ui.TextDownstream)
	} else {
		b.moveToOffset(ls, extend, ui.TextDownstream)
	}
}

func (b *editorBinding) moveHorizontal(dir int, extend, word, line bool) {
	st := b.st
	if line {
		b.moveLineBoundary(dir > 0, extend)
		return
	}
	if !extend && !st.sel.Empty() {
		if dir < 0 {
			b.moveToOffset(st.sel.Min(), false, ui.TextDownstream)
		} else {
			b.moveToOffset(st.sel.Max(), false, ui.TextDownstream)
		}
		return
	}

	src := st.snapText()
	cur := st.sel.Head
	if word {
		next := markdown.WordBoundary(st.buf, cur, dir)
		b.moveToOffset(next, extend, ui.TextDownstream)
		return
	}

	// 同片段内优先走 MyGo TextLayout.MoveCaret，精确支持字素簇与软折行 Affinity 过渡。
	ei, fr := st.findFragmentForDocByte(cur)
	if ei >= 0 && fr != nil && fr.layout != nil && len(fr.layout.Runes) > 0 && cur >= fr.docStart && cur <= fr.docEnd {
		rIdx := fr.docByteToRune(cur, false, 0)
		moved := fr.layout.MoveCaret(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity}, dir)
		nextByte := fr.runeToDocByte(moved.Index)
		if (dir < 0 && nextByte < cur) || (dir > 0 && nextByte > cur) || (nextByte == cur && moved.Affinity != st.affinity) {
			b.moveToOffset(nextByte, extend, moved.Affinity)
			return
		}
	}

	// 跨块/跳过不可见分隔空行与隐藏前缀（对齐 Winc）。
	if !st.sourceMode && st.doc != nil {
		next := markdown.NextVisibleOffset(st.doc, &st.drift, st.buf, cur, dir)
		b.moveToOffset(next, extend, ui.TextDownstream)
		return
	}
	next := stepRuneByte(src, cur, dir)
	b.moveToOffset(next, extend, ui.TextDownstream)
}

func (b *editorBinding) moveVertical(dir int, extend bool) {
	st := b.st
	b.ensureLayoutNow(false)
	curRect, ok := st.caretDocRect()
	if !ok {
		return
	}
	if !st.hasGoalX {
		st.goalX = curRect.X
		st.hasGoalX = true
	}

	// 1. 若当前片段有多视觉行且未到首/末行，优先在片段内部按视觉行上下移动。
	ei, fr := st.findFragmentForDocByte(st.sel.Head)
	if ei >= 0 && fr != nil && fr.layout != nil && len(fr.layout.Lines) > 1 {
		rIdx := fr.docByteToRune(st.sel.Head, false, 0)
		lnIdx := fr.layout.CaretLine(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
		targetLn := lnIdx + dir
		if targetLn >= 0 && targetLn < len(fr.layout.Lines) {
			line := fr.layout.Lines[targetLn]
			pos := fr.layout.PositionAt(st.goalX-fr.x, line.Y+line.Height/2)
			off := fr.runeToDocByte(pos.Index)
			b.applyVerticalTarget(off, extend, pos.Affinity)
			return
		}
	}

	// 2. 跨片段/跨块：沿文档 Y 轴探测紧邻的上一/下一可命中视觉行。
	targetY := curRect.Y - st.scrollY - max(10, curRect.H*0.6)
	if dir > 0 {
		targetY = curRect.Y - st.scrollY + curRect.H + max(10, curRect.H*0.6)
	}
	// 若跨过段间距仍落在同一字节，沿方向递进试探，避免停在段间空白。
	for step := range 8 {
		probeY := targetY + float32(dir*step*14)
		off, aff, hit := st.hitTestPoint(st.goalX, probeY)
		if hit && ((dir < 0 && off < st.sel.Head) || (dir > 0 && off > st.sel.Head)) {
			b.applyVerticalTarget(off, extend, aff)
			return
		}
	}
	if dir < 0 {
		b.applyVerticalTarget(0, extend, ui.TextDownstream)
	} else {
		// 对齐 Winc live_append_paragraph：文末为代码块/表格/分隔线且无下方空行时，按 ↓ 自动追加新段落逃出块。
		if !extend && !st.sourceMode && !st.locked && b.tryAppendBelowNonProse() {
			return
		}
		b.applyVerticalTarget(st.buf.Len(), extend, ui.TextDownstream)
	}
}

func (b *editorBinding) movePage(dir int, extend bool) {
	st := b.st
	b.ensureLayoutNow(false)
	pageH := max(120, st.viewportH-64)
	curRect, ok := st.caretDocRect()
	if !ok {
		return
	}
	if !st.hasGoalX {
		st.goalX = curRect.X
		st.hasGoalX = true
	}
	st.scrollY = clampF32(st.scrollY+float32(dir)*pageH, 0, st.maxScrollY())
	targetScreenY := clampF32(curRect.Y-st.scrollY+float32(dir)*pageH, 16, max(16, st.viewportH-16))
	if off, aff, hit := st.hitTestPoint(st.goalX, targetScreenY); hit {
		b.applyVerticalTarget(off, extend, aff)
	}
}

func (b *editorBinding) applyVerticalTarget(off int, extend bool, aff ui.TextAffinity) {
	st := b.st
	savedGoalX := st.goalX
	off = st.buf.SnapToRuneBoundary(max(0, min(off, st.buf.Len())), false)
	if extend {
		st.sel.Head = off
	} else {
		st.sel = text.Caret(off)
	}
	st.affinity = aff
	st.goalX = savedGoalX
	st.hasGoalX = true
	st.laidValid = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

// ---- 结构化回车、Tab、格式化、插入、删除、剪贴板与撤销重做 ----

func (b *editorBinding) handleEnter(shift, cmd, alt bool) {
	st := b.st
	if st.locked || st.buf == nil {
		return
	}
	beforeSel := st.sel
	if st.sourceMode || st.isParsePending() {
		if cmd || alt {
			return
		}
		b.insertPlainText("\n", text.MergeNone)
		return
	}

	res := markdown.EnterChanges(st.doc, &st.drift, st.buf, beforeSel, shift, cmd, alt)
	if !res.Handled {
		if !cmd && !alt {
			b.insertPlainText("\n", text.MergeNone)
		}
		return
	}
	if len(res.Changes) > 0 {
		b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   st.docPath,
			Changes:   res.Changes,
			BeforeSel: beforeSel,
			AfterSel:  res.AfterSel,
			Merge:     text.MergeNone,
		})
	} else {
		st.sel = clampSelection(res.AfterSel, st.buf)
		st.laidValid = false
	}
	if res.SoftBreak {
		st.recordSoftBreak(st.sel.Head)
	} else {
		st.clearSoftBreak()
	}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

func (b *editorBinding) handleTab(outdent bool) {
	st := b.st
	if st.locked || st.buf == nil {
		return
	}
	beforeSel := st.sel
	st.clearSoftBreak()

	var (
		changes []text.Change
		after   text.Selection
		handled bool
	)
	if !st.sourceMode && !st.isParsePending() {
		changes, after, handled = markdown.TabChanges(st.doc, &st.drift, st.buf, beforeSel, outdent)
	}
	if !handled {
		if outdent {
			return
		}
		b.insertPlainText("  ", text.MergeNone)
		return
	}
	if len(changes) > 0 {
		b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   st.docPath,
			Changes:   changes,
			BeforeSel: beforeSel,
			AfterSel:  after,
			Merge:     text.MergeNone,
		})
	} else if after != beforeSel {
		st.sel = clampSelection(after, st.buf)
		st.laidValid = false
	}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

func (b *editorBinding) applyFormatToggle(mark string) bool {
	st := b.st
	if st.locked || st.buf == nil {
		return true
	}
	b.wakeForKey()
	st.clearSoftBreak()
	beforeSel := st.sel
	changes, after, ok := markdown.FormatToggleChanges(st.buf, beforeSel, mark)
	if !ok {
		return true
	}
	if len(changes) > 0 {
		b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   st.docPath,
			Changes:   changes,
			BeforeSel: beforeSel,
			AfterSel:  after,
			Merge:     text.MergeNone,
		})
	} else {
		st.sel = clampSelection(after, st.buf)
		st.laidValid = false
	}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}

func (b *editorBinding) applyInsertLink() bool {
	st := b.st
	if st.locked || st.buf == nil {
		return true
	}
	b.wakeForKey()
	st.clearSoftBreak()
	beforeSel := st.sel
	changes, after, ok := markdown.InsertLinkChanges(st.buf, beforeSel)
	if !ok {
		return true
	}
	if len(changes) > 0 {
		b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   st.docPath,
			Changes:   changes,
			BeforeSel: beforeSel,
			AfterSel:  after,
			Merge:     text.MergeNone,
		})
	}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}

func (b *editorBinding) tryDeleteTableRow() bool {
	st := b.st
	if st.sourceMode || st.doc == nil || st.buf == nil {
		return false
	}
	sMin := st.sel.Min()
	lf, ok := markdown.FindLeafAt(st.doc, &st.drift, st.buf, sMin)
	if !ok || lf.Kind != markdown.LeafTable || sMin < lf.Start || sMin > lf.End {
		return false
	}
	src := st.snapText()
	tblSrc := src[lf.Start:lf.End]
	updated, newCaret, ok := markdown.TableChange(tblSrc, sMin-lf.Start, markdown.TableDeleteRow)
	if !ok {
		return false
	}
	beforeSel := st.sel
	changes := []text.Change{{Start: lf.Start, End: lf.End, Insert: updated}}
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   st.docPath,
		Changes:   changes,
		BeforeSel: beforeSel,
		AfterSel:  text.Caret(lf.Start + newCaret),
		Merge:     text.MergeNone,
	})
	st.clearSoftBreak()
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}

func (b *editorBinding) tryAppendBelowNonProse() bool {
	st := b.st
	if st.doc == nil || st.buf == nil || len(st.doc.Blocks) == 0 {
		return false
	}
	lastBlk := st.doc.Blocks[len(st.doc.Blocks)-1]
	switch lastBlk.Kind {
	case markdown.BlockCode, markdown.BlockMath, markdown.BlockTable, markdown.BlockRule, markdown.BlockHTML, markdown.BlockFrontmatter:
	default:
		return false
	}
	src := st.snapText()
	if strings.HasSuffix(src, "\n\n") {
		return false
	}
	ins := "\n\n"
	if strings.HasSuffix(src, "\n") {
		ins = "\n"
	}
	end := len(src)
	beforeSel := st.sel
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   st.docPath,
		Changes:   []text.Change{{Start: end, End: end, Insert: ins}},
		BeforeSel: beforeSel,
		AfterSel:  text.Caret(end + len(ins)),
		Merge:     text.MergeNone,
	})
	st.clearSoftBreak()
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}

func (b *editorBinding) insertPlainText(ins string, merge text.MergeKind) {
	st := b.st
	if st.locked || st.buf == nil {
		return
	}
	// 先将外部剪贴板/输入文本统一归一化为 LF，确保 AfterSel 与底层 text.ApplyChanges 写入长度严格一致。
	ins = text.NormalizeNewlines(ins)
	beforeSel := st.sel
	var (
		changes []text.Change
		after   text.Selection
	)
	if !st.sourceMode && !st.isParsePending() && st.doc != nil && beforeSel.Empty() {
		changes, after = markdown.InsertTextChanges(st.doc, &st.drift, st.buf, beforeSel, ins, st.isSoftBreakAt(beforeSel.Head))
	} else {
		s0, e0 := beforeSel.Min(), beforeSel.Max()
		changes = []text.Change{{Start: s0, End: e0, Insert: ins}}
		after = text.Caret(s0 + len(ins))
	}
	st.clearSoftBreak()
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   st.docPath,
		Changes:   changes,
		BeforeSel: beforeSel,
		AfterSel:  after,
		Merge:     merge,
	})
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

func (b *editorBinding) deleteStep(forward, word, toLineEdge bool) {
	st := b.st
	if st.locked || st.buf == nil {
		return
	}
	src := st.snapText()
	beforeSel := st.sel
	st.clearSoftBreak()

	// 所见即所得模式下单步退格/前向删除直接把空选区交给 markdown.DeleteChanges，
	// 完整走 Winc 块标记剥离、段落合并、围栏保护与空行回收路径。
	if !st.sourceMode && !st.isParsePending() && st.doc != nil && beforeSel.Empty() && !word && !toLineEdge {
		changes, after := markdown.DeleteChanges(st.doc, &st.drift, st.buf, beforeSel, forward)
		if len(changes) > 0 {
			merge := text.MergeDelete
			if len(changes) > 1 || changes[0].Insert != "" || (changes[0].End-changes[0].Start) > 4 {
				merge = text.MergeNone
			}
			b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
				DocPath:   st.docPath,
				Changes:   changes,
				BeforeSel: beforeSel,
				AfterSel:  after,
				Merge:     merge,
			})
		} else if after != beforeSel {
			st.sel = clampSelection(after, st.buf)
			st.laidValid = false
		} else {
			return
		}
		st.hasGoalX = false
		b.ensureLayoutNow(true)
		st.scrollCaretIntoView()
		b.repaint()
		return
	}

	targetSel := beforeSel
	merge := text.MergeDelete
	if beforeSel.Empty() {
		cur := beforeSel.Head
		var other int
		switch {
		case toLineEdge:
			ls, le := lineBoundsAtByte(src, cur)
			if forward {
				other = le
			} else {
				other = ls
			}
			merge = text.MergeNone
		case word:
			if forward {
				other = markdown.WordBoundary(st.buf, cur, +1)
			} else {
				other = markdown.WordBoundary(st.buf, cur, -1)
			}
			merge = text.MergeNone
		default:
			if forward {
				other = stepRuneByte(src, cur, +1)
			} else {
				other = stepRuneByte(src, cur, -1)
			}
		}
		if other == cur {
			return
		}
		if forward {
			targetSel = text.Selection{Anchor: cur, Head: other}
		} else {
			targetSel = text.Selection{Anchor: other, Head: cur}
		}
	} else {
		merge = text.MergeNone
	}

	var (
		changes []text.Change
		after   text.Selection
	)
	if !st.sourceMode && st.doc != nil {
		changes, after = markdown.DeleteChanges(st.doc, &st.drift, st.buf, targetSel, forward)
	} else {
		s0, e0 := targetSel.Min(), targetSel.Max()
		changes = []text.Change{{Start: s0, End: e0, Insert: ""}}
		after = text.Caret(s0)
	}
	if len(changes) == 0 {
		return
	}
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   st.docPath,
		Changes:   changes,
		BeforeSel: beforeSel,
		AfterSel:  after,
		Merge:     merge,
	})
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

func (b *editorBinding) cmdSelectAll() {
	st := b.st
	if st.buf == nil {
		return
	}
	if st.composing {
		b.commitComposingAsIs(false)
	}
	b.touchInput(true)
	st.active = true
	st.sel = text.Selection{Anchor: 0, Head: st.buf.Len()}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	st.laidValid = false
	b.ensureLayoutNow(false)
	b.repaint()
}

func (b *editorBinding) cmdCopy() {
	st := b.st
	if st.composing || st.buf == nil || st.sel.Empty() || b.ctx == nil {
		return
	}
	b.ctx.Clipboard().SetText(st.buf.Slice(st.sel.Min(), st.sel.Max()))
}

func (b *editorBinding) cmdCut() {
	st := b.st
	if st.locked || st.composing || st.buf == nil || st.sel.Empty() || b.ctx == nil {
		return
	}
	b.cmdCopy()
	b.touchInput(true)
	b.deleteStep(false, false, false)
}

func (b *editorBinding) cmdPaste() {
	st := b.st
	if st.locked || st.buf == nil || b.ctx == nil {
		return
	}
	if st.composing {
		b.commitComposingAsIs(false)
	}
	clip := b.ctx.Clipboard().Text()
	if clip == "" {
		return
	}
	b.touchInput(true)
	st.active = true
	b.insertPlainText(clip, text.MergeNone)
}

func (b *editorBinding) cmdUndo() {
	st := b.st
	if st.locked || st.buf == nil || st.composing {
		return
	}
	b.touchInput(true)
	st.active = true
	b.proj.ctrl.Dispatch(app.UndoDocCmd{DocPath: st.docPath})
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

func (b *editorBinding) cmdRedo() {
	st := b.st
	if st.locked || st.buf == nil || st.composing {
		return
	}
	b.touchInput(true)
	st.active = true
	b.proj.ctrl.Dispatch(app.RedoDocCmd{DocPath: st.docPath})
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
}

// ---- 文本边界工具 ----

func lineBoundsAtByte(src string, off int) (int, int) {
	off = max(0, min(off, len(src)))
	start := strings.LastIndexByte(src[:off], '\n') + 1
	end := len(src)
	if rel := strings.IndexByte(src[off:], '\n'); rel >= 0 {
		end = off + rel
	}
	return start, end
}

func stepRuneByte(src string, off, dir int) int {
	off = max(0, min(off, len(src)))
	if dir < 0 {
		if off <= 0 {
			return 0
		}
		_, sz := utf8.DecodeLastRuneInString(src[:off])
		return max(0, off-max(1, sz))
	}
	if off >= len(src) {
		return len(src)
	}
	_, sz := utf8.DecodeRuneInString(src[off:])
	return min(len(src), off+max(1, sz))
}
