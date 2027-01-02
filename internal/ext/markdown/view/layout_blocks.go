package view

import (
	"cmp"
	"strconv"
	"strings"

	"cella/internal/ext/markdown"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// headingSpec 结合 Cella 六级标题字号阶梯（26/22/18/16/16/16，H1/H2 带底线）与 Winc 合并外边距（24 / 16）。
func headingSpec(level int, pal theme.Palette) (size, lh, topGap, botGap float32, weight s.Weight, col s.Color, ruleGap float32) {
	switch level {
	case 1:
		return 26, 1.35, 24, 16, s.Semibold, pal.Text, 8
	case 2:
		return 22, 1.40, 24, 16, s.Semibold, pal.Text, 6
	case 3:
		return 18, 1.45, 24, 16, s.Semibold, pal.Text, 0
	case 4:
		return 16, 1.55, 24, 16, s.Semibold, pal.Text, 0
	case 5:
		return 16, 1.55, 24, 16, s.Medium, pal.Text, 0
	default:
		return 16, 1.55, 24, 16, s.Medium, pal.TextMuted, 0
	}
}

func layoutHeadingBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	size, lh, topGap, botGap, weight, col, ruleGap := headingSpec(blk.Level, env.pal)
	baseSt := env.baseProseStyle(size, lh, weight, col)
	frag, extraShapes := buildProseFragment(env, blk.Start, blk.End, markdown.LeafProse, blk.Inline, baseSt, size, size*lh, col, x, 0, width)
	h := max(size*lh, frag.h)
	shapes := extraShapes
	if ruleGap > 0 {
		// H1 / H2 默认下方绘制 1 DIP 细横线（颜色对齐 Winc MdBorder）。
		ruleY := h + ruleGap
		shapes = append(shapes, laidShape{
			kind:  shapeLine,
			x0:    x,
			y0:    ruleY,
			x1:    x + width,
			y1:    ruleY,
			width: 1,
			color: env.pal.MdBorder,
		})
		h = ruleY + 1
	}
	return &laidBlock{
		height:   h,
		topGap:   topGap,
		botGap:   botGap,
		shapes:   shapes,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutParagraphBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, textColor)
	frag, shapes := buildProseFragment(env, blk.Start, blk.End, markdown.LeafProse, blk.Inline, baseSt, theme.FontProse, proseLH, textColor, x, 0, width)
	h := max(proseLH, frag.h)
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:   h,
		topGap:   0,
		botGap:   botGap,
		shapes:   shapes,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutCodeBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)
	fenceSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)

	rev := markdown.RevealCodeBlock(blk, env.caret, env.active)
	innerX := x + codePadX
	innerW := max(120, width-codePadX*2)
	curY := codePadY
	frags := make([]laidFragment, 0, len(rev.Lines))

	for _, ln := range rev.Lines {
		if !ln.Visible {
			continue
		}
		rawLine := safeSliceView(env.src, ln.ContentOff, ln.End)
		st := baseSt
		col := env.pal.Text
		if ln.IsFence {
			st = fenceSt
			col = env.pal.TextMuted
		}
		frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.ContentOff, rawLine, st, col, innerX, curY, innerW, monoLH, ln.IsFence)
		frags = append(frags, frag)
		curY += max(monoLH, frag.h)
	}
	if len(frags) == 0 {
		// 空围栏代码块仍保留至少一行高度供点击与输入。
		curY += monoLH
	}
	totalH := curY + codePadY

	shapes := []laidShape{{
		kind:   shapeCodeCard,
		rect:   ui.Rect{X: x, Y: 0, W: width, H: totalH},
		radius: codeRadius,
		color:  env.pal.CodeBg,
		label:  blk.Lang,
	}}
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:   totalH,
		topGap:   0,
		botGap:   botGap,
		shapes:   shapes,
		frags:    frags,
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutMathBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	// 首版按等宽公式卡片优雅呈现，遵循相同的按围栏行 Reveal 规则（docs/modules/01-markdown-editor.md §2.2）。
	lb := layoutCodeBlock(env, blk, x, width, depth)
	if len(lb.shapes) > 0 && lb.shapes[0].label == "" {
		lb.shapes[0].label = "math"
	}
	return lb
}

func layoutHTMLBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	// 对齐 Winc raw_with_preview：等宽源码卡片，无边框，悬停才浮现语言角标。
	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
	innerX := x + codePadX
	innerW := max(120, width-codePadX*2)
	curY := float32(12)
	frags := make([]laidFragment, 0, len(blk.CodeLines))
	for _, ln := range blk.CodeLines {
		rawLine := safeSliceView(env.src, ln.Start, ln.End)
		frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.Start, rawLine, baseSt, env.pal.TextMuted, innerX, curY, innerW, monoLH, false)
		frags = append(frags, frag)
		curY += max(monoLH, frag.h)
	}
	totalH := max(monoLH+24, curY+12)
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height: totalH,
		topGap: 0,
		botGap: botGap,
		shapes: []laidShape{
			{kind: shapeCodeCard, rect: ui.Rect{X: x, Y: 0, W: width, H: totalH}, radius: codeRadius, color: env.pal.CodeBg, label: "html"},
		},
		frags:    frags,
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutRuleBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	// 对齐 Winc rule_height(base) = 24px、bar = 4px MdBorder；揭露态垂直居中显示等宽 `---`，进入/离开零跳动。
	if markdown.RevealRule(blk, env.caret, env.active) || (env.composing && env.replaceStart <= blk.End && env.replaceEnd >= blk.Start) {
		monoLH := theme.FontMono * theme.LineMono
		raw := safeSliceView(env.src, blk.Start, blk.End)
		st := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
		frag := buildMonoLineFragment(env, blk.Start, blk.End, blk.Start, raw, st, env.pal.TextMuted, x, 0, width, monoLH, false)
		h := max(ruleHeight, frag.h)
		frag.y = (h - frag.h) / 2
		return &laidBlock{
			height:   h,
			topGap:   24,
			botGap:   24,
			frags:    []laidFragment{frag},
			docStart: blk.Start,
			docEnd:   blk.End,
		}
	}
	var sm markdown.SourceMap
	sm.Push(0, 0, 0)
	emptyLayout := env.shaper(nil, env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, env.pal.Text), width)
	return &laidBlock{
		height: ruleHeight,
		topGap: 24,
		botGap: 24,
		shapes: []laidShape{{
			kind:   shapeFill,
			rect:   ui.Rect{X: x, Y: (ruleHeight - ruleThickness) / 2, W: width, H: ruleThickness},
			radius: 0,
			color:  env.pal.MdBorder,
		}},
		frags: []laidFragment{{
			x:          x,
			y:          0,
			w:          width,
			h:          ruleHeight,
			lineHeight: ruleHeight,
			layout:     emptyLayout,
			srcMap:     sm,
			docStart:   blk.Start,
			docEnd:     blk.End,
			defColor:   env.pal.TextMuted,
		}},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func alertColor(kind markdown.AlertKind, pal theme.Palette) s.Color {
	switch kind {
	case markdown.AlertNote:
		return pal.AlertNote
	case markdown.AlertTip:
		return pal.AlertTip
	case markdown.AlertImportant:
		return pal.AlertImportant
	case markdown.AlertWarning:
		return pal.AlertWarning
	case markdown.AlertCaution:
		return pal.AlertCaution
	default:
		return pal.QuoteBar
	}
}

func layoutQuoteBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	innerX := x + quoteBarW + quotePadLeft
	innerW := max(120, width-quoteBarW-quotePadLeft)
	barColor := alertColor(blk.Alert, env.pal)
	// 对齐 Winc block.rs:113-155：普通引用正文使用 TextMuted，GitHub Alert 保持主文字色 Text。
	childColor := env.pal.TextMuted
	if blk.Alert != markdown.AlertNone {
		childColor = env.pal.Text
	}

	// 先占位左侧锐角 4px 竖条，循环结束后再回填高度，避免前插破坏子表格 scrollers 的 shape 索引。
	shapes := []laidShape{{
		kind:   shapeFill,
		rect:   ui.Rect{X: x, Y: 0, W: quoteBarW, H: 0},
		radius: 0,
		color:  barColor,
	}}
	var (
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		tableBar  *laidTableBar
		curY      float32
	)
	if blk.Alert != markdown.AlertNone {
		title := blk.Alert.Title()
		titleSt := env.baseProseStyle(theme.FontProse, 1.4, s.Semibold, barColor)
		spans := []ui.Span{{Text: title, Style: s.Of(s.TextColor(barColor), s.FontWeight(s.Semibold))}}
		l := env.shaper(spans, titleSt, innerW)
		var sm markdown.SourceMap
		sm.Push(0, 0, 0)
		frags = append(frags, laidFragment{
			x:          innerX,
			y:          curY,
			w:          innerW,
			h:          l.Height,
			lineHeight: l.Height,
			layout:     l,
			spans:      spans,
			text:       title,
			srcMap:     sm,
			docStart:   blk.Start,
			docEnd:     blk.Start,
			defColor:   barColor,
		})
		curY += l.Height + 4
	}

	if len(blk.Children) == 0 {
		proseLH := theme.FontProse * theme.LineProse
		baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, childColor)
		frag, _ := buildProseFragment(env, blk.Start, blk.End, markdown.LeafProse, blk.Inline, baseSt, theme.FontProse, proseLH, childColor, innerX, curY, innerW)
		frags = append(frags, frag)
		curY += max(proseLH, frag.h)
	} else {
		var prevBot float32
		for idx, ch := range blk.Children {
			child := layoutTopBlock(env, ch, innerX, innerW, depth+1, childColor)
			if idx > 0 {
				gap := max(prevBot, child.topGap)
				if gap == 0 {
					gap = 12
				}
				curY += gap
			}
			appendSubBlock(&shapes, &frags, &tasks, &scrollers, &tableBar, child, curY)
			curY += child.height
			prevBot = min(12, child.botGap)
		}
	}

	totalH := max(theme.FontProse*theme.LineProse, curY)
	shapes[0].rect.H = max(12, totalH)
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
		tasks:     tasks,
		scrollers: scrollers,
		tableBar:  tableBar,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func showsListMarker(env *layoutEnv, item markdown.ListItem) bool {
	if !env.active || len(item.Blocks) == 0 {
		return false
	}
	firstStart := item.Blocks[0].Start
	return env.caret >= item.Start && env.caret < firstStart
}

func layoutListBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	contentX := x + listIndentStep
	roomW := max(120, width-listIndentStep)

	var (
		shapes    []laidShape
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		tableBar  *laidTableBar
		curY      float32
	)

	for i, item := range blk.Items {
		if i > 0 {
			curY += listItemGap
		}
		itemTop := curY
		rawMarker := item.Bare || showsListMarker(env, item)

		// 1. 裸记号（`-` / `1.` 无空格）或光标落入记号本身：贴左边缘按原文显示，不绘制圆点/序号/复选框（杜绝双重记号！）。
		if rawMarker {
			if !item.Bare {
				lineEnd := item.End
				if rel := strings.IndexByte(safeSliceView(env.src, item.Start, item.End), '\n'); rel >= 0 {
					lineEnd = item.Start + rel
				}
				baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, textColor)
				frag, extra := buildProseFragment(env, item.Start, lineEnd, markdown.LeafProse, markdown.Inline{}, baseSt, theme.FontProse, proseLH, textColor, x, curY, width)
				shapes = append(shapes, extra...)
				frags = append(frags, frag)
				curY += max(proseLH, frag.h)
				continue
			}
			for bIdx, sub := range item.Blocks {
				child := layoutTopBlock(env, sub, x, width, depth+1, textColor)
				if bIdx > 0 {
					curY += listItemGap
				}
				appendSubBlock(&shapes, &frags, &tasks, &scrollers, &tableBar, child, curY)
				curY += child.height
			}
			if len(item.Blocks) == 0 {
				curY += proseLH
			}
			continue
		}

		// 2. 正常列表项（含 `- ` / `1. ` / `- [ ] ` 有效空项）：在 contentX 排布子块，左侧按 Winc 精确几何绘制记号。
		firstFragIdx := len(frags)
		for bIdx, sub := range item.Blocks {
			child := layoutTopBlock(env, sub, contentX, roomW, depth+1, textColor)
			if bIdx > 0 {
				gap := max(listItemGap, child.topGap)
				curY += gap
			}
			appendSubBlock(&shapes, &frags, &tasks, &scrollers, &tableBar, child, curY)
			curY += child.height
		}
		if len(item.Blocks) == 0 {
			curY += proseLH
		}

		firstLineH := proseLH
		if firstFragIdx < len(frags) && frags[firstFragIdx].lineHeight > 0 {
			firstLineH = frags[firstFragIdx].lineHeight
		}
		midY := itemTop + firstLineH/2

		if item.Task != nil {
			boxRect := ui.Rect{
				X: contentX - taskBoxSize - theme.FontProse*0.45,
				Y: midY - taskBoxSize/2,
				W: taskBoxSize,
				H: taskBoxSize,
			}
			shapes = append(shapes, laidShape{
				kind:   shapeCheckbox,
				rect:   boxRect,
				radius: 3,
				color:  env.pal.AccentFill,
				color2: env.pal.TextMuted.Alpha(0.60),
				flag:   *item.Task,
			})
			if item.TaskSource >= 0 {
				tasks = append(tasks, taskHitArea{
					rect:    boxRect,
					srcOff:  item.TaskSource,
					checked: *item.Task,
				})
			}
		} else if blk.Ordered {
			numText := strconv.Itoa(blk.StartNumber+i) + "."
			shapes = append(shapes, laidShape{
				kind:  shapeBullet,
				rect:  ui.Rect{X: x, Y: itemTop, W: listIndentStep - theme.FontProse*0.4, H: firstLineH},
				color: textColor,
				label: numText,
			})
		} else {
			// 对齐 Winc bullet()：depth 0 实心圆点 / depth 1 空心圆圈 / depth 2+ 实心圆角方块，使用继承文字色。
			cx := contentX - theme.FontProse*0.75
			switch depth {
			case 0:
				r := theme.FontProse * 0.17
				shapes = append(shapes, laidShape{
					kind:   shapeFill,
					rect:   ui.Rect{X: cx - r, Y: midY - r, W: r * 2, H: r * 2},
					radius: r,
					color:  textColor,
				})
			case 1:
				r := theme.FontProse * 0.16
				shapes = append(shapes, laidShape{
					kind:   shapeCircleStroke,
					rect:   ui.Rect{X: cx - r, Y: midY - r, W: r * 2, H: r * 2},
					radius: r,
					width:  max(1.0, theme.FontProse*0.08),
					color:  textColor,
				})
			default:
				side := theme.FontProse * 0.30
				shapes = append(shapes, laidShape{
					kind:   shapeFill,
					rect:   ui.Rect{X: cx - side/2, Y: midY - side/2, W: side, H: side},
					radius: 1.0,
					color:  textColor,
				})
			}
		}
	}

	topGap := float32(0)
	botGap := paraGap
	if depth > 0 {
		topGap = listItemGap
		botGap = 0
	}
	return &laidBlock{
		height:    max(proseLH, curY),
		topGap:    topGap,
		botGap:    botGap,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		tableBar:  tableBar,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func layoutDetailsBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	// 先占位背景与边框，避免循环后前插导致子表格 scrollers 的 shape 索引偏移。
	shapes := []laidShape{
		{kind: shapeFill, rect: ui.Rect{X: x, Y: 0, W: width, H: 0}, radius: theme.RadiusRow, color: env.pal.GroupBg},
		{kind: shapeBorder, rect: ui.Rect{X: x, Y: 0, W: width, H: 0}, radius: theme.RadiusRow, width: 1, color: env.pal.Separator},
	}
	var (
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		tableBar  *laidTableBar
		curY      float32 = 10
	)
	innerX := x + 14
	innerW := max(120, width-28)
	title := "▸ " + cmp.Or(blk.Summary, "详细信息")
	if blk.Open {
		title = "▾ " + cmp.Or(blk.Summary, "详细信息")
	}
	titleSt := env.baseProseStyle(theme.FontUIRegular+1, 1.5, s.Medium, env.pal.Text)
	spans := []ui.Span{{Text: title, Style: s.Of(s.TextColor(env.pal.Text), s.FontWeight(s.Medium))}}
	l := env.shaper(spans, titleSt, innerW)
	var sm markdown.SourceMap
	sm.Push(0, 0, 0)
	frags = append(frags, laidFragment{
		x:          innerX,
		y:          curY,
		w:          innerW,
		h:          l.Height,
		lineHeight: l.Height,
		layout:     l,
		spans:      spans,
		text:       title,
		srcMap:     sm,
		docStart:   blk.Start,
		docEnd:     blk.Start,
		defColor:   env.pal.Text,
	})
	curY += l.Height + 8

	for _, ch := range blk.Children {
		child := layoutTopBlock(env, ch, innerX, innerW, depth+1, textColor)
		appendSubBlock(&shapes, &frags, &tasks, &scrollers, &tableBar, child, curY)
		curY += child.height + 6
	}
	totalH := curY + 6
	shapes[0].rect.H = totalH
	shapes[1].rect.H = totalH
	return &laidBlock{
		height:    totalH,
		topGap:    0,
		botGap:    paraGap,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		tableBar:  tableBar,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func layoutFootnoteBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	labelW := float32(36)
	innerX := x + labelW
	innerW := max(120, width-labelW)
	var (
		shapes    []laidShape
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		tableBar  *laidTableBar
		curY      float32
	)
	shapes = append(shapes, laidShape{
		kind:  shapeBullet,
		rect:  ui.Rect{X: x, Y: 0, W: labelW - 6, H: theme.FontProse * theme.LineProse},
		color: env.pal.TextMuted,
		label: "[" + blk.Label + "]",
	})
	for idx, ch := range blk.Children {
		child := layoutTopBlock(env, ch, innerX, innerW, depth+1, textColor)
		if idx > 0 {
			curY += 4
		}
		appendSubBlock(&shapes, &frags, &tasks, &scrollers, &tableBar, child, curY)
		curY += child.height
	}
	return &laidBlock{
		height:    max(theme.FontProse*theme.LineProse, curY),
		topGap:    0,
		botGap:    8,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		tableBar:  tableBar,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func layoutLinkDefBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	isActive := env.active && env.caret >= blk.Start && env.caret <= blk.End
	if env.composing && env.replaceStart <= blk.End && env.replaceEnd >= blk.Start {
		isActive = true
	}
	monoLH := theme.FontUISmall * 1.6
	if !isActive {
		st := env.baseMonoStyle(theme.FontUISmall, 1.5, env.pal.TextDim)
		raw := safeSliceView(env.src, blk.Start, blk.End)
		frag := buildMonoLineFragment(env, blk.Start, blk.End, blk.Start, raw, st, env.pal.TextDim, x, 0, width, monoLH, false)
		return &laidBlock{
			height:   max(monoLH, frag.h),
			topGap:   0,
			botGap:   4,
			frags:    []laidFragment{frag},
			docStart: blk.Start,
			docEnd:   blk.End,
		}
	}
	st := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
	raw := safeSliceView(env.src, blk.Start, blk.End)
	frag := buildMonoLineFragment(env, blk.Start, blk.End, blk.Start, raw, st, env.pal.TextMuted, x, 0, width, theme.FontMono*theme.LineMono, false)
	return &laidBlock{
		height:   max(theme.FontMono*theme.LineMono, frag.h),
		topGap:   0,
		botGap:   6,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutBlankLineBlock(env *layoutEnv, blk markdown.Block, x, width float32, textColor s.Color) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, textColor)
	frag, _ := buildProseFragment(env, blk.Start, blk.End, markdown.LeafBlankLine, blk.Inline, baseSt, theme.FontProse, proseLH, textColor, x, 0, width)
	return &laidBlock{
		height:   max(proseLH, frag.h),
		topGap:   0,
		botGap:   0,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func appendSubBlock(shapes *[]laidShape, frags *[]laidFragment, tasks *[]taskHitArea, scrollers *[]tableScroller, tableBar **laidTableBar, child *laidBlock, dy float32) {
	shapeBase := len(*shapes)
	fragBase := len(*frags)
	for _, sh := range child.shapes {
		sh.rect.Y += dy
		sh.y0 += dy
		sh.y1 += dy
		*shapes = append(*shapes, sh)
	}
	for _, fr := range child.frags {
		fr.y += dy
		*frags = append(*frags, fr)
	}
	for _, tk := range child.tasks {
		tk.rect.Y += dy
		*tasks = append(*tasks, tk)
	}
	for _, sc := range child.scrollers {
		sc.viewRect.Y += dy
		sc.barRect.Y += dy
		sc.shapeStart += shapeBase
		sc.shapeEnd += shapeBase
		sc.fragStart += fragBase
		sc.fragEnd += fragBase
		*scrollers = append(*scrollers, sc)
	}
	if child.tableBar != nil {
		tb := *child.tableBar
		tb.rect.Y += dy
		*tableBar = &tb
	}
}
