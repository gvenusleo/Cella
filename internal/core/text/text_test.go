package text_test

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"cella/internal/core/text"
)

func TestBufferReplaceAndLineEndings(t *testing.T) {
	b := text.NewBuffer("第一行\r\n第二行\r\n第三行")
	if b.LineEnding() != text.CRLF {
		t.Fatalf("LineEnding() = %v, want CRLF", b.LineEnding())
	}
	if got := b.String(); got != "第一行\n第二行\n第三行" {
		t.Fatalf("String() = %q", got)
	}
	if got := b.Snapshot().DiskString(); got != "第一行\r\n第二行\r\n第三行" {
		t.Fatalf("DiskString() = %q", got)
	}

	// 先触发行索引建立，再做跨行与单行编辑验证增量行表与扩容一致性。
	_ = b.LineCount()
	b.Replace(0, len("第一行"), "Header")
	b.Replace(b.Len(), b.Len(), "\r\n尾部内容🎉")
	mid := len("Header\n")
	b.Replace(mid, mid+len("第二行"), strings.Repeat("中", 100))
	if b.LineCount() != 4 {
		t.Fatalf("LineCount() = %d, want 4", b.LineCount())
	}
	if got := b.LineText(0); got != "Header" {
		t.Fatalf("LineText(0) = %q, want Header", got)
	}
	if got := b.LineText(3); got != "尾部内容🎉" {
		t.Fatalf("LineText(3) = %q, want 尾部内容🎉", got)
	}

	// 零宽偏移落在多字节汉字内部时，纯插入或空替换不得误删该字符；非法 UTF-8 经净化后撤销不损坏相邻字符。
	cn := text.NewBuffer("中文")
	if removed := cn.Replace(1, 1, ""); removed != "" || cn.String() != "中文" || cn.Revision() != 0 {
		t.Fatalf("zero-width no-op corrupted buffer: removed=%q text=%q rev=%d", removed, cn.String(), cn.Revision())
	}
	if removed := cn.Replace(1, 1, "X"); removed != "" || cn.String() != "X中文" {
		t.Fatalf("zero-width mid-rune insert corrupted buffer: removed=%q text=%q", removed, cn.String())
	}
	badUTF8 := text.NewBuffer("AB")
	bh := text.NewHistory()
	txBad, err := text.ApplyChanges(badUTF8, []text.Change{{Start: 1, End: 1, Insert: "\x80"}}, text.Caret(1), text.Caret(4), text.MergeNone, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bh.Push(txBad)
	if _, _, ok := bh.Undo(badUTF8); !ok || badUTF8.String() != "AB" {
		t.Fatalf("undo after invalid UTF-8 insert corrupted buffer: got %q, want AB", badUTF8.String())
	}
}

func TestUTF16ConversionChineseAndEmoji(t *testing.T) {
	src := "Hello 世界\n🚀 Emoji 测🧪试\n\n末行😀!"
	b := text.NewBuffer(src)
	// 先查询建立增量行表，再在中间做插入、换行拆分与合并，验证增量行表与全量完全一致。
	_ = b.UTF16Len()
	insertAt := len("Hello ")
	b.Replace(insertAt, insertAt, "🌟\n新增")
	b.Replace(insertAt+len("🌟"), insertAt+len("🌟\n"), "")
	full := b.String()

	u16 := 0
	for i, r := range full {
		if got := b.ByteToUTF16(i); got != u16 {
			t.Fatalf("ByteToUTF16(%d) = %d, want %d", i, got, u16)
		}
		if got := b.UTF16ToByte(u16); got != i {
			t.Fatalf("UTF16ToByte(%d) = %d, want %d", u16, got, i)
		}
		u16 += utf16.RuneLen(r)
	}

	if b.UTF16Len() != u16 {
		t.Fatalf("UTF16Len() = %d, want %d", b.UTF16Len(), u16)
	}

	if got := b.UTF16ToByte(u16); got != len(full) {
		t.Fatalf("UTF16ToByte(end) = %d, want %d", got, len(full))
	}

	// 代理对中间向下对齐，且字符串辅助函数与 Buffer 保持一致。
	emojiByte := len("Hello ")
	emojiU16 := b.ByteToUTF16(emojiByte)
	if got := b.UTF16ToByte(emojiU16 + 1); got != emojiByte {
		t.Fatalf("surrogate middle UTF16ToByte(%d) = %d, want %d", emojiU16+1, got, emojiByte)
	}
	if got := text.ByteToUTF16InString("🚀a", 1); got != 0 {
		t.Fatalf("ByteToUTF16InString mid-rune = %d, want 0", got)
	}
}

func TestTransactionMapOffsetAndHistory(t *testing.T) {
	initial := "第一段内容\n第二段内容\n第三段内容"
	b := text.NewBuffer(initial)
	h := text.NewHistory()
	now := time.Now()

	thirdStart := len("第一段内容\n第二段内容\n")
	// 故意使用反向选区，验证 MapSelection 保留方向。
	paneBSel := text.Selection{Anchor: thirdStart + len("第三段"), Head: thirdStart}

	p := len("第一段内容")
	for i, ch := range []string{"a", "b", "c"} {
		tx, err := text.ApplyChanges(b, []text.Change{{Start: p + i, End: p + i, Insert: ch}},
			text.Caret(p+i), text.Caret(p+i+1), text.MergeInsert, now.Add(time.Duration(i)*100*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		h.Push(tx)
		paneBSel = tx.MapSelection(paneBSel, b)
	}

	if !paneBSel.Reversed() || b.Slice(paneBSel.Min(), paneBSel.Max()) != "第三段" {
		t.Fatalf("pane B reversed selection drifted: sel=%+v text=%q", paneBSel, b.Slice(paneBSel.Min(), paneBSel.Max()))
	}

	txReplace, err := text.ApplyChanges(b, []text.Change{{Start: 0, End: len("第一段"), Insert: "首段"}},
		text.Selection{Anchor: 0, Head: len("第一段")}, text.Caret(len("首段")), text.MergeNone, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	h.Push(txReplace)
	paneBSel = txReplace.MapSelection(paneBSel, b)

	// 重叠变更必须被拒绝且不污染缓冲区。
	beforeSnap := b.String()
	if _, err := text.ApplyChanges(b, []text.Change{{Start: 0, End: 6, Insert: "A"}, {Start: 3, End: 9, Insert: "B"}},
		text.Caret(0), text.Caret(0), text.MergeNone, now); !errors.Is(err, text.ErrOverlappingChanges) {
		t.Fatalf("expected ErrOverlappingChanges, got %v", err)
	}
	if b.String() != beforeSnap {
		t.Fatal("buffer mutated on rejected overlapping transaction")
	}

	// 验证相邻变更下的 MapOffset 连续推进。
	adjBuf := text.NewBuffer("abcdef")
	adjTx, err := text.ApplyChanges(adjBuf, []text.Change{
		{Start: 0, End: 2, Insert: "X"},
		{Start: 2, End: 2, Insert: "YYY"},
	}, text.Caret(2), text.Caret(4), text.MergeNone, now)
	if err != nil {
		t.Fatal(err)
	}
	if adjBuf.Revision() != 1 {
		t.Fatalf("multi-change transaction bumped revision %d times, want 1", adjBuf.Revision())
	}
	if got := adjTx.MapOffset(2, true); got != 4 {
		t.Fatalf("adjacent MapOffset(2, true) = %d, want 4", got)
	}

	// Undo / Redo 完整闭环。
	undoTx, sel, ok := h.Undo(b)
	if !ok {
		t.Fatal("expected first Undo to succeed")
	}
	paneBSel = undoTx.MapSelection(paneBSel, b)
	if got := b.String(); got != "第一段内容abc\n第二段内容\n第三段内容" {
		t.Fatalf("after first Undo = %q", got)
	}
	if sel != (text.Selection{Anchor: 0, Head: len("第一段")}) {
		t.Fatalf("restored sel = %+v", sel)
	}
	if got := b.Slice(paneBSel.Min(), paneBSel.Max()); got != "第三段" {
		t.Fatalf("pane B selection drifted after Undo: got %q, want 第三段", got)
	}

	if _, _, ok := h.Undo(b); !ok || b.String() != initial {
		t.Fatalf("after second Undo = %q, want %q", b.String(), initial)
	}
	for range 2 {
		if _, _, ok := h.Redo(b); !ok {
			t.Fatal("expected Redo to succeed")
		}
	}
	if got := b.String(); got != "首段内容abc\n第二段内容\n第三段内容" {
		t.Fatalf("after Redo = %q", got)
	}
}

func TestSnapshotAfterEdit(t *testing.T) {
	// 首行与主行尾不同，编辑后应按多数行尾落盘，并保持旧快照不变。
	for _, tc := range []struct{ input, disk string }{
		{"a\nb\r\nc\r\nd", "A\r\nb\r\nc\r\nd"},
		{"a\r\nb\nc\nd", "A\nb\nc\nd"},
	} {
		b := text.NewBuffer(tc.input)
		before := b.Snapshot()
		b.Replace(0, 1, "A")
		after := b.Snapshot()
		if before.Text != "a\nb\nc\nd" || before.Revision != 0 {
			t.Fatalf("old snapshot changed: %+v", before)
		}
		if got := after.DiskString(); got != tc.disk || after.Revision != 1 {
			t.Fatalf("input %q: disk = %q, revision = %d, want %q, 1", tc.input, got, after.Revision, tc.disk)
		}
	}
}
