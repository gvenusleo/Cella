// Package text 提供零 GUI 依赖的统一文本内核：间隙缓冲区、不可变快照、
// 事务与偏移映射、撤销历史以及基于增量行索引的 UTF-8 / UTF-16 坐标换算。
package text

import (
	"strings"
	"unicode/utf8"
)

// LineEnding 表示文档落盘时保留的行尾风格。
type LineEnding uint8

const (
	// LF 使用 \n 作为行尾（默认）。
	LF LineEnding = iota
	// CRLF 使用 \r\n 作为行尾。
	CRLF
)

// String 返回行尾对应的字节串。
func (e LineEnding) String() string {
	if e == CRLF {
		return "\r\n"
	}
	return "\n"
}

// DetectLineEnding 检测原始文本的主行尾风格（按 CRLF 与 LF 出现次数多数决，无换行时默认 LF）。
// 混合行尾文档在编辑保存时将统一归一化为该主行尾；未编辑文档不会触发写盘。
func DetectLineEnding(raw string) LineEnding {
	var crlf, lf int
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			if i > 0 && raw[i-1] == '\r' {
				crlf++
			} else {
				lf++
			}
		}
	}
	if crlf > lf {
		return CRLF
	}
	return LF
}

// sanitizeInput 确保进入 Buffer 的文本为合法 UTF-8 且换行归一化为 \n；合法 UTF-8 无额外分配。
func sanitizeInput(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, string(utf8.RuneError))
	}
	return NormalizeNewlines(s)
}

// NormalizeNewlines 将 \r\n 与孤立 \r 统一归一化为 \n，供缓冲区内部处理。
func NormalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Snapshot 是某一版本缓冲区的不可变只读快照，可安全跨 goroutine 共享。
type Snapshot struct {
	Revision   uint64
	LineEnding LineEnding
	Text       string
}

// DiskString 返回还原为原文件行尾风格的完整磁盘文本。
func (s *Snapshot) DiskString() string {
	if s == nil {
		return ""
	}
	if s.LineEnding == CRLF && strings.ContainsRune(s.Text, '\n') {
		return strings.ReplaceAll(s.Text, "\n", "\r\n")
	}
	return s.Text
}

// DiskBytes 返回还原为原文件行尾风格的字节切片副本。
func (s *Snapshot) DiskBytes() []byte {
	return []byte(s.DiskString())
}

// lineEntry 记录单行在内部归一化文本中的字节与 UTF-16 起点及长度。
// 下标 >= lineDeltaAt 的条目需叠加延迟偏移 (lineByteDelta, lineUTF16Delta)。
type lineEntry struct {
	byteStart  int
	byteLen    int // 含行尾 \n（最后一行可能不含）
	utf16Start int
	utf16Len   int // 含行尾 \n 的 UTF-16 单元数
}

const defaultGapSize = 256

// Buffer 是基于间隙缓冲区的 UTF-8 纯文本存储，内部行尾统一为 \n。
type Buffer struct {
	buf      []byte
	gapStart int
	gapEnd   int

	ending   LineEnding
	revision uint64

	linesReady     bool
	lines          []lineEntry
	lineDeltaAt    int
	lineByteDelta  int
	lineUTF16Delta int
	totalUTF16     int

	cachedSnap *Snapshot
}

// NewBuffer 从原始文本创建 Buffer，自动检测原主行尾风格、净化非法 UTF-8 并归一化换行为 \n。
func NewBuffer(raw string) *Buffer {
	ending := DetectLineEnding(raw)
	norm := sanitizeInput(raw)
	buf := make([]byte, len(norm)+defaultGapSize)
	copy(buf, norm)
	return &Buffer{
		buf:      buf,
		gapStart: len(norm),
		gapEnd:   len(buf),
		ending:   ending,
	}
}

// Len 返回内部归一化文本的 UTF-8 字节长度。
func (b *Buffer) Len() int {
	return len(b.buf) - (b.gapEnd - b.gapStart)
}

// Revision 返回当前缓冲区单调递增的版本号。
func (b *Buffer) Revision() uint64 {
	return b.revision
}

// LineEnding 返回该文档落盘时使用的行尾风格。
func (b *Buffer) LineEnding() LineEnding {
	return b.ending
}

// SetLineEnding 显式修改落盘行尾风格并递增版本号。
func (b *Buffer) SetLineEnding(e LineEnding) {
	if b.ending == e {
		return
	}
	b.ending = e
	b.revision++
	b.cachedSnap = nil
}

// String 返回内部归一化文本的完整副本。
func (b *Buffer) String() string {
	n := b.Len()
	if n == 0 {
		return ""
	}
	out := make([]byte, n)
	copy(out, b.buf[:b.gapStart])
	copy(out[b.gapStart:], b.buf[b.gapEnd:])
	return string(out)
}

// Slice 返回归一化文本在 [start, end) 字节范围内的子串，越界自动钳制。
func (b *Buffer) Slice(start, end int) string {
	n := b.Len()
	start = clamp(start, 0, n)
	end = clamp(end, start, n)
	if start == end {
		return ""
	}
	if end <= b.gapStart {
		return string(b.buf[start:end])
	}
	if start >= b.gapStart {
		gap := b.gapEnd - b.gapStart
		return string(b.buf[start+gap : end+gap])
	}
	out := make([]byte, end-start)
	left := b.gapStart - start
	copy(out, b.buf[start:b.gapStart])
	copy(out[left:], b.buf[b.gapEnd:b.gapEnd+(end-b.gapStart)])
	return string(out)
}

// Snapshot 返回当前版本的不可变快照；未发生新编辑时复用缓存对象。
func (b *Buffer) Snapshot() *Snapshot {
	if b.cachedSnap != nil && b.cachedSnap.Revision == b.revision {
		return b.cachedSnap
	}
	b.cachedSnap = &Snapshot{
		Revision:   b.revision,
		LineEnding: b.ending,
		Text:       b.String(),
	}
	return b.cachedSnap
}

// Replace 将 [start, end) 字节区间替换为 insert（确保合法 UTF-8 且换行归一化为 \n），返回被替换的原文本。
func (b *Buffer) Replace(start, end int, insert string) string {
	start, end = b.snapRange(start, end)
	insert = sanitizeInput(insert)
	if start == end && len(insert) == 0 {
		return ""
	}
	removed := b.replaceRaw(start, end, insert)
	b.revision++
	b.cachedSnap = nil
	return removed
}

// snapRange 将 [start, end) 钳制并对齐到合法 UTF-8 字符边界。
// 零宽区间（start == end）两端对齐到同一边界，防止纯插入或空操作误删多字节字符。
func (b *Buffer) snapRange(start, end int) (int, int) {
	n := b.Len()
	start = clamp(start, 0, n)
	end = clamp(end, start, n)
	if start == end {
		p := b.SnapToRuneBoundary(start, false)
		return p, p
	}
	start = b.SnapToRuneBoundary(start, false)
	end = b.SnapToRuneBoundary(end, true)
	if end < start {
		end = start
	}
	return start, end
}

// replaceRaw 在已对齐的合法范围上执行缓冲替换并增量更新行索引，不递增 Revision。
func (b *Buffer) replaceRaw(start, end int, insert string) string {
	var (
		startLine, endLine         int
		spanOldStart, spanOldEnd   int
		spanOldU16Start, oldU16Len int
		wasLastLine                bool
	)
	if b.linesReady {
		startLine = b.lineIndexForByte(start)
		endLine = b.lineIndexForByte(end)
		spanOldStart = b.lineByteStart(startLine)
		spanOldEnd = b.lineByteStart(endLine) + b.lines[endLine].byteLen
		spanOldU16Start = b.lineUTF16Start(startLine)
		oldU16Len = (b.lineUTF16Start(endLine) + b.lines[endLine].utf16Len) - spanOldU16Start
		wasLastLine = endLine == len(b.lines)-1
	}

	removed := b.Slice(start, end)

	b.moveGap(start)
	b.gapEnd += end - start

	if len(insert) > 0 {
		b.ensureGap(len(insert))
		copy(b.buf[b.gapStart:], insert)
		b.gapStart += len(insert)
	}

	if b.linesReady {
		dByte := len(insert) - (end - start)
		spanNewEnd := spanOldEnd + dByte
		b.updateLinesIncremental(startLine, endLine, spanOldStart, spanNewEnd, spanOldU16Start, oldU16Len, dByte, wasLastLine)
	}

	return removed
}

// SnapToRuneBoundary 将字节偏移对齐到合法 UTF-8 字符边界。
// forward 为 true 时向后对齐，为 false 时向前对齐。
func (b *Buffer) SnapToRuneBoundary(offset int, forward bool) int {
	n := b.Len()
	if offset <= 0 {
		return 0
	}
	if offset >= n {
		return n
	}
	if utf8.RuneStart(b.byteAt(offset)) {
		return offset
	}
	if forward {
		for offset < n && !utf8.RuneStart(b.byteAt(offset)) {
			offset++
		}
		return offset
	}
	for offset > 0 && !utf8.RuneStart(b.byteAt(offset)) {
		offset--
	}
	return offset
}

func (b *Buffer) byteAt(i int) byte {
	if i < b.gapStart {
		return b.buf[i]
	}
	return b.buf[i+(b.gapEnd-b.gapStart)]
}

func (b *Buffer) moveGap(pos int) {
	if pos == b.gapStart {
		return
	}
	if pos < b.gapStart {
		delta := b.gapStart - pos
		copy(b.buf[b.gapEnd-delta:b.gapEnd], b.buf[pos:b.gapStart])
		b.gapStart = pos
		b.gapEnd -= delta
		return
	}
	delta := pos - b.gapStart
	copy(b.buf[b.gapStart:b.gapStart+delta], b.buf[b.gapEnd:b.gapEnd+delta])
	b.gapStart += delta
	b.gapEnd += delta
}

func (b *Buffer) ensureGap(need int) {
	gap := b.gapEnd - b.gapStart
	if gap >= need {
		return
	}
	grow := max(need-gap+defaultGapSize, len(b.buf)/2)
	next := make([]byte, len(b.buf)+grow)
	copy(next, b.buf[:b.gapStart])
	tailLen := len(b.buf) - b.gapEnd
	newGapEnd := len(next) - tailLen
	copy(next[newGapEnd:], b.buf[b.gapEnd:])
	b.buf = next
	b.gapEnd = newGapEnd
}

func clamp(v, lo, hi int) int {
	return min(max(v, lo), hi)
}
