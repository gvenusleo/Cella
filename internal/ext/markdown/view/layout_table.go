package view

import (
	"math"
	"slices"

	"cella/internal/ext/markdown"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tableColumnWidths 对齐 Winc table.rs::column_widths：
// 先保留各列最小可读宽度，再将剩余空间在尚未达到自然宽度的列间平分；
// 若最小宽度之和仍大于可用宽度，则保持最小宽度并由外层启用表格横向滚动。
func tableColumnWidths(minW, maxW []float32, availW float32) []float32 {
	n := len(minW)
	out := make([]float32, n)
	var sumMax, sumMin float32
	for i := range n {
		sumMax += maxW[i]
		sumMin += minW[i]
	}
	if sumMax <= availW {
		copy(out, maxW)
		return out
	}
	room := availW - sumMin
	if room <= 0 {
		copy(out, minW)
		return out
	}
	grow := make([]float32, n)
	for i := range n {
		grow[i] = max(0, maxW[i]-minW[i])
	}
	slices.Sort(grow)
	var share float32
	for i, extra := range grow {
		share = room / float32(n-i)
		if share <= extra {
			break
		}
		room -= extra
	}
	for i := range n {
		out[i] = min(minW[i]+share, maxW[i])
	}
	return out
}

// tableBleed 对齐 Winc table.rs::table_bleed：顶层表格可向左右留白溢出，缩进表格（列表/引用内）左缘不动仅向右溢出。
func tableBleed(env *layoutEnv, x, width float32, depth int) (left, right float32) {
	margin := pagePadX / 2
	if depth == 0 && x <= env.colX+0.5 {
		left = max(0, x-margin)
	}
	right = max(0, env.viewportW-margin-(x+width))
	return left, right
}

// tablePlace 对齐 Winc table.rs::table_place：
// 1. totalW <= width 时按自然宽度靠左紧凑摆放；
// 2. 超出正文宽但在留白范围内时以正文栏为中心向两侧溢出；
// 3. 超出留白后占满可用宽度并开启单表独立横向滚动。
func tablePlace(x, width, bleedLeft, bleedRight, totalW float32) (tableX, viewW float32, scrollable bool) {
	if totalW <= width+0.5 {
		return x, totalW, false
	}
	extra := totalW - width
	if extra <= bleedLeft+bleedRight+0.5 {
		least := clampF32(extra-bleedRight, 0, bleedLeft)
		shift := float32(math.Round(float64(clampF32(extra/2, least, bleedLeft))))
		return x - shift, totalW, false
	}
	return x - bleedLeft, width + bleedLeft + bleedRight, true
}

func placeTableColumns(env *layoutEnv, minW, maxW []float32, x, width float32, depth int) (colWidths []float32, totalW, tableX, viewW float32, scrollable bool) {
	bleedL, bleedR := tableBleed(env, x, width, depth)
	availW := max(120, width+bleedL+bleedR-1)
	colWidths = tableColumnWidths(minW, maxW, availW)
	totalW = 1
	for _, w := range colWidths {
		totalW += w
	}
	tableX, viewW, scrollable = tablePlace(x, width, bleedL, bleedR, totalW)
	return colWidths, totalW, tableX, viewW, scrollable
}

type resolvedTableCell struct {
	inline   markdown.Inline
	spans    []ui.Span
	links    []fragLink
	docStart int
	docEnd   int
	gapFlag  bool
	gapOrigS int
	gapOrigE int
	gapPreS  int
	gapPreE  int
}

// layoutTableBlock 对齐 Winc 表格：14px 字体、11/7 留白、圆角外框 TableFrame、行间横线与淡色列间竖线、
// 窄表紧凑自然宽、宽表溢白与独立横向滚动、单元格空格边距与活动格局部 Reveal。
func layoutTableBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	numCols := len(blk.Aligns)
	for _, row := range blk.Rows {
		numCols = max(numCols, len(row.Cells))
	}
	if numCols == 0 || len(blk.Rows) == 0 {
		return layoutParagraphBlock(env, blk, x, width, depth, env.pal.Text)
	}

	fontSize := float32(14)
	lineH := fontSize * 1.5
	headSt := env.baseProseStyle(fontSize, 1.5, s.Semibold, env.pal.Text)
	bodySt := env.baseProseStyle(fontSize, 1.5, s.Regular, env.pal.Text)

	// 先解析每格最终显示的 Inline（含活动格局部 Reveal 与单元格首尾空格边距），再统一量测列宽边界。
	grid := make([][]resolvedTableCell, len(blk.Rows))
	minW := make([]float32, numCols)
	maxW := make([]float32, numCols)
	for rIdx, row := range blk.Rows {
		rowSt := bodySt
		if row.Header {
			rowSt = headSt
		}
		rawRow := safeSliceView(env.src, row.Start, row.End)
		cellSpans := markdown.SplitTableCellsForCols(rawRow, numCols)
		grid[rIdx] = make([]resolvedTableCell, numCols)

		for cIdx := range numCols {
			var base markdown.Inline
			if cIdx < len(row.Cells) {
				base = row.Cells[cIdx]
			}
			cStart, cEnd := row.End, row.End
			segStart, segEnd := row.End, row.End
			if cIdx < len(cellSpans) {
				cStart = row.Start + cellSpans[cIdx].ContentStart
				cEnd = row.Start + cellSpans[cIdx].ContentEnd
				segStart = row.Start + cellSpans[cIdx].SegStart
				segEnd = row.Start + cellSpans[cIdx].SegEnd
			}

			rc := resolveTableCell(env, cStart, cEnd, segStart, segEnd, base, fontSize)
			prepareInlineImageObjects(env, rc.inline, rc.spans, min(max(width, 160), 280), true)
			grid[rIdx][cIdx] = rc

			l := env.shaper(rc.spans, rowSt, 0)
			lineW := float32(math.Ceil(float64(l.Width)))
			if lineW > 0 {
				lineW += 2
			}
			floor := min(lineW, tableWrapMin)
			minW[cIdx] = max(minW[cIdx], floor+tableCellPadX*2)
			maxW[cIdx] = max(maxW[cIdx], lineW+tableCellPadX*2)
		}
	}
	for c := range numCols {
		minW[c] = max(minW[c], tableMinColW)
		maxW[c] = max(maxW[c], minW[c])
	}

	colWidths, totalW, tableX, viewW, scrollable := placeTableColumns(env, minW, maxW, x, width, depth)

	var (
		shapes []laidShape
		frags  []laidFragment
		curY   float32
	)

	for rIdx, row := range blk.Rows {
		rowSt := bodySt
		if row.Header {
			rowSt = headSt
		}

		rowStartFrag := len(frags)
		rowMaxH := lineH
		var rowImgShapes []laidShape
		cellX := tableX
		for cIdx := range numCols {
			cw := colWidths[cIdx]
			innerW := max(24, cw-tableCellPadX*2)
			align := s.Start
			if cIdx < len(blk.Aligns) {
				switch blk.Aligns[cIdx] {
				case markdown.AlignCenter:
					align = s.Center
				case markdown.AlignRight:
					align = s.End
				}
			}

			rc := grid[rIdx][cIdx]
			imgObjs := prepareInlineImageObjects(env, rc.inline, rc.spans, innerW, true)
			l := env.shaperWith(rc.spans, rowSt, ui.TextShape{Width: innerW, Align: align})
			frag := laidFragment{
				x:              cellX + tableCellPadX,
				y:              curY + tableCellPadY,
				w:              innerW,
				h:              max(lineH, l.Height),
				lineHeight:     lineH,
				layout:         l,
				spans:          rc.spans,
				text:           rc.inline.Text,
				srcMap:         rc.inline.Map,
				docStart:       rc.docStart,
				docEnd:         rc.docEnd,
				defColor:       env.pal.Text,
				links:          rc.links,
				hasReplacedGap: rc.gapFlag,
				gapOrigStart:   rc.gapOrigS,
				gapOrigEnd:     rc.gapOrigE,
				gapPreeditS:    rc.gapPreS,
				gapPreeditE:    rc.gapPreE,
			}
			frags = append(frags, frag)
			if len(imgObjs) > 0 {
				rowImgShapes = append(rowImgShapes, buildInlineImageShapes(env, rc.inline, l, imgObjs, frag.x, frag.y)...)
			}
			rowMaxH = max(rowMaxH, frag.h)
			cellX += cw
		}

		rowH := rowMaxH + tableCellPadY*2
		if row.Header {
			shapes = append(shapes, laidShape{
				kind:   shapeTopFill,
				rect:   ui.Rect{X: tableX, Y: curY, W: totalW, H: rowH},
				radius: tableRadius,
				color:  env.pal.TableHeaderBg,
			})
		}
		if len(rowImgShapes) > 0 {
			shapes = append(shapes, rowImgShapes...)
		}
		if rIdx > 0 {
			shapes = append(shapes, laidShape{
				kind:  shapeLine,
				x0:    tableX + 1,
				y0:    curY,
				x1:    tableX + totalW - 1,
				y1:    curY,
				width: 1,
				color: env.pal.TableLine,
			})
		}
		for k := rowStartFrag; k < len(frags); k++ {
			frags[k].h = max(frags[k].h, rowMaxH)
		}
		curY += rowH
	}

	// 淡色列间竖线，上下各内缩 1 DIP 贴合圆角外框内缘。
	divX := tableX
	for cIdx := range numCols - 1 {
		divX += colWidths[cIdx]
		shapes = append(shapes, laidShape{
			kind:  shapeLine,
			x0:    divX,
			y0:    1,
			x1:    divX,
			y1:    curY - 1,
			width: 1,
			color: env.pal.TableLine,
		})
	}

	shapes = append(shapes, laidShape{
		kind:   shapeBorder,
		rect:   ui.Rect{X: tableX, Y: 0, W: totalW, H: curY},
		radius: tableRadius,
		width:  1,
		color:  env.pal.TableFrame,
	})

	var scrollers []tableScroller
	totalH := curY
	if scrollable {
		scrollers = []tableScroller{{
			key:        blk.Start,
			viewRect:   ui.Rect{X: tableX, Y: 0, W: viewW, H: curY},
			barRect:    ui.Rect{X: tableX, Y: curY + 3, W: viewW, H: 6},
			contentW:   totalW,
			shapeStart: 0,
			shapeEnd:   len(shapes),
			fragStart:  0,
			fragEnd:    len(frags),
		}}
		totalH = curY + tableScrollBarRoom
	}

	var tableBar *laidTableBar
	if env.active && env.caret >= blk.Start && env.caret <= blk.End {
		tblSrc := safeSliceView(env.src, blk.Start, blk.End)
		if meta, ok := markdown.TableCellContext(tblSrc, env.caret-blk.Start); ok {
			tableBar = &laidTableBar{
				rect:       ui.Rect{X: tableX, Y: 0, W: viewW, H: curY},
				row:        meta.Row,
				col:        meta.Col,
				cols:       meta.Cols,
				align:      meta.Align,
				tableStart: blk.Start,
				tableEnd:   blk.End,
			}
		}
	}

	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:    totalH,
		topGap:    0,
		botGap:    botGap,
		shapes:    shapes,
		frags:     frags,
		scrollers: scrollers,
		tableBar:  tableBar,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func resolveTableCell(
	env *layoutEnv,
	cStart, cEnd, segStart, segEnd int,
	base markdown.Inline,
	fontSize float32,
) resolvedTableCell {
	in := base
	docStart, docEnd := cStart, cEnd
	isActive := env.active && env.caret >= segStart && env.caret <= segEnd
	hasComp := env.composing && env.replaceStart <= segEnd && env.replaceEnd >= segStart

	var gapFlag bool
	var gapOrigS, gapOrigE, gapPreS, gapPreE int

	if isActive || hasComp {
		rawSeg := safeSliceView(env.src, segStart, segEnd)
		targetOff := env.caret
		if hasComp {
			targetOff = env.replaceStart
		}
		vStart, vEnd, empty := markdown.TableCellVisibleRange(rawSeg, targetOff-segStart)
		docStart = segStart + vStart
		docEnd = segStart + vEnd
		if empty && !hasComp {
			var sm markdown.SourceMap
			sm.Push(0, 0, 0)
			in = markdown.Inline{Map: sm}
		} else {
			in, gapFlag, gapOrigS, gapOrigE, gapPreS, gapPreE = revealLeafWithPreedit(env, docStart, docEnd, markdown.LeafProse)
		}
	} else if in.Text == "" && len(in.Map) == 0 {
		var sm markdown.SourceMap
		sm.Push(0, 0, 0)
		in.Map = sm
	}
	spans, links := inlineToSpans(env, in, docStart, fontSize, env.pal.Text)
	return resolvedTableCell{
		inline:   in,
		spans:    spans,
		links:    links,
		docStart: docStart,
		docEnd:   docEnd,
		gapFlag:  gapFlag,
		gapOrigS: gapOrigS,
		gapOrigE: gapOrigE,
		gapPreS:  gapPreS,
		gapPreE:  gapPreE,
	}
}
