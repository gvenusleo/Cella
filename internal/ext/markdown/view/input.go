package view

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const (
	formatImageJPEG transfer.Format = "image/jpeg"
	formatImageWebP transfer.Format = "image/webp"
	formatImageGIF  transfer.Format = "image/gif"
)

// editorBinding 将单个挂载的 Markdown 画布元素与其宿主控制器、投影和编辑器会话绑定。
type editorBinding struct {
	proj                *cellaProjAdapter
	st                  *editorSession
	canvasEl            ui.Element
	ctx                 *ui.Context
	tableBarSig         *ui.Signal[tableToolbarState]
	wikiSuggestSig      *ui.Signal[wikiSuggestState]
	lastTableBar        tableToolbarState
	lastVisibleImgs     []string
	lastVisibleAssetGen uint64
}

// syncNow 立即将控制器会话最新 Buffer/事务同步到当前编辑器会话（在批处理事件内保障后续布局与命令零滞后）。
func (b *editorBinding) syncNow() {
	if b.proj == nil || b.proj.ctrl == nil || b.st == nil {
		return
	}
	if sess := b.proj.ctrl.Session(b.st.docPath); sess != nil {
		b.st.syncFromSession(sess, b.proj.ctrl.VaultGen())
	}
}

// scheduleVisibleImages 仅在非 Draw 阶段检查当前视口可见图片：
// 1. 更新本窗格可见图片集合供 LRU 优先避开在屏图片；
// 2. 若其他窗格已完成该图解码但本窗格仍缓存旧 loading 排版，立即刷新本窗格排版；
// 3. 仅当可见图片列表或失效代际变化时按需发起后台解码，杜绝超过 64 MiB 内存预算时的无限抖动循环。
func (b *editorBinding) scheduleVisibleImages() {
	if b.st == nil || b.st.closed || b.st.images == nil || b.proj == nil || b.proj.ctrl == nil {
		return
	}
	refs := b.st.visibleImages()
	paths := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.state != imageFailed {
			paths = append(paths, ref.relPath)
		}
	}
	b.st.images.setSessionVisible(b.st, paths)

	if b.st.images.needsLayoutRefresh(refs) {
		b.lastVisibleImgs = nil
		b.st.onImageAssetUpdated(true)
		return
	}

	invGen := b.st.images.invalidationGen
	if invGen == b.lastVisibleAssetGen && slices.Equal(paths, b.lastVisibleImgs) {
		return
	}
	b.lastVisibleAssetGen = invGen
	b.lastVisibleImgs = paths
	if len(paths) > 0 {
		b.st.images.requestVisible(b.proj.ctrl, b.st, paths)
	}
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
	b.syncTableToolbar()
	b.syncWikiSuggest()
	if pp := b.proj.proj.Pane(b.st.paneID); pp != nil && pp.CursorByte.Peek() != b.st.sel.Head {
		pp.CursorByte.Set(b.st.sel.Head)
	}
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
		if b.proj.proj.ActivePaneID.Peek() != st.paneID {
			b.proj.ctrl.Dispatch(app.FocusPaneCmd{PaneID: st.paneID})
		}
		st.pendingJumpActive = false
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

		// 1d. 命中顶部只读 Frontmatter 属性区内的链接：站内链接支持单击或 ⌘+单击，外链需 ⌘+单击。
		if ev.Clicks == 1 && (ev.Mods == 0 || ev.Mods == ui.Cmd) {
			if fl, ok := st.hitTestFrontmatterLink(ev.X, ev.Y); ok {
				if !ext.IsExternalURL(fl.target) || ev.Mods&ui.Cmd != 0 {
					if st.composing {
						b.commitComposingAsIs(false)
					}
					b.activateLink(fl)
					return
				}
			}
		}

		// 1e. ⌘/Ctrl + 单击正文或表格链接：执行跳转或未解析双链独占建档，不进入拖选。
		if ev.Clicks == 1 && ev.Mods&ui.Cmd != 0 {
			if bl, ok := st.hitTestBodyLink(ev.X, ev.Y); ok {
				if st.composing {
					b.commitComposingAsIs(false)
				}
				b.activateLink(bl)
				return
			}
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
		st.pendingJumpActive = false
		b.scheduleVisibleImages()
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
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes:      []text.Change{{Start: tk.srcOff, End: tk.srcOff + 3, Insert: repl}},
		BeforeSel:    st.sel,
		AfterSel:     st.sel,
		Merge:        text.MergeNone,
	})
}

// ---- 键盘导航、基础文本编辑与编辑命令 ----

func (b *editorBinding) handleKey(ev ui.KeyEvent) bool {
	st := b.st
	if st.buf == nil {
		return false
	}
	st.pendingJumpActive = false
	// IME 组字进行中：仅拦截 Esc 回滚，其余按键交由系统输入法处理。
	if st.composing {
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			b.cancelComposing()
			return true
		}
		return false
	}

	// [[ 双链模糊补全浮层展开时优先承接 ↑/↓/Enter/Tab/Esc（不抢焦点、不阻断正常打字）。
	if b.handleWikiSuggestKey(ev) {
		return true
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
	case cmdOnly && ev.Key == ui.KeyEnter:
		if lk, ok := st.linkAtCaret(); ok {
			return b.activateLink(lk)
		}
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

	// 1. 若当前片段有多视觉行且未到首/末行，优先在片段内部按视觉行上下移动（跳过展开态图片下方的纯 \uFFFC 预览行）。
	ei, fi, fr := st.findFragmentForDocByteIdx(st.sel.Head)
	if ei >= 0 && fr != nil && fr.layout != nil && len(fr.layout.Lines) > 1 {
		rIdx := fr.docByteToRune(st.sel.Head, false, 0)
		lnIdx := fr.layout.CaretLine(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
		targetLn := lnIdx + dir
		for targetLn >= 0 && targetLn < len(fr.layout.Lines) && isPureObjectLine(fr, fr.layout.Lines[targetLn].Start, fr.layout.Lines[targetLn].End) {
			targetLn += dir
		}
		if targetLn >= 0 && targetLn < len(fr.layout.Lines) {
			line := fr.layout.Lines[targetLn]
			pos := fr.layout.PositionAt(st.goalX-fr.x, line.Y+line.Height/2)
			off := fr.runeToDocByte(pos.Index)
			if (dir > 0 && off > st.sel.Head) || (dir < 0 && off < st.sel.Head) {
				b.applyVerticalTarget(off, extend, pos.Affinity)
				return
			}
		}
	}

	// 2. 跨片段/跨块：直接沿已排版块序列寻找紧邻的上一/下一视觉行片段（不受高图或块间距高度限制，并按 goalX 对齐表格列）。
	if off, aff, hit := st.findAdjacentVerticalTarget(ei, fi, curRect, dir, st.goalX); hit {
		b.applyVerticalTarget(off, extend, aff)
		return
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

func isPureObjectLine(fr *laidFragment, start, end int) bool {
	if fr == nil || fr.layout == nil {
		return false
	}
	hasObj := false
	for idx := start; idx < end && idx < len(fr.layout.Runes); idx++ {
		r := fr.layout.Runes[idx]
		switch r {
		case '\uFFFC':
			hasObj = true
		case '\n', '\r', ' ', '\t':
		default:
			return false
		}
	}
	return hasObj
}

func (st *editorSession) findAdjacentVerticalTarget(curEI, curFI int, curRect ui.Rect, dir int, goalX float32) (int, ui.TextAffinity, bool) {
	if len(st.laid) == 0 {
		return 0, ui.TextDownstream, false
	}
	curY := curRect.Y
	if curEI >= 0 && curEI < len(st.laid) && curFI >= 0 && curFI < len(st.laid[curEI].block.frags) {
		curY = st.laid[curEI].y + st.laid[curEI].block.frags[curFI].y
	}

	type cand struct {
		ei, fi int
		fy     float32
		fx     float32
		fw     float32
	}
	bestRowY := float32(0)
	hasRow := false
	var rowCands []cand

	for ei, ent := range st.laid {
		for fi := range ent.block.frags {
			if ei == curEI && fi == curFI {
				continue
			}
			f := &ent.block.frags[fi]
			if f.isFence || f.layout == nil {
				continue
			}
			fy := ent.y + f.y
			if dir > 0 {
				if fy <= curY+1 || f.docEnd <= st.sel.Head {
					continue
				}
				if !hasRow || fy < bestRowY-4 {
					bestRowY = fy
					hasRow = true
					rowCands = rowCands[:0]
				} else if fy > bestRowY+4 {
					continue
				}
			} else {
				if fy >= curY-1 || f.docStart >= st.sel.Head {
					continue
				}
				if !hasRow || fy > bestRowY+4 {
					bestRowY = fy
					hasRow = true
					rowCands = rowCands[:0]
				} else if fy < bestRowY-4 {
					continue
				}
			}
			var sx float32
			if sc, inSc := ent.block.scrollerForFrag(fi); inSc {
				sx = st.tableScrollOffset(sc)
			}
			rowCands = append(rowCands, cand{ei: ei, fi: fi, fy: fy, fx: f.x - sx, fw: f.w})
		}
	}
	if !hasRow || len(rowCands) == 0 {
		return 0, ui.TextDownstream, false
	}

	// 同行存在多个片段（例如表格多列）时，选择横向最接近 goalX 的片段。
	best := rowCands[0]
	bestDist := horizDistToRange(goalX, best.fx, best.fx+best.fw)
	for _, c := range rowCands[1:] {
		if d := horizDistToRange(goalX, c.fx, c.fx+c.fw); d < bestDist {
			best = c
			bestDist = d
		}
	}
	f := &st.laid[best.ei].block.frags[best.fi]
	if len(f.layout.Lines) == 0 {
		if dir > 0 {
			return f.docStart, ui.TextDownstream, true
		}
		return f.docEnd, ui.TextDownstream, true
	}
	lnIdx := 0
	if dir < 0 {
		lnIdx = len(f.layout.Lines) - 1
	}
	line := f.layout.Lines[lnIdx]
	pos := f.layout.PositionAt(goalX-best.fx, line.Y+line.Height/2)
	off := f.runeToDocByte(pos.Index)
	if (dir > 0 && off <= st.sel.Head) || (dir < 0 && off >= st.sel.Head) {
		if dir > 0 {
			return f.docStart, ui.TextDownstream, f.docStart > st.sel.Head
		}
		return f.docEnd, ui.TextDownstream, f.docEnd < st.sel.Head
	}
	return off, pos.Affinity, true
}

func horizDistToRange(x, lo, hi float32) float32 {
	if x < lo {
		return lo - x
	}
	if x > hi {
		return x - hi
	}
	return 0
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
			OriginPaneID: st.paneID,
			DocPath:      st.docPath,
			Changes:      res.Changes,
			BeforeSel:    beforeSel,
			AfterSel:     res.AfterSel,
			Merge:        text.MergeNone,
		})
		b.syncNow()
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
			OriginPaneID: st.paneID,
			DocPath:      st.docPath,
			Changes:      changes,
			BeforeSel:    beforeSel,
			AfterSel:     after,
			Merge:        text.MergeNone,
		})
		b.syncNow()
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
			OriginPaneID: st.paneID,
			DocPath:      st.docPath,
			Changes:      changes,
			BeforeSel:    beforeSel,
			AfterSel:     after,
			Merge:        text.MergeNone,
		})
		b.syncNow()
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
			OriginPaneID: st.paneID,
			DocPath:      st.docPath,
			Changes:      changes,
			BeforeSel:    beforeSel,
			AfterSel:     after,
			Merge:        text.MergeNone,
		})
		b.syncNow()
	}
	st.affinity = ui.TextDownstream
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}

func (b *editorBinding) tryDeleteTableRow() bool {
	return b.applyTableChange(markdown.TableDeleteRow)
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
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes:      []text.Change{{Start: end, End: end, Insert: ins}},
		BeforeSel:    beforeSel,
		AfterSel:     text.Caret(end + len(ins)),
		Merge:        text.MergeNone,
	})
	b.syncNow()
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
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes:      changes,
		BeforeSel:    beforeSel,
		AfterSel:     after,
		Merge:        merge,
	})
	b.syncNow()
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
				OriginPaneID: st.paneID,
				DocPath:      st.docPath,
				Changes:      changes,
				BeforeSel:    beforeSel,
				AfterSel:     after,
				Merge:        merge,
			})
			b.syncNow()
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
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes:      changes,
		BeforeSel:    beforeSel,
		AfterSel:     after,
		Merge:        merge,
	})
	b.syncNow()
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

func (b *editorBinding) canPaste() bool {
	if b.ctx == nil {
		return false
	}
	cb := b.ctx.Clipboard()
	for _, f := range cb.Formats() {
		switch f {
		case transfer.Text, transfer.FileList, transfer.PNG, formatImageJPEG, formatImageWebP, formatImageGIF:
			return true
		}
	}
	return cb.Text() != ""
}

func (b *editorBinding) cmdPaste() {
	st := b.st
	if st.locked || st.buf == nil || b.ctx == nil {
		return
	}
	if st.composing {
		b.commitComposingAsIs(false)
	}
	cb := b.ctx.Clipboard()
	// 严禁请求 transfer.URIList：只接受操作系统文件管理器提供的 transfer.FileList，防止恶意网页复制 file:// 或 UNC 路径诱导静默读取。
	hasFileList := slices.Contains(cb.Formats(), transfer.FileList)
	data := cb.Data(
		transfer.FileList,
		transfer.Text,
		transfer.PNG,
		formatImageJPEG,
		formatImageWebP,
		formatImageGIF,
	)

	var reloadGen uint64
	if sess := b.proj.ctrl.Session(st.docPath); sess != nil {
		reloadGen = sess.ReloadGen
	}

	// 剪贴板粘贴优先级对齐 Winc：1) 系统 FileList 中的单张本地图片文件 → 2) 纯文本 → 3) 位图图片字节。
	// 纯文本优先于位图，避免从浏览器/办公软件复制富文本时伴随预览位图被误存为图片。
	if hasFileList {
		if files, err := data.Files(); err == nil && len(files) == 1 {
			if ext, ok := supportedClipboardImageExt(files[0]); ok {
				alt := clipboardImageAltFromPath(files[0])
				b.touchInput(true)
				st.active = true
				b.proj.ctrl.Dispatch(app.PasteImageCmd{
					PaneID:            st.paneID,
					DocPath:           st.docPath,
					SessionID:         st.sessID,
					ExpectedRev:       st.buf.Revision(),
					HasExpectedRev:    true,
					ExpectedReloadGen: reloadGen,
					Sel:               st.sel,
					Ext:               ext,
					SourceFilePath:    files[0],
					FormatLink: func(docPath, savedPath string) string {
						return markdown.FormatImageLink(docPath, savedPath, alt)
					},
				})
				return
			}
		}
	}

	if rawText, err := data.Read(transfer.Text); err == nil && len(rawText) > 0 {
		b.touchInput(true)
		st.active = true
		b.insertPlainText(string(rawText), text.MergeNone)
		return
	}

	imageFormats := []struct {
		format transfer.Format
		ext    string
	}{
		{transfer.PNG, "png"},
		{formatImageJPEG, "jpg"},
		{formatImageWebP, "webp"},
		{formatImageGIF, "gif"},
	}
	for _, cand := range imageFormats {
		if imgBytes, err := data.Read(cand.format); err == nil && len(imgBytes) > 0 {
			b.touchInput(true)
			st.active = true
			b.proj.ctrl.Dispatch(app.PasteImageCmd{
				PaneID:            st.paneID,
				DocPath:           st.docPath,
				SessionID:         st.sessID,
				ExpectedRev:       st.buf.Revision(),
				HasExpectedRev:    true,
				ExpectedReloadGen: reloadGen,
				Sel:               st.sel,
				Ext:               cand.ext,
				Data:              imgBytes,
				FormatLink: func(docPath, savedPath string) string {
					return markdown.FormatImageLink(docPath, savedPath, "image")
				},
			})
			return
		}
	}

	if clip := cb.Text(); clip != "" {
		b.touchInput(true)
		st.active = true
		b.insertPlainText(clip, text.MergeNone)
	}
}

func (b *editorBinding) cmdUndo() {
	st := b.st
	if st.locked || st.buf == nil || st.composing {
		return
	}
	b.touchInput(true)
	st.active = true
	b.proj.ctrl.Dispatch(app.UndoDocCmd{OriginPaneID: st.paneID, DocPath: st.docPath})
	b.syncNow()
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
	b.proj.ctrl.Dispatch(app.RedoDocCmd{OriginPaneID: st.paneID, DocPath: st.docPath})
	b.syncNow()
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
