package markdown

import (
	"unicode"
	"unicode/utf8"

	"cella/internal/core/text"
)

// FindLeafAt 根据文档快照与可选偏移漂移，定位包含字节偏移 offset 的叶子块（已映射至当前 Buffer 坐标）。
func FindLeafAt(doc *Document, drift *Drift, buf *text.Buffer, offset int) (LeafRange, bool) {
	if doc == nil || len(doc.Leaves) == 0 {
		return LeafRange{}, false
	}
	docLen := doc.Len
	if buf != nil {
		docLen = buf.Len()
	}
	offset = clampInt(offset, 0, docLen)

	for _, lf := range doc.Leaves {
		r := mapLeafRange(lf, drift, buf)
		if offset >= r.Start && offset <= r.End {
			return r, true
		}
	}
	// 若光标恰落于两个块之间的分隔空行，向最近的后一个或前一个叶子贴靠。
	bestIdx := -1
	bestDist := docLen + 1
	for i, lf := range doc.Leaves {
		r := mapLeafRange(lf, drift, buf)
		dist := 0
		if offset < r.Start {
			dist = r.Start - offset
		} else if offset > r.End {
			dist = offset - r.End
		}
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return mapLeafRange(doc.Leaves[bestIdx], drift, buf), true
	}
	return LeafRange{}, false
}

func mapLeafRange(lf LeafRange, drift *Drift, buf *text.Buffer) LeafRange {
	if drift == nil || drift.Empty() {
		if buf != nil {
			n := buf.Len()
			lf.Start = clampInt(lf.Start, 0, n)
			lf.End = clampInt(lf.End, lf.Start, n)
			lf.ContentStart = clampInt(lf.ContentStart, lf.Start, lf.End)
		}
		return lf
	}
	r := drift.MapRange(text.ByteRange{Start: lf.Start, End: lf.End}, buf)
	lf.Start = r.Start
	lf.End = r.End
	lf.ContentStart = clampInt(drift.MapPos(lf.ContentStart, false, buf), lf.Start, lf.End)
	return lf
}

// NextVisibleOffset 计算按左/右键（dir < 0 向左，dir > 0 向右）移动一步后的合法可见字节偏移：
// 自动跳过块间不可见的单个分隔空行以及隐藏的块前缀，确保光标不陷入不可见字符中（对齐 Winc live_horizontal）。
func NextVisibleOffset(doc *Document, drift *Drift, buf *text.Buffer, pos int, dir int) int {
	if buf == nil || buf.Len() == 0 {
		return 0
	}
	n := buf.Len()
	pos = clampInt(pos, 0, n)
	pos = buf.SnapToRuneBoundary(pos, false)

	if dir < 0 {
		if pos == 0 {
			return 0
		}
		// 若当前恰位于某叶子块内容起点（紧贴隐藏列表/引用前缀），直接越过前缀与块间空行跳至前一叶子末尾。
		if lf, ok := FindLeafAt(doc, drift, buf, pos); ok && lf.Kind == LeafProse && pos <= lf.ContentStart && lf.Start > 0 {
			if prev, ok := prevLeaf(doc, drift, buf, lf.Start); ok {
				return prev.End
			}
		}
		// 若当前位于文末单换行之后（如 Shift+Enter 后按左键），直接退回末叶末尾。
		if lf, ok := FindLeafAt(doc, drift, buf, pos); ok && pos > lf.End {
			return lf.End
		}
		next := prevRuneOffset(buf, pos)
		// 跳过块间不可见的单个分隔换行（非可见空行槽位）。
		if next > 0 && buf.Slice(next, pos) == "\n" {
			if prev, ok := prevLeaf(doc, drift, buf, pos); ok && next > prev.End {
				return prev.End
			}
		}
		return next
	}

	if pos >= n {
		return n
	}
	// 若当前在某叶子末尾，越过不可见的单个分隔空行与下一叶子的隐藏前缀；
	// 若已是文末最后一块且后面只有单个不可见尾换行，停在当前块末尾不落空。
	if lf, ok := FindLeafAt(doc, drift, buf, pos); ok && pos >= lf.End {
		if nextLf, ok := nextLeaf(doc, drift, buf, lf.End); ok {
			if nextLf.Kind == LeafProse {
				return nextLf.ContentStart
			}
			return nextLf.Start
		}
		return pos
	}
	return nextRuneOffset(buf, pos)
}

func prevLeaf(doc *Document, drift *Drift, buf *text.Buffer, before int) (LeafRange, bool) {
	if doc == nil {
		return LeafRange{}, false
	}
	for i := len(doc.Leaves) - 1; i >= 0; i-- {
		r := mapLeafRange(doc.Leaves[i], drift, buf)
		if r.End < before {
			return r, true
		}
	}
	return LeafRange{}, false
}

func nextLeaf(doc *Document, drift *Drift, buf *text.Buffer, after int) (LeafRange, bool) {
	if doc == nil {
		return LeafRange{}, false
	}
	for i := range doc.Leaves {
		r := mapLeafRange(doc.Leaves[i], drift, buf)
		if r.Start > after {
			return r, true
		}
	}
	return LeafRange{}, false
}

// WordBoundary 计算按词左/右跳转（⌥← / ⌥→）的目标 UTF-8 字节偏移，支持中英文、数字与标点自然分界。
func WordBoundary(buf *text.Buffer, pos int, dir int) int {
	if buf == nil || buf.Len() == 0 {
		return 0
	}
	src := buf.String()
	pos = clampInt(pos, 0, len(src))
	pos = snapStringBoundary(src, pos)

	if dir < 0 {
		if pos == 0 {
			return 0
		}
		// 先跳过前导空白（不跨过首个换行外的多行）。
		p := pos
		for p > 0 {
			r, sz := utf8.DecodeLastRuneInString(src[:p])
			if r == '\n' {
				if p == pos {
					return p - sz
				}
				return p
			}
			if !unicode.IsSpace(r) {
				break
			}
			p -= sz
		}
		if p == 0 {
			return 0
		}
		firstR, sz := utf8.DecodeLastRuneInString(src[:p])
		cls := runeWordClass(firstR)
		p -= sz
		if cls == wordClassCJK {
			// 中文按单字或连续汉字自然推进（短词体验更接近原生系统文本控件）。
			return p
		}
		for p > 0 {
			r, rsz := utf8.DecodeLastRuneInString(src[:p])
			if r == '\n' || runeWordClass(r) != cls {
				break
			}
			p -= rsz
		}
		return p
	}

	if pos >= len(src) {
		return len(src)
	}
	p := pos
	for p < len(src) {
		r, sz := utf8.DecodeRuneInString(src[p:])
		if r == '\n' {
			if p == pos {
				return p + sz
			}
			return p
		}
		if !unicode.IsSpace(r) {
			break
		}
		p += sz
	}
	if p >= len(src) {
		return len(src)
	}
	firstR, sz := utf8.DecodeRuneInString(src[p:])
	cls := runeWordClass(firstR)
	p += sz
	if cls == wordClassCJK {
		return p
	}
	for p < len(src) {
		r, rsz := utf8.DecodeRuneInString(src[p:])
		if r == '\n' || runeWordClass(r) != cls {
			break
		}
		p += rsz
	}
	return p
}

type wordClass uint8

const (
	wordClassSpace wordClass = iota
	wordClassAlphaNum
	wordClassCJK
	wordClassPunct
)

func runeWordClass(r rune) wordClass {
	if unicode.IsSpace(r) {
		return wordClassSpace
	}
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
		return wordClassCJK
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return wordClassAlphaNum
	}
	return wordClassPunct
}

func prevRuneOffset(buf *text.Buffer, pos int) int {
	if pos <= 0 {
		return 0
	}
	p := pos - 1
	for p > 0 {
		s := buf.Slice(p, pos)
		if len(s) > 0 && utf8.RuneStart(s[0]) {
			return p
		}
		p--
	}
	return 0
}

func nextRuneOffset(buf *text.Buffer, pos int) int {
	n := buf.Len()
	if pos >= n {
		return n
	}
	end := min(n, pos+utf8.UTFMax)
	s := buf.Slice(pos, end)
	_, sz := utf8.DecodeRuneInString(s)
	if sz <= 0 {
		sz = 1
	}
	return min(n, pos+sz)
}
