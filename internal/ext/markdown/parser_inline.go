package markdown

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// inlineBuilder 将 mygo/ui/markdown/parser 行内节点流转换为带精确 SourceMap 与 Wiki 双链识别的 Inline。
type inlineBuilder struct {
	src        string
	blockStart int
	blockEnd   int
	inTable    bool
	nextBoxID  uint32

	text     strings.Builder
	runs     []Run
	sm       SourceMap
	elements []SyntaxSpan
	firstSrc int
	hasSrc   bool
}

func buildInline(inlines []parser.Inline, src string, blockStart, blockEnd int, inTable bool) Inline {
	b := &inlineBuilder{
		src:        src,
		blockStart: blockStart,
		blockEnd:   blockEnd,
		inTable:    inTable,
		nextBoxID:  1,
	}
	b.walkRange(inlines, 0, len(inlines), 0, "", "", "", "")
	return Inline{
		Text:         b.text.String(),
		Runs:         b.runs,
		Map:          b.sm,
		SourceOffset: b.firstSrc,
		Elements:     b.elements,
	}
}

func (b *inlineBuilder) rel(abs int) int {
	return clampInt(abs-b.blockStart, 0, b.blockEnd-b.blockStart)
}

func (b *inlineBuilder) recordFirstSrc(rel int) {
	if !b.hasSrc {
		b.firstSrc = rel
		b.hasSrc = true
	}
}

func (b *inlineBuilder) appendRun(s string, st InlineStyle, dest, title, target, anchor string, box uint32, obj bool, alt string) {
	if len(s) == 0 {
		return
	}
	start := b.text.Len()
	b.text.WriteString(s)
	end := b.text.Len()
	b.runs = append(b.runs, Run{
		Start:   start,
		End:     end,
		Style:   st,
		Dest:    dest,
		Title:   title,
		Target:  target,
		Anchor:  anchor,
		Box:     box,
		Object:  obj,
		AltText: alt,
	})
}

func (b *inlineBuilder) walkRange(inlines []parser.Inline, from, to int, curStyle InlineStyle, dest, title, target, anchor string) {
	for i := from; i < to; {
		inl := inlines[i]
		next := inl.Next
		if next <= i {
			next = i + 1
		}
		if next > to {
			next = to
		}

		switch inl.Kind {
		case parser.Text:
			if curStyle&(StyleLink|StyleImage|StyleCode|StyleMath) == 0 {
				// CommonMark 解析器会在每个未闭合 `[` / `!` 处切分相邻 Text 节点，
				// 且同名引用定义或自动链接会把 `[[ref]]` 拆为 Text + Link + Text。
				// 合并连续的文本原文片段后再统一扫描 Wiki 双链，确保零漏识且转义准确。
				rawStart := inl.Start
				rawEnd := inl.End
				j := next
				for j < to {
					nxt := inlines[j]
					nxtEnd := nxt.Next
					if nxtEnd <= j {
						nxtEnd = j + 1
					}
					if nxtEnd > to {
						nxtEnd = to
					}
					if nxt.Kind == parser.Text && (nxt.Start == rawEnd || (nxt.Start == rawEnd+1 && rawEnd < len(b.src) && b.src[rawEnd] == '\\')) {
						rawEnd = nxt.End
						j = nxtEnd
						continue
					}
					if nxt.Kind == parser.Link && nxt.Start == rawEnd && b.isBracketedWikiLink(rawStart, nxt.Start, nxt.End) {
						rawEnd = nxt.End
						j = nxtEnd
						continue
					}
					break
				}
				b.emitRawRangeWithWiki(rawStart, rawEnd, curStyle, dest, title, target, anchor)
				i = j
				continue
			}
			b.emitTextSlice(inl.Start, inl.End, curStyle, dest, title, target, anchor)

		case parser.SoftBreak:
			rel := b.rel(inl.Start)
			b.recordFirstSrc(rel)
			tPos := uint32(b.text.Len())
			b.appendRun(" ", curStyle, dest, title, target, anchor, 0, false, "")
			b.sm.Push(tPos, uint32(rel), 0)

		case parser.LineBreak:
			rel := b.rel(inl.Start)
			b.recordFirstSrc(rel)
			tPos := uint32(b.text.Len())
			b.appendRun("\n", curStyle, dest, title, target, anchor, 0, false, "")
			b.sm.Push(tPos, uint32(rel), 0)

		case parser.Code:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleCode})
			boxID := b.nextBoxID
			b.nextBoxID++
			b.emitAlignedCode(inl.Text, inl.Start, inl.End, curStyle|StyleCode, boxID)

		case parser.Strong:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleStrong})
			b.walkRange(inlines, i+1, next, curStyle|StyleStrong, dest, title, target, anchor)

		case parser.Emphasis:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleEmphasis})
			b.walkRange(inlines, i+1, next, curStyle|StyleEmphasis, dest, title, target, anchor)

		case parser.Strikethrough:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleStrike})
			b.walkRange(inlines, i+1, next, curStyle|StyleStrike, dest, title, target, anchor)

		case parser.Link:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleLink, Dest: inl.Dest})
			b.walkRange(inlines, i+1, next, curStyle|StyleLink, inl.Dest, inl.Title, "", "")

		case parser.Image:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			alt := parser.PlainText(inlines[i+1 : next])
			b.elements = append(b.elements, SyntaxSpan{
				Start:   relStart,
				End:     relEnd,
				Style:   StyleImage,
				Image:   true,
				Dest:    inl.Dest,
				AltText: alt,
			})
			tPos := uint32(b.text.Len())
			b.appendRun(ImageObjectRune, curStyle|StyleImage, inl.Dest, inl.Title, "", "", 0, true, alt)
			b.sm.Push(tPos, uint32(relStart), 0)

		case parser.Math:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleMath})
			boxID := b.nextBoxID
			b.nextBoxID++
			b.emitAlignedCode(inl.Text, inl.Start, inl.End, curStyle|StyleMath, boxID)

		case parser.HTML:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			raw := inl.Text
			lower := strings.ToLower(strings.TrimSpace(raw))
			switch {
			case strings.HasPrefix(lower, "<!--"):
				// HTML 注释在所见即所得态隐藏，光标触碰时由 Reveal 显现。
				b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleHTML, Own: true})
			case lower == "<br>" || lower == "<br/>" || lower == "<br />":
				b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleHTML})
				tPos := uint32(b.text.Len())
				b.appendRun("\n", curStyle, dest, title, target, anchor, 0, false, "")
				b.sm.Push(tPos, uint32(relStart), 0)
			default:
				// 轻量行内标签与未识别 HTML 保留记录以便触碰显现。
				b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleHTML})
				b.emitRawSlice(inl.Start, inl.End, curStyle|StyleHTML, dest, title, target, anchor)
			}

		case parser.FootnoteRef:
			relStart, relEnd := b.rel(inl.Start), b.rel(inl.End)
			b.recordFirstSrc(relStart)
			b.elements = append(b.elements, SyntaxSpan{Start: relStart, End: relEnd, Style: StyleFootnoteRef, Own: true})
			badge := "[" + inl.Text + "]"
			tPos := uint32(b.text.Len())
			b.appendRun(badge, curStyle|StyleFootnoteRef|StyleSup, "", "", inl.Text, "", 0, false, "")
			b.sm.Push(tPos, uint32(relStart), 0)

		default:
			b.emitRawSlice(inl.Start, inl.End, curStyle, dest, title, target, anchor)
		}

		i = next
	}
}

// isBracketedWikiLink 识别因同名引用链接（[foo]: url）或 ExtAutolinks 被拆分为 Link 节点的 `[[...]]` / `![[...]]`。
func (b *inlineBuilder) isBracketedWikiLink(rawStart, linkStart, linkEnd int) bool {
	if linkStart < rawStart || linkEnd > b.blockEnd || linkStart >= linkEnd {
		return false
	}
	if strings.ContainsRune(b.src[linkStart:linkEnd], '\n') {
		return false
	}
	// 情形 1：同名引用定义使 `[[ref]]` 中间生成覆盖 `[ref]` 的 Link。
	if linkStart > rawStart && linkEnd < b.blockEnd &&
		b.src[linkStart-1] == '[' && b.src[linkStart] == '[' &&
		b.src[linkEnd-1] == ']' && b.src[linkEnd] == ']' &&
		!isEscapedBefore(b.src, linkStart-1) {
		return true
	}
	// 情形 2：自动链接使 `[[https://...]]` 中间生成覆盖 URL 的 Link。
	if linkStart >= rawStart+2 && linkEnd+2 <= b.blockEnd &&
		b.src[linkStart-2:linkStart] == "[[" && b.src[linkEnd:linkEnd+2] == "]]" &&
		!isEscapedBefore(b.src, linkStart-2) {
		return true
	}
	return false
}

// emitRawRangeWithWiki 直接扫描连续原文切片 b.src[absStart:absEnd]，识别未转义的 [[双链]] 与 ![[嵌入]]，
// 并精确保留块内原文字节偏移。
func (b *inlineBuilder) emitRawRangeWithWiki(absStart, absEnd int, curStyle InlineStyle, dest, title, target, anchor string) {
	raw := safeSlice(b.src, absStart, absEnd)
	if !strings.Contains(raw, "[[") {
		b.emitTextSlice(absStart, absEnd, curStyle, dest, title, target, anchor)
		return
	}

	pos := 0
	for pos < len(raw) {
		idx := strings.Index(raw[pos:], "[[")
		if idx < 0 {
			b.emitTextSlice(absStart+pos, absEnd, curStyle, dest, title, target, anchor)
			return
		}
		openPos := pos + idx
		embed := openPos > 0 && raw[openPos-1] == '!'
		tokenStart := openPos
		if embed {
			tokenStart = openPos - 1
		}
		// 若 `[[` 或 `![[` 前存在奇数个反斜杠转义（如 \[[foo]]），按普通文本处理。
		if isEscapedBefore(b.src, absStart+tokenStart) || (embed && isEscapedBefore(b.src, absStart+openPos)) {
			b.emitTextSlice(absStart+pos, absStart+openPos+2, curStyle, dest, title, target, anchor)
			pos = openPos + 2
			continue
		}

		// 查找匹配的未转义闭合 `]]`（不允许跨换行或嵌套 `[[`）。
		closePos := findWikiClose(raw, openPos+2)
		if closePos < 0 {
			b.emitTextSlice(absStart+pos, absStart+openPos+2, curStyle, dest, title, target, anchor)
			pos = openPos + 2
			continue
		}

		if tokenStart > pos {
			b.emitTextSlice(absStart+pos, absStart+tokenStart, curStyle, dest, title, target, anchor)
		}
		b.emitWikiToken(absStart+tokenStart, absStart+closePos+2, embed, curStyle)
		pos = closePos + 2
	}
}

func isEscapedBefore(s string, idx int) bool {
	slashes := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		slashes++
	}
	return slashes%2 == 1
}

func findWikiClose(s string, from int) int {
	for i := from; i+1 < len(s); i++ {
		if s[i] == '\n' {
			return -1
		}
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '[' && s[i+1] == '[' {
			return -1
		}
		if s[i] == ']' && s[i+1] == ']' {
			if i > from {
				return i
			}
			return -1
		}
	}
	return -1
}

func (b *inlineBuilder) emitWikiToken(absStart, absEnd int, embed bool, curStyle InlineStyle) {
	relStart, relEnd := b.rel(absStart), b.rel(absEnd)
	b.recordFirstSrc(relStart)

	innerStart := absStart + 2
	if embed {
		innerStart = absStart + 3
	}
	innerEnd := absEnd - 2
	inner := safeSlice(b.src, innerStart, innerEnd)

	// 切分 [[target#anchor|display]]；在表格单元格内兼容 `\|` 转义为分隔符。
	pipeIdx, pipeLen := findWikiPipe(inner, b.inTable)
	targetPart := inner
	displayPart := ""
	displayAbsStart := innerStart
	if pipeIdx >= 0 {
		targetPart = inner[:pipeIdx]
		displayPart = inner[pipeIdx+pipeLen:]
		displayAbsStart = innerStart + pipeIdx + pipeLen
	}
	targetPart = strings.TrimSpace(targetPart)
	target, anchor, _ := strings.Cut(targetPart, "#")
	target = strings.TrimSpace(target)
	anchor = strings.TrimSpace(anchor)

	st := curStyle | StyleWikiLink
	if embed {
		st = curStyle | StyleEmbed
	}
	b.elements = append(b.elements, SyntaxSpan{
		Start:   relStart,
		End:     relEnd,
		Style:   st,
		Dest:    target,
		Image:   embed && isImageTarget(target),
		Own:     false,
		AltText: displayPart,
	})

	if embed && isImageTarget(target) {
		tPos := uint32(b.text.Len())
		b.appendRun(ImageObjectRune, st|StyleImage, target, "", target, anchor, 0, true, displayPart)
		b.sm.Push(tPos, uint32(relStart), 0)
		return
	}

	if pipeIdx >= 0 && displayPart != "" {
		// 显示自定义别名并 1:1 映射回原文别名字节。
		tPos := uint32(b.text.Len())
		b.appendRun(displayPart, st, target, "", target, anchor, 0, false, "")
		b.sm.Push(tPos, uint32(b.rel(displayAbsStart)), uint32(len(displayPart)))
		return
	}

	// 无别名时显示 targetPart 原文，1:1 映射回原文偏移。
	tPos := uint32(b.text.Len())
	b.appendRun(targetPart, st, target, "", target, anchor, 0, false, "")
	trimOff := strings.Index(inner, targetPart)
	if trimOff < 0 {
		trimOff = 0
	}
	b.sm.Push(tPos, uint32(b.rel(innerStart+trimOff)), uint32(len(targetPart)))
}

func findWikiPipe(inner string, inTable bool) (int, int) {
	for i := 0; i < len(inner); i++ {
		if inTable && inner[i] == '\\' && i+1 < len(inner) && inner[i+1] == '|' {
			return i, 2
		}
		if inner[i] == '\\' && i+1 < len(inner) {
			i++
			continue
		}
		if inner[i] == '|' {
			return i, 1
		}
	}
	return -1, 0
}

func isImageTarget(target string) bool {
	lower := strings.ToLower(target)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// emitTextSlice 解析原文片段中的反斜杠转义、表格 \| 转义与 HTML 实体，同时保持字符级精确 SourceMap。
func (b *inlineBuilder) emitTextSlice(absStart, absEnd int, curStyle InlineStyle, dest, title, target, anchor string) {
	raw := safeSlice(b.src, absStart, absEnd)
	if len(raw) == 0 {
		return
	}
	b.recordFirstSrc(b.rel(absStart))

	var plain strings.Builder
	plain.Grow(len(raw))
	baseTextOff := b.text.Len()

	i := 0
	for i < len(raw) {
		ch := raw[i]
		// CommonMark 反斜杠转义 ASCII 标点（含表格内的 \|）。
		if ch == '\\' && i+1 < len(raw) && isASCIIPunct(raw[i+1]) {
			outOff := uint32(baseTextOff + plain.Len())
			plain.WriteByte(raw[i+1])
			b.sm.Push(outOff, uint32(b.rel(absStart+i+1)), 1)
			i += 2
			continue
		}
		// HTML 命名/数字实体解码。
		if ch == '&' {
			if n, decoded := parser.Entity(raw[i:]); n > 0 {
				outOff := uint32(baseTextOff + plain.Len())
				plain.WriteString(decoded)
				b.sm.Push(outOff, uint32(b.rel(absStart+i)), 0)
				i += n
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(raw[i:])
		if size <= 0 {
			size = 1
		}
		outOff := uint32(baseTextOff + plain.Len())
		plain.WriteString(raw[i : i+size])
		b.sm.Push(outOff, uint32(b.rel(absStart+i)), uint32(size))
		i += size
	}

	b.appendRun(plain.String(), curStyle, dest, title, target, anchor, 0, false, "")
}

func (b *inlineBuilder) emitRawSlice(absStart, absEnd int, curStyle InlineStyle, dest, title, target, anchor string) {
	raw := safeSlice(b.src, absStart, absEnd)
	if len(raw) == 0 {
		return
	}
	rel := b.rel(absStart)
	b.recordFirstSrc(rel)
	tPos := uint32(b.text.Len())
	b.appendRun(raw, curStyle, dest, title, target, anchor, 0, false, "")
	b.sm.Push(tPos, uint32(rel), uint32(len(raw)))
}

func (b *inlineBuilder) emitAlignedCode(code string, absStart, absEnd int, curStyle InlineStyle, boxID uint32) {
	if len(code) == 0 {
		return
	}
	tPos := uint32(b.text.Len())
	b.appendRun(code, curStyle, "", "", "", "", boxID, false, "")
	raw := safeSlice(b.src, absStart, absEnd)
	if idx := strings.Index(raw, code); idx >= 0 {
		b.sm.Push(tPos, uint32(b.rel(absStart+idx)), uint32(len(code)))
		return
	}
	// 行内代码跨换行被折叠为空格时，逐字节回退锚定到起点。
	b.sm.Push(tPos, uint32(b.rel(absStart)), 0)
}

func isASCIIPunct(c byte) bool {
	return (c >= '!' && c <= '/') || (c >= ':' && c <= '@') || (c >= '[' && c <= '`') || (c >= '{' && c <= '~')
}

func safeSlice(s string, start, end int) string {
	start = clampInt(start, 0, len(s))
	end = clampInt(end, start, len(s))
	return s[start:end]
}
