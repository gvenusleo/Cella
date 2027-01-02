package view

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// visibleEntryRange 二分查找与视口 [scrollY-pad, scrollY+viewportH+pad] 相交的顶层块切片范围。
func (st *editorSession) visibleEntryRange(pad float32) (int, int) {
	n := len(st.laid)
	if n == 0 {
		return 0, 0
	}
	top := st.scrollY - pad
	bot := st.scrollY + st.viewportH + pad

	first, _ := slices.BinarySearchFunc(st.laid, top, func(e laidEntry, target float32) int {
		if e.y+e.block.height < target {
			return -1
		}
		return 1
	})
	last := first
	for last < n && st.laid[last].y <= bot {
		last++
	}
	return first, last
}

// docByteToRune 将绝对 Buffer 字节偏移映射为片段内的 rune 索引。
func (fr *laidFragment) docByteToRune(docByte int, composing bool, preeditSelEnd int) int {
	if composing && fr.gapPreeditE > fr.gapPreeditS && docByte == fr.docStart+fr.srcMap.SourceAt(fr.gapPreeditS) {
		return byteToRuneIndex(fr.text, min(fr.gapPreeditS+preeditSelEnd, fr.gapPreeditE))
	}
	rel := max(0, min(docByte-fr.docStart, fr.docEnd-fr.docStart))
	tByte := fr.srcMap.TextAt(rel, len(fr.text))
	return byteToRuneIndex(fr.text, tByte)
}

// runeToDocByte 将片段内 rune 索引反向映射为绝对 Buffer 字节偏移。
func (fr *laidFragment) runeToDocByte(runeIdx int) int {
	tByte := runeToByteIndex(fr.text, runeIdx)
	rel := fr.srcMap.SourceAt(tByte)
	return max(fr.docStart, min(fr.docStart+rel, fr.docEnd))
}

// findFragmentForDocByte 返回包含或最接近给定 Buffer 字节偏移的顶层块索引与片段指针。
func (st *editorSession) findFragmentForDocByte(docByte int) (entryIdx int, frag *laidFragment) {
	ei, _, fr := st.findFragmentForDocByteIdx(docByte)
	return ei, fr
}

func (st *editorSession) findFragmentForDocByteIdx(docByte int) (entryIdx, fragIdx int, frag *laidFragment) {
	if len(st.laid) == 0 {
		return -1, -1, nil
	}
	bestEntry := -1
	bestFragIdx := -1
	bestDist := int(^uint(0) >> 1)
	var bestFrag *laidFragment

	for i, ent := range st.laid {
		if docByte >= ent.block.docStart && docByte <= ent.block.docEnd {
			for k := range ent.block.frags {
				fr := &ent.block.frags[k]
				if docByte >= fr.docStart && docByte <= fr.docEnd {
					return i, k, fr
				}
				d := distToRange(docByte, fr.docStart, fr.docEnd)
				if d < bestDist {
					bestDist = d
					bestEntry = i
					bestFragIdx = k
					bestFrag = fr
				}
			}
		}
		if len(ent.block.frags) > 0 {
			d := distToRange(docByte, ent.block.docStart, ent.block.docEnd)
			if d < bestDist {
				bestDist = d
				bestEntry = i
				if docByte < ent.block.docStart {
					bestFragIdx = 0
					bestFrag = &ent.block.frags[0]
				} else {
					bestFragIdx = len(ent.block.frags) - 1
					bestFrag = &ent.block.frags[bestFragIdx]
				}
			}
		}
	}
	return bestEntry, bestFragIdx, bestFrag
}

func distToRange(v, lo, hi int) int {
	if v < lo {
		return lo - v
	}
	if v > hi {
		return v - hi
	}
	return 0
}

// caretDocRect 计算当前光标（或 IME 组字内部光标）在文档坐标系下的矩形（已扣减所属宽表的水平滚动量）。
func (st *editorSession) caretDocRect() (ui.Rect, bool) {
	r, _, _, ok := st.caretDocRectWithClip()
	return r, ok
}

func (st *editorSession) caretDocRectWithClip() (rect ui.Rect, hasClip bool, clipRect ui.Rect, ok bool) {
	targetByte := st.sel.Head
	if st.composing {
		targetByte = st.replaceOriginSel.Min()
	}
	ei, fi, fr := st.findFragmentForDocByteIdx(targetByte)
	if ei < 0 || fr == nil || fr.layout == nil {
		return ui.Rect{}, false, ui.Rect{}, false
	}
	rIdx := fr.docByteToRune(targetByte, st.composing, st.preeditSel[1])
	cx, cy, ch := fr.layout.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
	if ch <= 0 {
		// MyGo 空布局 CaretAt 返回 (0,0,0)，按规范回退到片段行高。
		ch = fr.lineHeight
	}
	ent := st.laid[ei]
	var sx float32
	if sc, inSc := ent.block.scrollerForFrag(fi); inSc {
		sx = st.tableScrollOffset(sc)
		hasClip = true
		clipRect = ui.Rect{
			X: sc.viewRect.X,
			Y: ent.y + sc.viewRect.Y,
			W: sc.viewRect.W,
			H: sc.viewRect.H,
		}
	}
	return ui.Rect{
		X: fr.x + cx - sx,
		Y: ent.y + fr.y + cy,
		W: 2.0,
		H: ch,
	}, hasClip, clipRect, true
}

// hitTestPoint 将视口相对坐标 (vx, vy) 命中为精确的 Buffer 字节偏移与视觉亲和边 Affinity。
func (st *editorSession) hitTestPoint(vx, vy float32) (docByte int, aff ui.TextAffinity, ok bool) {
	if len(st.laid) == 0 {
		return 0, ui.TextDownstream, false
	}
	docY := vy + st.scrollY

	// 定位最接近 docY 的顶层块。
	idx, _ := slices.BinarySearchFunc(st.laid, docY, func(e laidEntry, target float32) int {
		if e.y+e.block.height < target {
			return -1
		}
		return 1
	})
	if idx >= len(st.laid) {
		idx = len(st.laid) - 1
	}
	if idx > 0 && docY < st.laid[idx].y {
		prev := st.laid[idx-1]
		if docY-(prev.y+prev.block.height) < st.laid[idx].y-docY {
			idx--
		}
	}

	ent := st.laid[idx]
	if len(ent.block.frags) == 0 {
		return ent.block.docStart, ui.TextDownstream, true
	}

	// 在块内寻找最接近 (vx, docY - ent.y) 的片段（兼顾多列单元格、宽表水平滚动与多行代码）。
	localY := docY - ent.y
	bestIdx := 0
	bestScore := float32(1e30)
	var bestAdjX float32
	for i := range ent.block.frags {
		fr := &ent.block.frags[i]
		adjX := vx
		if sc, inSc := ent.block.scrollerForFrag(i); inSc {
			clampedVX := clampF32(vx, sc.viewRect.X, sc.viewRect.X+sc.viewRect.W)
			adjX = clampedVX + st.tableScrollOffset(sc)
		}
		dy := float32(0)
		if localY < fr.y {
			dy = fr.y - localY
		} else if localY > fr.y+fr.h {
			dy = localY - (fr.y + fr.h)
		}
		dx := float32(0)
		if adjX < fr.x {
			dx = fr.x - adjX
		} else if adjX > fr.x+fr.w {
			dx = adjX - (fr.x + fr.w)
		}
		score := dy*1000 + dx
		if score < bestScore {
			bestScore = score
			bestIdx = i
			bestAdjX = adjX
		}
	}

	fr := &ent.block.frags[bestIdx]
	if fr.layout == nil {
		return fr.docStart, ui.TextDownstream, true
	}
	pos := fr.layout.PositionAt(bestAdjX-fr.x, localY-fr.y)
	return fr.runeToDocByte(pos.Index), pos.Affinity, true
}

// hitTestTableScroller 返回视口坐标 (vx, vy) 命中的可横向滚动表格（含其底部滚动条区域）。
func (st *editorSession) hitTestTableScroller(vx, vy float32) (tableScroller, bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return tableScroller{}, false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, sc := range ent.block.scrollers {
			top := ent.y + sc.viewRect.Y
			bot := ent.y + sc.barRect.Y + sc.barRect.H + 4
			if vx >= sc.viewRect.X && vx <= sc.viewRect.X+sc.viewRect.W && docY >= top && docY <= bot {
				return sc, true
			}
		}
	}
	return tableScroller{}, false
}

// hitTestTableBar 检查视口坐标是否命中任意可见宽表的底部水平滚动条轨道。
func (st *editorSession) hitTestTableBar(vx, vy float32) (sc tableScroller, thumb ui.Rect, trackSpan float32, ok bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return tableScroller{}, ui.Rect{}, 0, false
	}
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		blkY := ent.y - st.scrollY
		for _, cand := range ent.block.scrollers {
			barTop := blkY + cand.barRect.Y - 3
			barBot := blkY + cand.barRect.Y + cand.barRect.H + 3
			if vx >= cand.barRect.X && vx <= cand.barRect.X+cand.barRect.W && vy >= barTop && vy <= barBot {
				th, span, vis := st.tableThumbRect(cand, blkY)
				if vis {
					return cand, th, span, true
				}
			}
		}
	}
	return tableScroller{}, ui.Rect{}, 0, false
}

// hitTestFrontmatterToggle 检查视口坐标是否命中文档顶部属性区的折叠/展开标题行。
func (st *editorSession) hitTestFrontmatterToggle(vx, vy float32) bool {
	if st.sourceMode || len(st.laid) == 0 {
		return false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		if !ent.block.hasFMToggle {
			continue
		}
		r := ent.block.fmToggle
		r.Y += ent.y
		if vx >= r.X && vx <= r.X+r.W && docY >= r.Y && docY <= r.Y+r.H {
			return true
		}
	}
	return false
}

// hitTestCodeCard 报告视口坐标是否悬停在任意可见代码块卡片上（供语言角标仅悬停显现）。
func (st *editorSession) hitTestCodeCard(vx, vy float32) bool {
	if st.sourceMode || len(st.laid) == 0 {
		return false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, sh := range ent.block.shapes {
			if sh.kind != shapeCodeCard || sh.label == "" {
				continue
			}
			r := sh.rect
			r.Y += ent.y
			if vx >= r.X && vx <= r.X+r.W && docY >= r.Y && docY <= r.Y+r.H {
				return true
			}
		}
	}
	return false
}

// hitTestTaskCheckbox 检查视口坐标是否命中任意可见任务复选框。
func (st *editorSession) hitTestTaskCheckbox(vx, vy float32) (taskHitArea, bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return taskHitArea{}, false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, tk := range ent.block.tasks {
			r := tk.rect
			r.Y += ent.y
			// 扩大 3 DIP 触控舒适热区。
			if vx >= r.X-3 && vx <= r.X+r.W+3 && docY >= r.Y-3 && docY <= r.Y+r.H+3 {
				return tk, true
			}
		}
	}
	return taskHitArea{}, false
}

// scrollTableCaretIntoView 若光标位于可横向滚动的宽表内，将活动单元格平滑滚入表格可视区。
func (st *editorSession) scrollTableCaretIntoView() {
	targetByte := st.sel.Head
	if st.composing {
		targetByte = st.replaceOriginSel.Min()
	}
	if ei, fi, fr := st.findFragmentForDocByteIdx(targetByte); ei >= 0 && fr != nil && fr.layout != nil {
		if sc, inSc := st.laid[ei].block.scrollerForFrag(fi); inSc {
			rIdx := fr.docByteToRune(targetByte, st.composing, st.preeditSel[1])
			cx, _, _ := fr.layout.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
			rawX := fr.x + cx
			sx := st.tableScrollOffset(sc)
			pad := float32(28)
			if rawX < sc.viewRect.X+sx+pad {
				st.setTableScrollOffset(sc, rawX-sc.viewRect.X-pad)
			} else if rawX+2 > sc.viewRect.X+sx+sc.viewRect.W-pad {
				st.setTableScrollOffset(sc, rawX+2-sc.viewRect.X-sc.viewRect.W+pad)
			}
		}
	}
}

// scrollCaretIntoView 在键盘导航或输入后确保光标位于可视区域内（含宽表水平滚入可视区）。
func (st *editorSession) scrollCaretIntoView() {
	st.scrollTableCaretIntoView()

	r, ok := st.caretDocRect()
	if !ok || st.viewportH <= 0 {
		return
	}
	margin := float32(48)
	if r.Y < st.scrollY+margin {
		st.scrollY = clampF32(r.Y-margin, 0, st.maxScrollY())
	} else if r.Y+r.H > st.scrollY+st.viewportH-margin {
		st.scrollY = clampF32(r.Y+r.H-st.viewportH+margin, 0, st.maxScrollY())
	}
}

// scrollCaretToBand 将光标所在行滚动到视口上方指定比例位置（如 0.22），用于全文搜索、反链与大纲跳转。
func (st *editorSession) scrollCaretToBand(topFrac float32) {
	st.scrollTableCaretIntoView()
	r, ok := st.caretDocRect()
	if !ok || st.viewportH <= 0 {
		return
	}
	targetY := r.Y - st.viewportH*clampF32(topFrac, 0.08, 0.5)
	st.scrollY = clampF32(targetY, 0, st.maxScrollY())
}
