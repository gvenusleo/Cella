package text

import (
	"slices"
	"unicode/utf16"
	"unicode/utf8"
)

// ByteRange 表示半开 UTF-8 字节区间 [Start, End)。
type ByteRange struct {
	Start int
	End   int
}

// Position 表示 0-based 行号与行内 UTF-8 字节列偏移。
type Position struct {
	Line int
	Col  int
}

func (b *Buffer) lineByteStart(idx int) int {
	if idx >= b.lineDeltaAt {
		return b.lines[idx].byteStart + b.lineByteDelta
	}
	return b.lines[idx].byteStart
}

func (b *Buffer) lineUTF16Start(idx int) int {
	if idx >= b.lineDeltaAt {
		return b.lines[idx].utf16Start + b.lineUTF16Delta
	}
	return b.lines[idx].utf16Start
}

// shiftLineDelta 将延迟偏移分界点移动到 target，使 [0, target) 均存有真实起点，
// [target, len) 统一共享 (lineByteDelta, lineUTF16Delta)。
func (b *Buffer) shiftLineDelta(target int) {
	if target == b.lineDeltaAt {
		return
	}
	if b.lineByteDelta == 0 && b.lineUTF16Delta == 0 {
		b.lineDeltaAt = target
		return
	}
	if target > b.lineDeltaAt {
		for i := b.lineDeltaAt; i < target; i++ {
			b.lines[i].byteStart += b.lineByteDelta
			b.lines[i].utf16Start += b.lineUTF16Delta
		}
	} else {
		for i := target; i < b.lineDeltaAt; i++ {
			b.lines[i].byteStart -= b.lineByteDelta
			b.lines[i].utf16Start -= b.lineUTF16Delta
		}
	}
	b.lineDeltaAt = target
}

// forEachRune 按逻辑顺序零分配遍历 [from, to) 内的 UTF-8 字符（正确处理跨间隙边界）。
func (b *Buffer) forEachRune(from, to int, fn func(off int, r rune, size int) bool) {
	pos := from
	gap := b.gapEnd - b.gapStart
	var bridge [utf8.UTFMax]byte

	for pos < to {
		var (
			r    rune
			size int
		)
		if pos < b.gapStart {
			avail := min(b.gapStart, to) - pos
			if avail >= utf8.UTFMax || to <= b.gapStart || utf8.FullRune(b.buf[pos:pos+avail]) {
				r, size = utf8.DecodeRune(b.buf[pos : pos+avail])
			} else {
				// 极端情况：非完整 UTF-8 序列横跨 gap，在栈上拼接最多 4 字节解码。
				n := copy(bridge[:], b.buf[pos:b.gapStart])
				tailAvail := min(to-b.gapStart, utf8.UTFMax-n)
				n += copy(bridge[n:], b.buf[b.gapEnd:b.gapEnd+tailAvail])
				r, size = utf8.DecodeRune(bridge[:n])
			}
		} else {
			r, size = utf8.DecodeRune(b.buf[pos+gap : to+gap])
		}
		if !fn(pos, r, size) {
			return
		}
		pos += size
	}
}

// scanLinesInto 扫描 [from, to) 生成行条目；atEOF 为 true 时始终保留末尾行槽位。
func (b *Buffer) scanLinesInto(from, to, initU16 int, atEOF bool) ([]lineEntry, int) {
	var out []lineEntry
	lineStart := from
	u16Start := initU16
	u16Cur := 0

	b.forEachRune(from, to, func(off int, r rune, size int) bool {
		u16Cur += utf16.RuneLen(r)
		if r == '\n' {
			endOff := off + size
			out = append(out, lineEntry{
				byteStart:  lineStart,
				byteLen:    endOff - lineStart,
				utf16Start: u16Start,
				utf16Len:   u16Cur,
			})
			lineStart = endOff
			u16Start += u16Cur
			u16Cur = 0
		}
		return true
	})

	if atEOF || lineStart < to {
		out = append(out, lineEntry{
			byteStart:  lineStart,
			byteLen:    to - lineStart,
			utf16Start: u16Start,
			utf16Len:   u16Cur,
		})
		u16Start += u16Cur
	}
	return out, u16Start - initU16
}

// ensureLines 仅在首次查询时构建完整行索引；后续编辑均由 updateLinesIncremental 增量维护。
func (b *Buffer) ensureLines() {
	if b.linesReady {
		return
	}
	entries, totalU16 := b.scanLinesInto(0, b.Len(), 0, true)
	b.lines = entries
	b.lineDeltaAt = len(entries)
	b.lineByteDelta = 0
	b.lineUTF16Delta = 0
	b.totalUTF16 = totalU16
	b.linesReady = true
}

// updateLinesIncremental 仅重扫受替换影响的局部行区间，并借助延迟偏移避免搬移后续行表。
func (b *Buffer) updateLinesIncremental(
	startLine, endLine int,
	spanOldStart, spanNewEnd int,
	spanOldU16Start, oldU16Len, dByte int,
	wasLastLine bool,
) {
	b.shiftLineDelta(endLine + 1)

	newEntries, newU16Len := b.scanLinesInto(spanOldStart, spanNewEnd, spanOldU16Start, wasLastLine)
	dU16 := newU16Len - oldU16Len

	oldCount := endLine - startLine + 1
	if len(newEntries) == oldCount {
		// 热路径：单行内打字/退格，原地覆写受影响条目，零切片搬移、零全表扫描。
		copy(b.lines[startLine:endLine+1], newEntries)
	} else {
		b.lines = slices.Replace(b.lines, startLine, endLine+1, newEntries...)
		b.lineDeltaAt = startLine + len(newEntries)
	}

	b.lineByteDelta += dByte
	b.lineUTF16Delta += dU16
	b.totalUTF16 += dU16
}

// LineCount 返回文档总行数（空文档为 1 行）。
func (b *Buffer) LineCount() int {
	b.ensureLines()
	return len(b.lines)
}

// UTF16Len 返回整个内部归一化文档的 UTF-16 码元总长度。
func (b *Buffer) UTF16Len() int {
	b.ensureLines()
	return b.totalUTF16
}

// LineRange 返回第 line 行的字节范围（含行尾 \n）。
func (b *Buffer) LineRange(line int) ByteRange {
	b.ensureLines()
	line = clamp(line, 0, len(b.lines)-1)
	start := b.lineByteStart(line)
	return ByteRange{Start: start, End: start + b.lines[line].byteLen}
}

// LineText 返回第 line 行的内容（不含行尾 \n）。
func (b *Buffer) LineText(line int) string {
	r := b.LineRange(line)
	s := b.Slice(r.Start, r.End)
	if len(s) > 0 && s[len(s)-1] == '\n' {
		return s[:len(s)-1]
	}
	return s
}

// LineCol 将 UTF-8 字节偏移转换为 0-based (Line, Col)。
func (b *Buffer) LineCol(offset int) Position {
	b.ensureLines()
	offset = clamp(offset, 0, b.Len())
	idx := b.lineIndexForByte(offset)
	return Position{
		Line: idx,
		Col:  offset - b.lineByteStart(idx),
	}
}

// ByteOffset 将 0-based (Line, Col) 转换为合法 UTF-8 字节偏移。
func (b *Buffer) ByteOffset(pos Position) int {
	b.ensureLines()
	line := clamp(pos.Line, 0, len(b.lines)-1)
	start := b.lineByteStart(line)
	maxCol := b.lines[line].byteLen
	if maxCol > 0 && b.byteAt(start+maxCol-1) == '\n' {
		maxCol--
	}
	col := clamp(pos.Col, 0, maxCol)
	return b.SnapToRuneBoundary(start+col, false)
}

// ByteToUTF16 将 UTF-8 字节偏移换算为 UTF-16 码元偏移，复杂度 O(log L + 行内扫描长度)，零堆分配。
func (b *Buffer) ByteToUTF16(offset int) int {
	b.ensureLines()
	offset = clamp(offset, 0, b.Len())
	offset = b.SnapToRuneBoundary(offset, false)
	idx := b.lineIndexForByte(offset)
	lineStart := b.lineByteStart(idx)
	u16Start := b.lineUTF16Start(idx)
	e := b.lines[idx]
	if offset == lineStart {
		return u16Start
	}
	if offset == lineStart+e.byteLen {
		return u16Start + e.utf16Len
	}
	u16 := u16Start
	b.forEachRune(lineStart, offset, func(_ int, r rune, _ int) bool {
		u16 += utf16.RuneLen(r)
		return true
	})
	return u16
}

// UTF16ToByte 将 UTF-16 码元偏移换算为合法 UTF-8 字节偏移，复杂度 O(log L + 行内扫描长度)，零堆分配。
// 若落在代理对中间，向下对齐到对应字符的起始字节。
func (b *Buffer) UTF16ToByte(u16 int) int {
	b.ensureLines()
	if u16 <= 0 {
		return 0
	}
	if u16 >= b.totalUTF16 {
		return b.Len()
	}
	idx := b.lineIndexForUTF16(u16)
	lineStart := b.lineByteStart(idx)
	u16Start := b.lineUTF16Start(idx)
	e := b.lines[idx]
	rem := u16 - u16Start
	if rem <= 0 {
		return lineStart
	}
	if rem >= e.utf16Len {
		return lineStart + e.byteLen
	}
	cur := 0
	ans := lineStart + e.byteLen
	b.forEachRune(lineStart, lineStart+e.byteLen, func(off int, r rune, _ int) bool {
		if cur == rem {
			ans = off
			return false
		}
		step := utf16.RuneLen(r)
		if cur+step > rem {
			ans = off
			return false
		}
		cur += step
		return true
	})
	return ans
}

func (b *Buffer) lineIndexForByte(offset int) int {
	lo, hi := 0, len(b.lines)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		start := b.lineByteStart(mid)
		if start <= offset {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return max(0, lo-1)
}

func (b *Buffer) lineIndexForUTF16(u16 int) int {
	lo, hi := 0, len(b.lines)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		start := b.lineUTF16Start(mid)
		if start <= u16 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return max(0, lo-1)
}

// CountUTF16 返回字符串 s 的 UTF-16 码元长度。
func CountUTF16(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// ByteToUTF16InString 将字符串 s 内的 UTF-8 字节偏移换算为 UTF-16 码元偏移。
// 若 byteOff 落在多字节字符中间，向下对齐到该字符起点（与 Buffer.ByteToUTF16 保持一致）。
func ByteToUTF16InString(s string, byteOff int) int {
	byteOff = clamp(byteOff, 0, len(s))
	n := 0
	for i := 0; i < byteOff; {
		r, size := utf8.DecodeRuneInString(s[i:])
		if i+size > byteOff {
			break
		}
		n += utf16.RuneLen(r)
		i += size
	}
	return n
}

// UTF16ToByteInString 将字符串 s 内的 UTF-16 码元偏移换算为 UTF-8 字节偏移。
// 若 u16 落在代理对中间，向下对齐到该字符起点。
func UTF16ToByteInString(s string, u16 int) int {
	if u16 <= 0 {
		return 0
	}
	cur := 0
	for i, r := range s {
		if cur == u16 {
			return i
		}
		step := utf16.RuneLen(r)
		if cur+step > u16 {
			return i
		}
		cur += step
	}
	return len(s)
}
