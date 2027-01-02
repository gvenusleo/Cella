package view

import (
	"time"

	cellaUI "cella/internal/ui"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const caretBlinkInterval = 530 * time.Millisecond

// paint 执行两级视口裁剪渲染：仅遍历与视口相交的顶层块及其可见子片段，
// 依次绘制块级装饰、选区高亮、富文本文字、光标与轻量化纵向滚动条。
// 注意：MyGo Painter 使用窗口坐标系，所有元素相对坐标须叠加 (box.X, box.Y)。
func (st *editorSession) paint(p *ui.Painter, box ui.Rect, pal theme.Palette, proseFont, monoFont string, readingWidth int) {
	st.ensureLayout(p.ShapeRichText, p.ShapeRichTextWith, pal, proseFont, monoFont, readingWidth, box.W, box.H, false)

	ox, oy := box.X, box.Y
	p.Clip(box, 0, func() {
		// 空文档且未激活/未输入时绘制克制占位提示。
		if st.buf != nil && st.buf.Len() == 0 && !st.composing {
			phSt := s.Of(
				s.FontSize(theme.FontProse),
				s.LineHeight(theme.LineProse),
				s.TextColor(pal.TextDim),
			)
			if proseFont != "" {
				phSt = s.Of(phSt, s.Font(proseFont))
			}
			colW := max(240, box.W-pagePadX*2)
			if readingWidth > 0 && float32(readingWidth) < colW {
				colW = float32(readingWidth)
			}
			colX := max(pagePadX, (box.W-colW)/2)
			l := p.ShapeText("开始写作…", phSt, colW)
			p.Text(l, ox+colX, oy+pagePadTop-st.scrollY, pal.TextDim)
		}

		first, last := st.visibleEntryRange(64)
		hasSel := !st.sel.Empty() && !st.composing
		selMin, selMax := st.sel.Min(), st.sel.Max()
		selColor := pal.Selection
		if !st.focused {
			selColor = pal.SelectionInactive
		}

		for i := first; i < last; i++ {
			ent := st.laid[i]
			blkY := ent.y - st.scrollY

			if ent.block.hasFMToggle && st.hoverOnFMToggle {
				tr := ent.block.fmToggle
				p.Fill(ui.Rect{X: ox + tr.X, Y: oy + blkY + tr.Y, W: tr.W, H: tr.H}, pal.Hover, 4)
			}

			if len(ent.block.scrollers) == 0 {
				// 常规快速路径：直接绘制块级装饰与可见文本片段。
				st.paintShapes(p, ent.block.shapes, ox, oy, blkY, box.H, 0, pal, proseFont)
				paintFrags(p, ent.block.frags, ox, oy, blkY, box.H, 0, hasSel, selMin, selMax, selColor, st.findMatches, st.findCurrent, pal)
				continue
			}

			// 含可横向滚动宽表的块：先绘制非滚动项，再对每个宽表视口独立裁切平移、绘边缘渐隐与水平滚动条。
			sCursor, fCursor := 0, 0
			for _, sc := range ent.block.scrollers {
				if sc.shapeStart > sCursor {
					st.paintShapes(p, ent.block.shapes[sCursor:sc.shapeStart], ox, oy, blkY, box.H, 0, pal, proseFont)
				}
				if sc.fragStart > fCursor {
					paintFrags(p, ent.block.frags[fCursor:sc.fragStart], ox, oy, blkY, box.H, 0, hasSel, selMin, selMax, selColor, st.findMatches, st.findCurrent, pal)
				}
				st.paintTableScroller(p, ent.block, sc, ox, oy, blkY, box.H, hasSel, selMin, selMax, selColor, pal, proseFont)
				sCursor = max(sCursor, sc.shapeEnd)
				fCursor = max(fCursor, sc.fragEnd)
			}
			if sCursor < len(ent.block.shapes) {
				st.paintShapes(p, ent.block.shapes[sCursor:], ox, oy, blkY, box.H, 0, pal, proseFont)
			}
			if fCursor < len(ent.block.frags) {
				paintFrags(p, ent.block.frags[fCursor:], ox, oy, blkY, box.H, 0, hasSel, selMin, selMax, selColor, st.findMatches, st.findCurrent, pal)
			}
		}

		// 3. 仅在激活态且聚焦（含空选区或组字态）绘制光标（严格遵守 Winc 只读休眠态）。
		if (st.active || st.composing) && st.focused && (st.sel.Empty() || st.composing) && !st.locked {
			st.paintCaret(p, box, pal)
		}

		// 4. 极简纵向覆盖式滚动条（对齐 theme.ScrollbarThumb）。
		st.paintScrollbar(p, box, pal)
	})
}

func (st *editorSession) paintShapes(p *ui.Painter, shapes []laidShape, ox, oy, blkY, boxH, scrollX float32, pal theme.Palette, proseFont string) {
	for _, sh := range shapes {
		if sh.kind == shapeLine {
			y0 := blkY + sh.y0
			y1 := blkY + sh.y1
			if max(y0, y1) < -16 || min(y0, y1) > boxH+16 {
				continue
			}
			p.Line(ox+sh.x0-scrollX, oy+y0, ox+sh.x1-scrollX, oy+y1, sh.width, sh.color)
			continue
		}
		shTop := blkY + sh.rect.Y
		shBot := shTop + sh.rect.H
		if shBot < -32 || shTop > boxH+32 {
			continue
		}
		r := ui.Rect{X: ox + sh.rect.X - scrollX, Y: oy + shTop, W: sh.rect.W, H: sh.rect.H}
		switch sh.kind {
		case shapeFill:
			p.Fill(r, sh.color, sh.radius)
		case shapeCodeCard:
			p.Fill(r, sh.color, sh.radius)
			// 对齐 Winc：代码块语言角标仅在鼠标悬停该卡片时浮现，常态保持纯净。
			if sh.label != "" && st.pointerIn {
				hx, hy := st.lastHoverPt.X, st.lastHoverPt.Y
				if hx >= sh.rect.X && hx <= sh.rect.X+sh.rect.W && hy >= shTop && hy <= shBot {
					paintCodeLangBadge(p, r, sh.label, pal)
				}
			}
		case shapeTopFill:
			p.FillRadii(r, [4]float32{sh.radius, sh.radius, 0, 0}, sh.color)
		case shapeBorder:
			p.Border(r, sh.color, sh.width, sh.radius)
		case shapeCircleStroke:
			p.Border(r, sh.color, sh.width, sh.radius)
		case shapeCheckbox:
			paintTaskCheckbox(p, r, sh.flag, sh.color, sh.color2, pal)
		case shapeChevron:
			paintDisclosureChevron(p, r, sh.flag, sh.color)
		case shapeBullet:
			lblSt := s.Of(s.FontSize(theme.FontProse), s.LineHeight(theme.LineProse), s.TextColor(sh.color))
			if proseFont != "" {
				lblSt = s.Of(lblSt, s.Font(proseFont))
			}
			l := p.ShapeText(sh.label, lblSt, r.W+16)
			p.Text(l, r.X+r.W-l.Width, r.Y+(r.H-l.Height)/2, sh.color)
		case shapeImageBox:
			st.paintImageShape(p, r, sh, pal)
		}
	}
}

func paintFrags(p *ui.Painter, frags []laidFragment, ox, oy, blkY, boxH, scrollX float32, hasSel bool, selMin, selMax int, selColor s.Color, findMatches []cellaUI.FindMatch, findCur int, pal theme.Palette) {
	for k := range frags {
		fr := &frags[k]
		fy := blkY + fr.y
		if fy+fr.h < -32 || fy > boxH+32 {
			continue
		}
		if len(findMatches) > 0 {
			paintFragmentFindMatches(p, fr, ox-scrollX, oy+fy, findMatches, findCur, pal)
		}
		if hasSel && selMax > fr.docStart && selMin <= fr.docEnd {
			paintFragmentSelection(p, fr, ox-scrollX, oy+fy, selMin, selMax, selColor)
		}
		if fr.layout != nil && len(fr.spans) > 0 {
			p.TextSpans(fr.layout, fr.spans, ox+fr.x-scrollX, oy+fy, fr.defColor)
		}
	}
}

func paintFragmentFindMatches(p *ui.Painter, fr *laidFragment, ox, wy float32, matches []cellaUI.FindMatch, curIdx int, pal theme.Palette) {
	if fr.layout == nil || len(fr.layout.Runes) == 0 {
		return
	}
	// 二分定位首个可能与 [fr.docStart, fr.docEnd] 相交的匹配项，大文档下保持 O(log N)。
	lo, hi := 0, len(matches)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if matches[mid].End <= fr.docStart {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for i := lo; i < len(matches); i++ {
		m := matches[i]
		if m.Start > fr.docEnd {
			break
		}
		relS := max(0, min(m.Start-fr.docStart, fr.docEnd-fr.docStart))
		relE := max(relS, min(m.End-fr.docStart, fr.docEnd-fr.docStart))
		r0 := byteToRuneIndex(fr.text, fr.srcMap.TextAt(relS, len(fr.text)))
		r1 := byteToRuneIndex(fr.text, fr.srcMap.TextAt(relE, len(fr.text)))
		if r1 <= r0 {
			continue
		}
		col := pal.SearchMatch
		if i == curIdx {
			col = pal.SearchCurrent
		}
		for _, rc := range fr.layout.Selection(r0, r1) {
			p.Fill(ui.Rect{X: ox + fr.x + rc.X, Y: wy + rc.Y, W: rc.W, H: rc.H}, col, 2)
		}
	}
}

func (st *editorSession) paintTableScroller(
	p *ui.Painter,
	blk *laidBlock,
	sc tableScroller,
	ox, oy, blkY, boxH float32,
	hasSel bool,
	selMin, selMax int,
	selColor s.Color,
	pal theme.Palette,
	proseFont string,
) {
	sx := st.tableScrollOffset(sc)
	maxSX := max(0, sc.contentW-sc.viewRect.W)

	// 上下各留 1 DIP 防止裁掉外框 1px 描边，左右严格裁在表格视口内。
	clipRect := ui.Rect{
		X: ox + sc.viewRect.X,
		Y: oy + blkY + sc.viewRect.Y - 1,
		W: sc.viewRect.W,
		H: sc.viewRect.H + 2,
	}
	p.Clip(clipRect, 0, func() {
		st.paintShapes(p, blk.shapes[sc.shapeStart:sc.shapeEnd], ox, oy, blkY, boxH, sx, pal, proseFont)
		paintFrags(p, blk.frags[sc.fragStart:sc.fragEnd], ox, oy, blkY, boxH, sx, hasSel, selMin, selMax, selColor, st.findMatches, st.findCurrent, pal)

		// 对齐 Winc draw_table_fades：被裁切侧绘线性渐隐遮罩提示横向可滚动。
		if leftStr := clampF32(sx/tableFadeW, 0, 1); leftStr > 0.01 {
			edge := ui.Rect{X: clipRect.X, Y: clipRect.Y, W: tableFadeW, H: clipRect.H}
			p.FillGradient(edge, ui.LinearGradient{
				From:  pal.Card.Alpha(leftStr),
				To:    pal.Card.Alpha(0),
				Angle: 90,
			}, 0)
		}
		if rightStr := clampF32((maxSX-sx)/tableFadeW, 0, 1); rightStr > 0.01 {
			edge := ui.Rect{X: clipRect.X + clipRect.W - tableFadeW, Y: clipRect.Y, W: tableFadeW, H: clipRect.H}
			p.FillGradient(edge, ui.LinearGradient{
				From:  pal.Card.Alpha(rightStr),
				To:    pal.Card.Alpha(0),
				Angle: 270,
			}, 0)
		}
	})

	// 底部轻量化水平滚动条。
	if thumb, _, ok := st.tableThumbRect(sc, blkY); ok {
		thumb.X += ox
		thumb.Y += oy
		alpha := float32(0.20)
		if st.tableBarDrag && st.tableBarDragKey == sc.key {
			alpha = 0.48
		} else if st.hoverTableKey == sc.key {
			alpha = 0.34
		}
		p.Fill(thumb, pal.TextMuted.Alpha(alpha), thumb.H/2)
	}
}

func paintCodeLangBadge(p *ui.Painter, card ui.Rect, lang string, pal theme.Palette) {
	st := s.Of(s.FontSize(11), s.TextColor(pal.TextMuted))
	l := p.ShapeText(lang, st, 120)
	p.Text(l, card.X+card.W-l.Width-12, card.Y+8, pal.TextMuted)
}

func (st *editorSession) paintImageShape(p *ui.Painter, r ui.Rect, sh laidShape, pal theme.Palette) {
	var imgSrc ui.ImageSource
	if sh.imgState == imageReady && st.images != nil && sh.relPath != "" {
		imgSrc = st.images.resident(sh.relPath)
	}
	if imgSrc != nil {
		p.Clip(r, sh.radius, func() {
			p.Image(imgSrc, r, ui.Contain)
		})
		return
	}
	p.Fill(r, sh.color, sh.radius)
	p.Border(r, sh.color2, 1, sh.radius)
	innerW := max(40, r.W-24)
	if sh.imgState == imageLoading || sh.imgState == imageReady {
		lblSt := s.Of(s.FontSize(theme.FontUISmall), s.TextColor(pal.TextDim))
		l := p.ShapeText("加载图片…", lblSt, innerW)
		p.Text(l, r.X+(r.W-l.Width)/2, r.Y+(r.H-l.Height)/2, pal.TextDim)
		return
	}
	titleSt := s.Of(s.FontSize(theme.FontUISmall), s.FontWeight(s.Medium), s.TextColor(pal.TextMuted))
	subSt := s.Of(s.FontSize(11), s.TextColor(pal.TextDim))
	tl := p.ShapeText(sh.label, titleSt, innerW)
	if sh.subLabel == "" {
		p.Text(tl, r.X+12, r.Y+(r.H-tl.Height)/2, pal.TextMuted)
		return
	}
	sl := p.ShapeText(sh.subLabel, subSt, innerW)
	totalH := tl.Height + 2 + sl.Height
	topY := r.Y + max(6, (r.H-totalH)/2)
	p.Text(tl, r.X+12, topY, pal.TextMuted)
	p.Text(sl, r.X+12, topY+tl.Height+2, pal.TextDim)
}

func paintTaskCheckbox(p *ui.Painter, r ui.Rect, checked bool, accent, border s.Color, pal theme.Palette) {
	if checked {
		p.Fill(r, accent, 3)
		// 矢量折线绘制清晰白色对勾（对齐 Winc typeset_items.rs:75-92），正文文字保持原色不划删除线。
		var ck ui.Path
		ck.MoveTo(r.X+r.W*0.26, r.Y+r.H*0.52)
		ck.LineTo(r.X+r.W*0.43, r.Y+r.H*0.69)
		ck.LineTo(r.X+r.W*0.75, r.Y+r.H*0.33)
		p.StrokePath(&ck, 1.5, pal.AccentText)
		return
	}
	p.Border(r, border, 1.0, 3)
}

func paintDisclosureChevron(p *ui.Painter, r ui.Rect, collapsed bool, col s.Color) {
	var ch ui.Path
	if collapsed {
		ch.MoveTo(r.X+r.W*0.32, r.Y+r.H*0.16)
		ch.LineTo(r.X+r.W*0.68, r.Y+r.H*0.50)
		ch.LineTo(r.X+r.W*0.32, r.Y+r.H*0.84)
	} else {
		ch.MoveTo(r.X+r.W*0.16, r.Y+r.H*0.32)
		ch.LineTo(r.X+r.W*0.50, r.Y+r.H*0.68)
		ch.LineTo(r.X+r.W*0.84, r.Y+r.H*0.32)
	}
	p.StrokePath(&ch, 1.35, col)
}

func paintFragmentSelection(p *ui.Painter, fr *laidFragment, ox, wy float32, selMin, selMax int, selColor s.Color) {
	if fr.layout == nil {
		return
	}
	totalRunes := len(fr.layout.Runes)
	if totalRunes == 0 {
		// 空行被跨行选区覆盖时绘一条细高亮指示块。
		if selMin <= fr.docStart && selMax > fr.docStart {
			p.Fill(ui.Rect{X: ox + fr.x, Y: wy + 2, W: 7, H: max(14, fr.lineHeight-4)}, selColor, 2)
		}
		return
	}

	relMin := max(0, min(selMin-fr.docStart, fr.docEnd-fr.docStart))
	relMax := max(relMin, min(selMax-fr.docStart, fr.docEnd-fr.docStart))
	r0 := byteToRuneIndex(fr.text, fr.srcMap.TextAt(relMin, len(fr.text)))
	r1 := byteToRuneIndex(fr.text, fr.srcMap.TextAt(relMax, len(fr.text)))
	if r0 > r1 {
		r0, r1 = r1, r0
	}

	// MyGo 契约：SelectionOn(a, b, true) 会无条件将终点延伸至行尾换行符，
	// 因此仅在选区确实跨越当前片段末字节延伸至后续块/行时传入 true。
	continues := selMax > fr.docEnd && r1 >= totalRunes
	if continues {
		for _, rc := range fr.layout.SelectionOn(r0, r1, true) {
			p.Fill(ui.Rect{X: ox + fr.x + rc.X, Y: wy + rc.Y, W: max(4, rc.W), H: rc.H}, selColor, 2)
		}
		return
	}
	if r0 == r1 {
		return
	}
	for _, rc := range fr.layout.Selection(r0, r1) {
		p.Fill(ui.Rect{X: ox + fr.x + rc.X, Y: wy + rc.Y, W: rc.W, H: rc.H}, selColor, 2)
	}
}

func (st *editorSession) paintCaret(p *ui.Painter, box ui.Rect, pal theme.Palette) {
	r, hasClip, clipRect, ok := st.caretDocRectWithClip()
	if !ok {
		return
	}
	cy := r.Y - st.scrollY
	if cy+r.H < 0 || cy > box.H {
		return
	}
	if hasClip && (r.X+r.W < clipRect.X || r.X > clipRect.X+clipRect.W) {
		return
	}

	// 最近输入 500ms 内保持常亮，随后平滑闪烁；系统减弱动效时常亮不闪。
	show := true
	if !p.ReduceMotion() && !st.composing {
		elapsed := p.Now().Sub(st.lastInputAt)
		if elapsed > 500*time.Millisecond {
			phase := ((elapsed - 500*time.Millisecond) / caretBlinkInterval) % 2
			show = phase == 0
		}
		p.RepaintAfter(caretBlinkInterval)
	}
	if !show {
		return
	}
	p.Fill(ui.Rect{X: box.X + r.X, Y: box.Y + cy + 1, W: r.W, H: max(12, r.H-2)}, pal.Caret, 1)
}

func (st *editorSession) scrollbarRect(box ui.Rect) (thumb ui.Rect, visible bool) {
	if st.contentH <= box.H+1 || box.H <= 32 {
		return ui.Rect{}, false
	}
	trackPad := float32(6)
	trackH := box.H - trackPad*2
	ratio := box.H / st.contentH
	thumbH := max(28, min(trackH, trackH*ratio))
	maxScroll := st.maxScrollY()
	frac := float32(0)
	if maxScroll > 0 {
		frac = st.scrollY / maxScroll
	}
	thumbY := trackPad + frac*(trackH-thumbH)
	return ui.Rect{
		X: box.W - theme.ScrollbarThumb - 3,
		Y: thumbY,
		W: theme.ScrollbarThumb,
		H: thumbH,
	}, true
}

func (st *editorSession) paintScrollbar(p *ui.Painter, box ui.Rect, pal theme.Palette) {
	thumb, ok := st.scrollbarRect(box)
	if !ok {
		return
	}
	thumb.X += box.X
	thumb.Y += box.Y
	alpha := float32(0.18)
	if st.scrollDrag {
		alpha = 0.42
	} else if st.pointerIn && st.lastHoverPt.X >= box.W-20 {
		alpha = 0.32
	}
	p.Fill(thumb, pal.TextMuted.Alpha(alpha), theme.ScrollbarThumb/2)
}
