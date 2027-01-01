package text

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

// ErrOverlappingChanges 表示同一次事务中包含相互重叠的编辑区间。
var ErrOverlappingChanges = errors.New("text: 同一事务内的编辑区间不可重叠")

// Selection 表示缓冲区内的主选区，Anchor 为起点，Head 为活动光标端。
type Selection struct {
	Anchor int
	Head   int
}

// Caret 返回单点光标选区。
func Caret(pos int) Selection {
	return Selection{Anchor: pos, Head: pos}
}

// Empty 报告选区是否折叠为单点光标。
func (s Selection) Empty() bool {
	return s.Anchor == s.Head
}

// Min 返回选区较小的字节偏移。
func (s Selection) Min() int {
	return min(s.Anchor, s.Head)
}

// Max 返回选区较大的字节偏移。
func (s Selection) Max() int {
	return max(s.Anchor, s.Head)
}

// Reversed 报告活动光标端是否位于锚点之前。
func (s Selection) Reversed() bool {
	return s.Head < s.Anchor
}

// Change 表示应用于旧文档快照的一处字节替换。
type Change struct {
	Start  int
	End    int
	Insert string
}

// MergeKind 区分编辑来源以决定是否可与前一条历史合并。
type MergeKind uint8

const (
	// MergeNone 独立撤销单元（粘贴、格式化、IME 上屏、表格变更等）。
	MergeNone MergeKind = iota
	// MergeInsert 连续单字符普通输入。
	MergeInsert
	// MergeDelete 连续单字符退格或前向删除。
	MergeDelete
)

// Transaction 表示一次已提交的原子编辑及其逆向还原数据。
type Transaction struct {
	Changes   []Change // 按升序且互不重叠的旧文档坐标变更
	Inverse   []Change // 应用于新文档即可完整还原的逆向变更
	BeforeSel Selection
	AfterSel  Selection
	Revision  uint64
	MergeKind MergeKind
	Timestamp time.Time
}

// ApplyChanges 对 Buffer 原子应用一组互不重叠的变更并返回对应 Transaction。
// 字符边界对齐后若发现区间重叠，不修改 Buffer 并返回 ErrOverlappingChanges；
// 空变更自动忽略，整笔非空事务仅递增一次 Revision。
func ApplyChanges(b *Buffer, changes []Change, beforeSel, afterSel Selection, merge MergeKind, now time.Time) (Transaction, error) {
	if len(changes) == 0 {
		return Transaction{
			BeforeSel: beforeSel,
			AfterSel:  afterSel,
			Revision:  b.Revision(),
			MergeKind: merge,
			Timestamp: now,
		}, nil
	}

	sorted := slices.Clone(changes)
	slices.SortFunc(sorted, func(a, c Change) int {
		if d := cmp.Compare(a.Start, c.Start); d != 0 {
			return d
		}
		return cmp.Compare(a.End, c.End)
	})

	// 统一净化 UTF-8 与换行、对齐到合法字符边界、剔除空变更，并校验严格非重叠。
	norm := make([]Change, 0, len(sorted))
	for _, ch := range sorted {
		s, e := b.snapRange(ch.Start, ch.End)
		ins := sanitizeInput(ch.Insert)
		if s == e && len(ins) == 0 {
			continue
		}
		if len(norm) > 0 && s < norm[len(norm)-1].End {
			return Transaction{}, ErrOverlappingChanges
		}
		norm = append(norm, Change{
			Start:  s,
			End:    e,
			Insert: ins,
		})
	}

	if len(norm) == 0 {
		return Transaction{
			BeforeSel: beforeSel,
			AfterSel:  afterSel,
			Revision:  b.Revision(),
			MergeKind: merge,
			Timestamp: now,
		}, nil
	}

	// 顺序应用并累计偏移漂移，整笔事务仅递增一次 Revision。
	inverse := make([]Change, len(norm))
	delta := 0
	for i, ch := range norm {
		curStart := ch.Start + delta
		curEnd := ch.End + delta
		removed := b.replaceRaw(curStart, curEnd, ch.Insert)
		inverse[i] = Change{
			Start:  curStart,
			End:    curStart + len(ch.Insert),
			Insert: removed,
		}
		delta += len(ch.Insert) - (ch.End - ch.Start)
	}
	b.revision++
	b.cachedSnap = nil

	return Transaction{
		Changes:   norm,
		Inverse:   inverse,
		BeforeSel: beforeSel,
		AfterSel:  afterSel,
		Revision:  b.Revision(),
		MergeKind: merge,
		Timestamp: now,
	}, nil
}

// MapOffset 将旧文档中的字节偏移映射到本次事务之后的新文档偏移。
// 当偏移正好落在插入点上时，biasRight 为 true 偏向插入后方，为 false 偏向插入前方。
func (tx Transaction) MapOffset(pos int, biasRight bool) int {
	delta := 0
	for _, ch := range tx.Changes {
		insLen := len(ch.Insert)
		if pos < ch.Start {
			return pos + delta
		}
		if ch.Start == ch.End {
			if pos == ch.Start && !biasRight {
				return pos + delta
			}
			delta += insLen
			continue
		}
		if pos < ch.End {
			if biasRight {
				return ch.Start + delta + insLen
			}
			return ch.Start + delta
		}
		delta += insLen - (ch.End - ch.Start)
	}
	return pos + delta
}

// MapSelection 将旧文档选区映射到本次事务之后的新文档坐标，保持反向选区语义并钳制到缓冲区范围。
func (tx Transaction) MapSelection(sel Selection, buf *Buffer) Selection {
	if sel.Empty() {
		p := tx.MapOffset(sel.Head, true)
		if buf != nil {
			p = buf.SnapToRuneBoundary(clamp(p, 0, buf.Len()), false)
		}
		return Caret(p)
	}
	start := tx.MapOffset(sel.Min(), false)
	end := tx.MapOffset(sel.Max(), true)
	if buf != nil {
		start = buf.SnapToRuneBoundary(clamp(start, 0, buf.Len()), false)
		end = buf.SnapToRuneBoundary(clamp(end, 0, buf.Len()), false)
	}
	if sel.Reversed() {
		return Selection{Anchor: end, Head: start}
	}
	return Selection{Anchor: start, Head: end}
}

const (
	defaultMergeWindow    = 750 * time.Millisecond
	defaultMaxUndoEntries = 500
	defaultMaxUndoBytes   = 16 << 20
)

// History 管理单个文档会话的撤销与重做栈，带条目数与内存预算上限。
type History struct {
	undo        []Transaction
	redo        []Transaction
	undoBytes   int
	mergeWindow time.Duration
	maxEntries  int
	maxBytes    int
	mergeBroken bool
}

// NewHistory 创建默认撤销历史管理器。
func NewHistory() *History {
	return &History{
		mergeWindow: defaultMergeWindow,
		maxEntries:  defaultMaxUndoEntries,
		maxBytes:    defaultMaxUndoBytes,
	}
}

// BreakMerge 显式切断下一次编辑与前一条历史的自动合并。
func (h *History) BreakMerge() {
	h.mergeBroken = true
}

// Push 记录一次已提交事务，清空重做栈，并在满足条件时与前一条同类型单步输入合并。
func (h *History) Push(tx Transaction) {
	if len(tx.Changes) == 0 {
		return
	}
	h.redo = h.redo[:0]

	if !h.mergeBroken && len(h.undo) > 0 && h.canMerge(h.undo[len(h.undo)-1], tx) {
		prev := &h.undo[len(h.undo)-1]
		oldBytes := txByteCost(*prev)
		merged := mergeAdjacent(*prev, tx)
		*prev = merged
		h.undoBytes += txByteCost(merged) - oldBytes
		h.evictIfNeeded()
		return
	}

	h.mergeBroken = false
	h.undo = append(h.undo, tx)
	h.undoBytes += txByteCost(tx)
	h.evictIfNeeded()
}

// PushCoalesceLast 将紧随前一条提交后的替换事务（如 GTK / Windows IMM32 先 UnmarkText 再 ReplaceText）
// 合并为单个撤销单元；若无法与前一条构成精确连续替换，则回退为普通 Push。
func (h *History) PushCoalesceLast(tx Transaction) {
	if len(tx.Changes) == 0 {
		return
	}
	if len(h.undo) > 0 && len(tx.Changes) == 1 {
		prev := &h.undo[len(h.undo)-1]
		if len(prev.Changes) == 1 && len(prev.Inverse) == 1 {
			pCh := prev.Changes[0]
			pInv := prev.Inverse[0]
			nCh := tx.Changes[0]
			if nCh.Start == pInv.Start && nCh.End == pInv.End {
				h.redo = h.redo[:0]
				oldBytes := txByteCost(*prev)
				combined := Transaction{
					Changes: []Change{{
						Start:  pCh.Start,
						End:    pCh.End,
						Insert: nCh.Insert,
					}},
					Inverse: []Change{{
						Start:  pCh.Start,
						End:    pCh.Start + len(nCh.Insert),
						Insert: pInv.Insert,
					}},
					BeforeSel: prev.BeforeSel,
					AfterSel:  tx.AfterSel,
					Revision:  tx.Revision,
					MergeKind: MergeNone,
					Timestamp: tx.Timestamp,
				}
				*prev = combined
				h.undoBytes += txByteCost(combined) - oldBytes
				h.mergeBroken = true
				h.evictIfNeeded()
				return
			}
		}
	}
	h.Push(tx)
}

// CanUndo 报告是否存在可撤销记录。
func (h *History) CanUndo() bool { return len(h.undo) > 0 }

// CanRedo 报告是否存在可重做记录。
func (h *History) CanRedo() bool { return len(h.redo) > 0 }

// Undo 撤销最近一条事务，返回应用到 Buffer 上的反向事务及恢复后的选区。
func (h *History) Undo(b *Buffer) (Transaction, Selection, bool) {
	if len(h.undo) == 0 {
		return Transaction{}, Selection{}, false
	}
	tx := h.undo[len(h.undo)-1]
	h.undo = h.undo[:len(h.undo)-1]
	h.undoBytes -= txByteCost(tx)
	h.mergeBroken = true

	applied, err := ApplyChanges(b, tx.Inverse, tx.AfterSel, tx.BeforeSel, MergeNone, time.Now())
	if err != nil {
		return Transaction{}, Selection{}, false
	}
	h.redo = append(h.redo, tx)
	return applied, tx.BeforeSel, true
}

// Redo 重做最近撤销的事务，返回重新应用后的事务及恢复后的选区。
func (h *History) Redo(b *Buffer) (Transaction, Selection, bool) {
	if len(h.redo) == 0 {
		return Transaction{}, Selection{}, false
	}
	tx := h.redo[len(h.redo)-1]
	h.redo = h.redo[:len(h.redo)-1]
	h.mergeBroken = true

	applied, err := ApplyChanges(b, tx.Changes, tx.BeforeSel, tx.AfterSel, MergeNone, time.Now())
	if err != nil {
		return Transaction{}, Selection{}, false
	}
	h.undo = append(h.undo, tx)
	h.undoBytes += txByteCost(tx)
	h.evictIfNeeded()
	return applied, tx.AfterSel, true
}

func (h *History) evictIfNeeded() {
	// 始终保留至少最新 1 条记录，确保单次大粘贴也可撤销。
	drop := 0
	for len(h.undo)-drop > 1 && (len(h.undo)-drop > h.maxEntries || h.undoBytes > h.maxBytes) {
		h.undoBytes -= txByteCost(h.undo[drop])
		drop++
	}
	if drop > 0 {
		h.undo = slices.Delete(h.undo, 0, drop)
	}
}

func txByteCost(tx Transaction) int {
	n := 0
	for _, ch := range tx.Changes {
		n += len(ch.Insert)
	}
	for _, ch := range tx.Inverse {
		n += len(ch.Insert)
	}
	return n
}

func (h *History) canMerge(prev, next Transaction) bool {
	if prev.MergeKind == MergeNone || prev.MergeKind != next.MergeKind {
		return false
	}
	if len(prev.Changes) != 1 || len(next.Changes) != 1 {
		return false
	}
	if !prev.Timestamp.IsZero() && !next.Timestamp.IsZero() {
		if next.Timestamp.Sub(prev.Timestamp) > h.mergeWindow {
			return false
		}
	}
	p := prev.Changes[0]
	n := next.Changes[0]
	switch prev.MergeKind {
	case MergeInsert:
		return p.Start == p.End && n.Start == n.End && n.Start == p.Start+len(p.Insert)
	case MergeDelete:
		if len(p.Insert) != 0 || len(n.Insert) != 0 {
			return false
		}
		return n.End == p.Start || n.Start == p.Start
	default:
		return false
	}
}

func mergeAdjacent(prev, next Transaction) Transaction {
	p := prev.Changes[0]
	n := next.Changes[0]
	pi := prev.Inverse[0]
	ni := next.Inverse[0]

	out := prev
	out.AfterSel = next.AfterSel
	out.Revision = next.Revision
	out.Timestamp = next.Timestamp

	switch prev.MergeKind {
	case MergeInsert:
		out.Changes = []Change{{Start: p.Start, End: p.End, Insert: p.Insert + n.Insert}}
		out.Inverse = []Change{{Start: pi.Start, End: pi.End + len(n.Insert), Insert: pi.Insert}}
	case MergeDelete:
		if n.End == p.Start {
			out.Changes = []Change{{Start: n.Start, End: p.End, Insert: ""}}
			out.Inverse = []Change{{Start: ni.Start, End: ni.Start, Insert: ni.Insert + pi.Insert}}
		} else {
			out.Changes = []Change{{Start: p.Start, End: p.End + (n.End - n.Start), Insert: ""}}
			out.Inverse = []Change{{Start: pi.Start, End: pi.Start, Insert: pi.Insert + ni.Insert}}
		}
	}
	return out
}
