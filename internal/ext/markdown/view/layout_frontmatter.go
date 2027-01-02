package view

import (
	"fmt"
	"math"
	"strings"

	"cella/internal/ext/markdown"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func layoutFrontmatterBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	isActive := env.active && env.caret >= blk.Start && env.caret <= blk.End
	if env.composing && env.replaceStart <= blk.End && env.replaceEnd >= blk.Start {
		isActive = true
	}

	// 非活动态下简单标量与单层列表 Frontmatter 呈现为无重框、可折叠的纵向属性区；
	// 含嵌套对象或块标量的复杂 YAML 回退为紧凑 YAML 卡片；点击属性行或光标移入时原地展开原始 YAML 编辑。
	if !isActive && len(blk.FrontProps) > 0 {
		return layoutFrontmatterProps(env, blk, x, width)
	}
	if !isActive {
		monoLH := theme.FontMono * theme.LineMono
		baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)
		innerX := x + codePadX
		innerW := max(120, width-codePadX*2)
		curY := codePadY
		frags := make([]laidFragment, 0, len(blk.CodeLines))
		for _, ln := range blk.CodeLines {
			if ln.IsFence {
				continue
			}
			rawLine := safeSliceView(env.src, ln.Start, ln.End)
			frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.Start, rawLine, baseSt, env.pal.Text, innerX, curY, innerW, monoLH, false)
			frags = append(frags, frag)
			curY += max(monoLH, frag.h)
		}
		if len(frags) == 0 {
			curY += monoLH
		}
		totalH := curY + codePadY
		return &laidBlock{
			height: totalH,
			topGap: 0,
			botGap: paraGap,
			shapes: []laidShape{{
				kind:   shapeCodeCard,
				rect:   ui.Rect{X: x, Y: 0, W: width, H: totalH},
				radius: codeRadius,
				color:  env.pal.CodeBg,
				label:  "yaml",
			}},
			frags:    frags,
			docStart: blk.Start,
			docEnd:   blk.End,
		}
	}

	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)
	fenceSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
	innerX := x + codePadX
	innerW := max(120, width-codePadX*2)
	curY := float32(12)
	frags := make([]laidFragment, 0, len(blk.CodeLines))
	for _, ln := range blk.CodeLines {
		rawLine := safeSliceView(env.src, ln.Start, ln.End)
		st := baseSt
		col := env.pal.Text
		if ln.IsFence {
			st = fenceSt
			col = env.pal.TextMuted
		}
		frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.Start, rawLine, st, col, innerX, curY, innerW, monoLH, ln.IsFence)
		frags = append(frags, frag)
		curY += max(monoLH, frag.h)
	}
	totalH := curY + 12
	return &laidBlock{
		height: totalH,
		topGap: 0,
		botGap: paraGap,
		shapes: []laidShape{
			{kind: shapeFill, rect: ui.Rect{X: x, Y: 0, W: width, H: totalH}, radius: codeRadius, color: env.pal.CodeBg},
		},
		frags:    frags,
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

// layoutFrontmatterProps 渲染 Obsidian 极简克制风格的无重框可折叠纵向属性区：
// 顶部弱色折叠标题行 + 左列弱色键名 + 右列标量/双链/轻胶囊多值标签 + 底部 1px 细分隔线。
func layoutFrontmatterProps(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	var (
		shapes  []laidShape
		frags   []laidFragment
		fmLinks []fmLinkHitArea
	)

	hdrText := "属性"
	if env.fmCollapsed {
		hdrText = fmt.Sprintf("属性 · %d 项", len(blk.FrontProps))
	}
	hdrSt := env.baseProseStyle(12, 1.4, s.Medium, env.pal.TextMuted)
	hdrSpans := []ui.Span{{Text: hdrText, Style: s.Of(s.TextColor(env.pal.TextMuted), s.FontWeight(s.Medium))}}
	hdrL := env.shaper(hdrSpans, hdrSt, max(80, width-18))
	const (
		hdrH     float32 = 24
		chevSize float32 = 10
		chevGap  float32 = 6
	)
	toggleRect := ui.Rect{
		X: x - 6,
		Y: 0,
		W: min(width+12, chevSize+chevGap+hdrL.Width+14),
		H: hdrH,
	}
	shapes = append(shapes, laidShape{
		kind:  shapeChevron,
		rect:  ui.Rect{X: x, Y: (hdrH - chevSize) / 2, W: chevSize, H: chevSize},
		color: env.pal.TextMuted,
		flag:  env.fmCollapsed,
	})
	var hdrSM markdown.SourceMap
	hdrSM.Push(0, 0, 0)
	frags = append(frags, laidFragment{
		x:          x + chevSize + chevGap,
		y:          (hdrH - hdrL.Height) / 2,
		w:          hdrL.Width,
		h:          hdrL.Height,
		lineHeight: hdrL.Height,
		layout:     hdrL,
		spans:      hdrSpans,
		text:       hdrText,
		srcMap:     hdrSM,
		docStart:   blk.Start,
		docEnd:     blk.Start,
		defColor:   env.pal.TextMuted,
	})

	curY := hdrH
	if env.fmCollapsed {
		return &laidBlock{
			height:      curY,
			topGap:      0,
			botGap:      16,
			shapes:      shapes,
			frags:       frags,
			hasFMToggle: true,
			fmToggle:    toggleRect,
			docStart:    blk.Start,
			docEnd:      blk.End,
		}
	}

	curY += 4
	keySt := env.baseProseStyle(13, 1.5, s.Regular, env.pal.TextMuted)
	valSt := env.baseProseStyle(13.5, 1.5, s.Regular, env.pal.Text)
	chipSt := env.baseProseStyle(12.5, 1.35, s.Regular, env.pal.Text)

	// 按当前文档全部键名的自然宽度自适应键列宽度，避免短键名与值列间出现过大留白。
	keyLayouts := make([]*ui.TextLayout, len(blk.FrontProps))
	var maxKeyW float32
	for i, prop := range blk.FrontProps {
		sp := []ui.Span{{Text: prop.Key, Style: s.TextColor(env.pal.TextMuted)}}
		kl := env.shaper(sp, keySt, 0)
		keyLayouts[i] = kl
		if kl.Width > maxKeyW {
			maxKeyW = kl.Width
		}
	}
	maxAllowedKeyW := min(float32(140), max(float32(72), width*0.26))
	keyW := clampF32(float32(math.Ceil(float64(maxKeyW)))+1, 56, maxAllowedKeyW)
	const colGap float32 = 20
	valX := x + keyW + colGap
	valW := max(float32(120), width-keyW-colGap)

	for i, prop := range blk.FrontProps {
		lineStart := max(blk.Start, min(prop.LineStart, blk.End))
		lineEnd := max(lineStart, min(prop.LineEnd, blk.End))

		var kSM markdown.SourceMap
		kSM.Push(0, 0, 0)
		kSpans := []ui.Span{{Text: prop.Key, Style: s.TextColor(env.pal.TextMuted)}}
		kL := keyLayouts[i]
		if kL.Width > keyW {
			kL = env.shaper(kSpans, keySt, keyW)
		}
		keyH := max(float32(20), kL.Height)
		frags = append(frags, laidFragment{
			x:          x,
			y:          curY + 2,
			w:          keyW,
			h:          keyH,
			lineHeight: keyH,
			layout:     kL,
			spans:      kSpans,
			text:       prop.Key,
			srcMap:     kSM,
			docStart:   lineStart,
			docEnd:     lineEnd,
			defColor:   env.pal.TextMuted,
		})

		var valH float32
		switch {
		case prop.IsList:
			if len(prop.Items) == 0 {
				valH = appendPropScalarFrag(&frags, env, "—", valSt, env.pal.TextDim, valX, curY+2, valW, lineStart, lineEnd)
			} else {
				const (
					chipH    float32 = 22
					chipPadX float32 = 8
					chipGapX float32 = 6
					chipGapY float32 = 5
				)
				cx, cy := valX, curY+1
				rowChipH := chipH
				for _, item := range prop.Items {
					display, target, anchor, isLink := formatFrontmatterValue(item)
					col := env.pal.Text
					spanStyle := s.TextColor(col)
					if isLink {
						col, spanStyle = frontmatterLinkStyle(env, target, anchor)
					}
					sp := []ui.Span{{Text: display, Style: spanStyle}}
					nat := env.shaper(sp, chipSt, 0)
					chipW := min(valW, float32(math.Ceil(float64(nat.Width)))+chipPadX*2+1)
					if cx > valX && cx+chipW > valX+valW+0.5 {
						cx = valX
						cy += rowChipH + chipGapY
						rowChipH = chipH
					}
					l := nat
					if nat.Width > valW-chipPadX*2 {
						l = env.shaper(sp, chipSt, max(24, valW-chipPadX*2))
					}
					actualH := max(chipH, l.Height+4)
					rowChipH = max(rowChipH, actualH)
					chipRect := ui.Rect{X: cx, Y: cy, W: chipW, H: actualH}
					shapes = append(shapes, laidShape{
						kind:   shapeFill,
						rect:   chipRect,
						radius: 5,
						color:  env.pal.CodeInlineBg,
					})
					if isLink {
						fmLinks = append(fmLinks, fmLinkHitArea{
							rect:   chipRect,
							target: target,
							anchor: anchor,
							wiki:   true,
						})
					}
					var sm markdown.SourceMap
					sm.Push(0, 0, 0)
					frags = append(frags, laidFragment{
						x:          cx + chipPadX,
						y:          cy + (actualH-l.Height)/2,
						w:          max(24, chipW-chipPadX*2),
						h:          l.Height,
						lineHeight: l.Height,
						layout:     l,
						spans:      sp,
						text:       display,
						srcMap:     sm,
						docStart:   lineStart,
						docEnd:     lineEnd,
						defColor:   col,
					})
					cx += chipW + chipGapX
				}
				valH = (cy + rowChipH + 1) - curY
			}

		case prop.Value == "true" || prop.Value == "false":
			checked := prop.Value == "true"
			const boxSz float32 = 13
			shapes = append(shapes, laidShape{
				kind:   shapeCheckbox,
				rect:   ui.Rect{X: valX, Y: curY + 5, W: boxSz, H: boxSz},
				radius: 3,
				color:  env.pal.AccentFill,
				color2: env.pal.TextMuted.Alpha(0.55),
				flag:   checked,
			})
			valH = appendPropScalarFrag(&frags, env, prop.Value, valSt, env.pal.TextMuted, valX+boxSz+7, curY+2, max(60, valW-boxSz-7), lineStart, lineEnd)

		case prop.Value == "":
			valH = appendPropScalarFrag(&frags, env, "—", valSt, env.pal.TextDim, valX, curY+2, valW, lineStart, lineEnd)

		default:
			display, target, anchor, isLink := formatFrontmatterValue(prop.Value)
			col := env.pal.Text
			spanStyle := s.TextColor(col)
			if isLink {
				col, spanStyle = frontmatterLinkStyle(env, target, anchor)
			}
			valH = appendPropScalarFragStyled(&frags, env, display, valSt, spanStyle, col, valX, curY+2, valW, lineStart, lineEnd)
			if isLink && len(frags) > 0 {
				lf := frags[len(frags)-1]
				linkW := min(lf.w, lf.layout.Width+4)
				fmLinks = append(fmLinks, fmLinkHitArea{
					rect:   ui.Rect{X: lf.x, Y: lf.y, W: linkW, H: lf.h},
					target: target,
					anchor: anchor,
					wiki:   true,
				})
			}
		}

		rowH := max(float32(24), max(keyH+4, valH+2))
		curY += rowH + 4
	}

	return &laidBlock{
		height:      curY,
		topGap:      0,
		botGap:      20,
		shapes:      shapes,
		frags:       frags,
		fmLinks:     fmLinks,
		hasFMToggle: true,
		fmToggle:    toggleRect,
		docStart:    blk.Start,
		docEnd:      blk.End,
	}
}

func appendPropScalarFrag(
	frags *[]laidFragment,
	env *layoutEnv,
	text string,
	st s.Attr,
	col s.Color,
	x, y, width float32,
	lineStart, lineEnd int,
) float32 {
	return appendPropScalarFragStyled(frags, env, text, st, s.TextColor(col), col, x, y, width, lineStart, lineEnd)
}

func appendPropScalarFragStyled(
	frags *[]laidFragment,
	env *layoutEnv,
	text string,
	st s.Attr,
	spanStyle s.Attr,
	col s.Color,
	x, y, width float32,
	lineStart, lineEnd int,
) float32 {
	sp := []ui.Span{{Text: text, Style: spanStyle}}
	l := env.shaper(sp, st, width)
	h := max(float32(20), l.Height)
	var sm markdown.SourceMap
	sm.Push(0, 0, 0)
	*frags = append(*frags, laidFragment{
		x:          x,
		y:          y,
		w:          width,
		h:          h,
		lineHeight: h,
		layout:     l,
		spans:      sp,
		text:       text,
		srcMap:     sm,
		docStart:   lineStart,
		docEnd:     lineEnd,
		defColor:   col,
	})
	return h
}

func frontmatterLinkStyle(env *layoutEnv, target, anchor string) (s.Color, s.Attr) {
	if res, ok := resolveInlineLink(env, target, anchor, true, false); ok && res.UnresolvedWiki {
		c := env.pal.LinkUnresolved
		return c, s.Of(s.TextColor(c), s.DottedUnderline(true), s.DecorationColor(c.Alpha(0.65)))
	}
	return env.pal.Accent, s.TextColor(env.pal.Accent)
}

func formatFrontmatterValue(raw string) (display, target, anchor string, isLink bool) {
	if strings.HasPrefix(raw, "[[") && strings.HasSuffix(raw, "]]") && len(raw) > 4 {
		inner := raw[2 : len(raw)-2]
		targetRaw := inner
		if before, alias, ok := strings.Cut(inner, "|"); ok {
			targetRaw = before
			display = strings.TrimSpace(alias)
		}
		target, anchor, _ = strings.Cut(strings.TrimSpace(targetRaw), "#")
		target = strings.TrimSpace(target)
		anchor = strings.TrimSpace(anchor)
		if display == "" {
			display = strings.TrimSpace(targetRaw)
		}
		return display, target, anchor, true
	}
	return raw, "", "", false
}
