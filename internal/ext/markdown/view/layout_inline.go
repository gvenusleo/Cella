package view

import (
	"cmp"
	"strings"

	"cella/internal/ext/markdown"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// buildProseFragment 将段落/标题叶子转换为预整形片段；活动或组字态执行主线程同步局部 Reveal。
func buildProseFragment(
	env *layoutEnv,
	start, end int,
	kind markdown.LeafKind,
	base markdown.Inline,
	baseSt s.Attr,
	fontSize, lineH float32,
	defCol s.Color,
	x, y, width float32,
) (laidFragment, []laidShape) {
	in := base
	isActive := env.active && env.caret >= start && env.caret <= end
	hasComp := env.composing && env.replaceStart <= end && env.replaceEnd >= start

	var gapFlag bool
	var gapOrigS, gapOrigE, gapPreS, gapPreE int
	if isActive || hasComp {
		in, gapFlag, gapOrigS, gapOrigE, gapPreS, gapPreE = revealLeafWithPreedit(env, start, end, kind)
	}

	spans := inlineToSpans(in, env.pal, env.monoFont, fontSize, defCol)
	// 为行内图片 U+FFFC 预留轻量占位尺寸（完整异步解码在步骤 6 扩展），保证图片 Reveal 下方稳定占位。
	var imgBoxes []laidShape
	for i := range spans {
		if spans[i].Text == markdown.ImageObjectRune {
			objW := min(width, 320)
			spans[i].ObjectWidth = objW
			spans[i].ObjectHeight = imageSlotH
		}
	}

	l := env.shaper(spans, baseSt, width)

	// 定位 U+FFFC 图片占位框以便绘制克制卡片提示。
	for _, r := range in.Runs {
		if !r.Object {
			continue
		}
		rIdx := byteToRuneIndex(in.Text, r.Start)
		cx, cy, ch := l.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: ui.TextDownstream})
		if ch <= 0 {
			ch = imageSlotH
		}
		label := cmp.Or(r.AltText, r.Dest, "图片")
		imgBoxes = append(imgBoxes, laidShape{
			kind:   shapeImageBox,
			rect:   ui.Rect{X: x + cx, Y: y + cy, W: min(width, 320), H: imageSlotH},
			radius: theme.RadiusRow,
			color:  env.pal.GroupBg,
			color2: env.pal.Border,
			label:  label,
		})
	}

	return laidFragment{
		x:              x,
		y:              y,
		w:              width,
		h:              max(lineH, l.Height),
		lineHeight:     lineH,
		layout:         l,
		spans:          spans,
		text:           in.Text,
		srcMap:         in.Map,
		docStart:       start,
		docEnd:         end,
		defColor:       defCol,
		hasReplacedGap: gapFlag,
		gapOrigStart:   gapOrigS,
		gapOrigEnd:     gapOrigE,
		gapPreeditS:    gapPreS,
		gapPreeditE:    gapPreE,
	}, imgBoxes
}

// revealLeafWithPreedit 处理活动正文块的同步局部 Reveal，含替换选区期间的虚拟组字剥离。
func revealLeafWithPreedit(env *layoutEnv, start, end int, kind markdown.LeafKind) (markdown.Inline, bool, int, int, int, int) {
	if !env.composing || env.replaceStart >= env.replaceEnd {
		preedit := ""
		if env.composing && env.replaceStart >= start && env.replaceStart <= end {
			preedit = env.preedit
		}
		in := markdown.RevealProse(env.src, markdown.LeafRange{Kind: kind, Start: start, End: end}, markdown.RevealOptions{
			Caret:    env.caret,
			Preedit:  preedit,
			LinkDefs: env.linkDefs,
			Active:   env.active || preedit != "",
		})
		preS, preE := findPreeditByteRange(in)
		return in, false, 0, 0, preS, preE
	}

	// 替换选区组字态：在叶内虚拟移除被替换的原选区，原地插入 preedit，不触动底层 Buffer。
	ovS := max(start, env.replaceStart)
	ovE := min(end, env.replaceEnd)
	if ovS >= ovE {
		in := markdown.RevealProse(env.src, markdown.LeafRange{Kind: kind, Start: start, End: end}, markdown.RevealOptions{
			Caret:    env.caret,
			LinkDefs: env.linkDefs,
			Active:   env.active,
		})
		return in, false, 0, 0, 0, 0
	}
	virtualLeaf := safeSliceView(env.src, start, ovS) + safeSliceView(env.src, ovE, end)
	preedit := ""
	if env.replaceStart >= start && env.replaceStart <= end {
		preedit = env.preedit
	}
	in := markdown.RevealProse(virtualLeaf, markdown.LeafRange{Kind: kind, Start: 0, End: len(virtualLeaf)}, markdown.RevealOptions{
		Caret:    ovS - start,
		Preedit:  preedit,
		LinkDefs: env.linkDefs,
		Active:   true,
	})
	// 将 virtualLeaf 的块内 SourceMap 映射回原始 leaf 偏移（跳过 [ovS, ovE)）。
	preS, preE := findPreeditByteRange(in)
	removedLen := uint32(ovE - ovS)
	relCut := uint32(ovS - start)
	if preE > preS {
		for i := range in.Map {
			if int(in.Map[i].Text) >= preE && in.Map[i].Source >= relCut {
				in.Map[i].Source += removedLen
			}
		}
	} else {
		shifted := make(markdown.SourceMap, 0, len(in.Map)+1)
		for _, a := range in.Map {
			switch {
			case a.Source >= relCut:
				a.Source += removedLen
				shifted = append(shifted, a)
			case a.Len > 0 && a.Source+a.Len > relCut:
				leftLen := relCut - a.Source
				shifted = append(shifted, markdown.Anchor{Text: a.Text, Source: a.Source, Len: leftLen})
				shifted = append(shifted, markdown.Anchor{Text: a.Text + leftLen, Source: relCut + removedLen, Len: a.Len - leftLen})
			default:
				shifted = append(shifted, a)
			}
		}
		in.Map = shifted
	}
	return in, true, ovS, ovE, preS, preE
}

func findPreeditByteRange(in markdown.Inline) (int, int) {
	for _, r := range in.Runs {
		if r.Style&markdown.StylePreedit != 0 {
			return r.Start, r.End
		}
	}
	return 0, 0
}

// buildMonoLineFragment 构建代码块、Frontmatter、HTML 与纯源码视图单行片段（内联支持 IME 组字）。
func buildMonoLineFragment(
	env *layoutEnv,
	lineStart, lineEnd, contentOff int,
	rawLine string,
	baseSt s.Attr,
	defCol s.Color,
	x, y, width, lineH float32,
	isFence bool,
) laidFragment {
	prefixLen := max(0, contentOff-lineStart)
	var (
		txt        = rawLine
		spans      []ui.Span
		sm         markdown.SourceMap
		gapFlag    bool
		gapOrigS   int
		gapOrigE   int
		gapPreS    int
		gapPreE    int
		hasPreedit bool
	)

	if env.composing && env.replaceStart <= lineEnd && env.replaceEnd >= lineStart {
		ovS := max(contentOff, env.replaceStart)
		ovE := min(lineEnd, env.replaceEnd)
		relS := max(0, min(ovS-contentOff, len(rawLine)))
		relE := max(relS, min(ovE-contentOff, len(rawLine)))
		pre := ""
		if env.replaceStart >= lineStart && env.replaceStart <= lineEnd {
			pre = env.preedit
			hasPreedit = true
		}
		var b strings.Builder
		b.WriteString(rawLine[:relS])
		if relS > 0 {
			spans = append(spans, ui.Span{Text: rawLine[:relS], Style: s.TextColor(defCol)})
			sm.Push(0, uint32(prefixLen), uint32(relS))
		}
		gapPreS = b.Len()
		if pre != "" {
			b.WriteString(pre)
			spans = append(spans, ui.Span{
				Text: pre,
				Style: s.Of(
					s.TextColor(env.pal.Text),
					s.Underline(true),
					s.DecorationColor(env.pal.Accent),
				),
			})
			sm.Push(uint32(gapPreS), uint32(prefixLen+relS), 0)
		}
		gapPreE = b.Len()
		if relE < len(rawLine) {
			tail := rawLine[relE:]
			tStart := b.Len()
			b.WriteString(tail)
			spans = append(spans, ui.Span{Text: tail, Style: s.TextColor(defCol)})
			sm.Push(uint32(tStart), uint32(prefixLen+relE), uint32(len(tail)))
		}
		if len(sm) == 0 {
			sm.Push(0, uint32(prefixLen), 0)
		}
		txt = b.String()
		if ovS < ovE {
			gapFlag = true
			gapOrigS = ovS
			gapOrigE = ovE
		}
	} else {
		if rawLine != "" {
			spans = []ui.Span{{Text: rawLine, Style: s.TextColor(defCol)}}
		}
		sm.Push(0, uint32(prefixLen), uint32(len(rawLine)))
	}

	l := env.shaper(spans, baseSt, width)
	return laidFragment{
		x:              x,
		y:              y,
		w:              width,
		h:              max(lineH, l.Height),
		lineHeight:     lineH,
		layout:         l,
		spans:          spans,
		text:           txt,
		srcMap:         sm,
		docStart:       lineStart,
		docEnd:         lineEnd,
		defColor:       defCol,
		isFence:        isFence,
		isPreedit:      hasPreedit,
		hasReplacedGap: gapFlag,
		gapOrigStart:   gapOrigS,
		gapOrigEnd:     gapOrigE,
		gapPreeditS:    gapPreS,
		gapPreeditE:    gapPreE,
	}
}

// inlineToSpans 将 markdown.Inline 转换为只含常量 style.Attr 的 []ui.Span（严格遵守 MyGo 1.0 规范与 Winc 视觉层次）。
func inlineToSpans(in markdown.Inline, pal theme.Palette, monoFont string, baseSize float32, defCol s.Color) []ui.Span {
	if len(in.Runs) == 0 {
		if in.Text == "" {
			return nil
		}
		return []ui.Span{{Text: in.Text, Style: s.TextColor(defCol)}}
	}
	mono := cmp.Or(monoFont, "monospace")
	codeSize := max(12, baseSize*0.85)

	spans := make([]ui.Span, 0, len(in.Runs))
	for _, run := range in.Runs {
		if run.Start >= run.End || run.End > len(in.Text) {
			continue
		}
		seg := in.Text[run.Start:run.End]
		st := run.Style
		var attrs []s.Attr

		// 对齐 Winc：语法记号采用比例字体 + TextMuted；链接与双链常态无常驻下划线，干净克制。
		switch {
		case st&markdown.StyleSyntax != 0:
			attrs = append(attrs, s.TextColor(pal.TextMuted))
		case st&(markdown.StyleLink|markdown.StyleWikiLink|markdown.StyleEmbed) != 0:
			attrs = append(attrs, s.TextColor(pal.Accent))
		case st&markdown.StyleFootnoteRef != 0:
			attrs = append(attrs, s.TextColor(pal.Accent))
		default:
			attrs = append(attrs, s.TextColor(defCol))
		}

		if st&markdown.StyleStrong != 0 {
			attrs = append(attrs, s.FontWeight(s.Semibold))
		}
		if st&markdown.StyleEmphasis != 0 {
			attrs = append(attrs, s.Italic(true))
		}
		if st&markdown.StyleStrike != 0 {
			attrs = append(attrs, s.Strikethrough(true))
		}
		if st&markdown.StylePreedit != 0 {
			attrs = append(attrs, s.Underline(true), s.DecorationColor(pal.Accent))
		}
		if st&markdown.StyleSup != 0 {
			attrs = append(attrs, s.FontSize(max(10, baseSize*0.72)), s.BaselineShift(baseSize*0.26))
		}
		if st&(markdown.StyleCode|markdown.StyleMath) != 0 {
			attrs = append(attrs,
				s.Font(mono),
				s.FontSize(codeSize),
				s.Background(pal.CodeInlineBg),
				s.Radius(4),
				s.Padding(1, 4, 1, 4),
			)
		}

		sp := ui.Span{
			Text:  seg,
			Style: s.Of(attrs...),
			Box:   run.Box,
		}
		spans = append(spans, sp)
	}
	return spans
}

func safeSliceView(src string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(src) {
		end = len(src)
	}
	if start >= end {
		return ""
	}
	return src[start:end]
}
