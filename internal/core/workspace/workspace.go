// Package workspace 管理递归窗格树（Pane Tree）、多标签栈、
// 焦点切换、持久化映射以及窄屏下的无损降级几何计算，零 GUI 与零文件系统依赖。
package workspace

import (
	"errors"
	"math"
	"slices"
	"strings"
)

const (
	// DefaultIslandGap 是多窗格圆角岛之间的默认间隙（DIP）。
	DefaultIslandGap float32 = 6
	// MinSplitWidth 是横向多窗格拆分时单个窗格的最小保障宽度（DIP）。
	MinSplitWidth float32 = 300
	// MinSplitHeight 是纵向多窗格拆分时单个窗格的最小保障高度（DIP）。
	MinSplitHeight float32 = 200

	// SidebarDefaultWidth / Min / Max 定义侧栏岛的规范宽度阶梯（DIP，docs/ui.md §2.2）。
	SidebarDefaultWidth float32 = 248
	SidebarMinWidth     float32 = 180
	SidebarMaxWidth     float32 = 400

	// InspectorDefaultWidth / Min / Max 定义右侧检视抽屉的规范宽度阶梯（DIP，docs/ui.md §2.2）。
	InspectorDefaultWidth float32 = 260
	InspectorMinWidth     float32 = 220
	InspectorMaxWidth     float32 = 380

	minSplitShare   float32 = 0.05
	maxSplitShare   float32 = 0.95
	maxRestoreDepth         = 64
)

var (
	// ErrPaneNotFound 表示指定窗格不存在。
	ErrPaneNotFound = errors.New("workspace: 找不到指定窗格")
	// ErrTooNarrow 表示剩余空间不足以容纳新的同轴拆分。
	ErrTooNarrow = errors.New("workspace: 当前窗口空间不足，无法继续拆分")
)

// PaneID 是工作区内唯一的叶子窗格标识。
type PaneID uint32

// SplitID 是工作区内唯一的分割节点标识，用于只读 UI 投影回传拖动调整命令。
type SplitID uint32

// TabID 是工作区内唯一的标签标识。
type TabID uint64

// Axis 表示窗格拆分方向。
type Axis uint8

const (
	// AxisHorizontal 表示左右并排拆分。
	AxisHorizontal Axis = iota
	// AxisVertical 表示上下叠排拆分。
	AxisVertical
)

// SplitAxis 表示持久化到 state.json 中的窗格拆分方向。
type SplitAxis string

const (
	SplitAxisHorizontal SplitAxis = "horizontal"
	SplitAxisVertical   SplitAxis = "vertical"
)

// ViewMode 表示标签页的视图呈现模式（如所见即所得与纯源码），支持双态扩展按标签持久化。
type ViewMode string

const (
	ViewModeWYSIWYG ViewMode = ""
	ViewModeSource  ViewMode = "source"
)

// TabState 表示单个标签在持久化状态中的路径与窗格独立视图态。
type TabState struct {
	DocPath  string   `json:"path"`
	ViewMode ViewMode `json:"viewMode,omitempty"` // "" / "wysiwyg" | "source"
	ScrollY  float32  `json:"scrollY,omitzero"`
}

// PaneState 表示可持久化至 .cella/state.json 的递归窗格树节点。
type PaneState struct {
	ID     uint32     `json:"id,omitzero"`
	Tabs   []TabState `json:"tabs,omitempty"`
	Active int        `json:"active,omitzero"`
	Axis   SplitAxis  `json:"axis,omitempty"`
	Share  float32    `json:"share,omitzero"`
	First  *PaneState `json:"first,omitempty"`
	Second *PaneState `json:"second,omitempty"`
}

// Tab 表示窗格标签栏中的一个打开文档标签及其独立视图态。
type Tab struct {
	ID       TabID
	DocPath  string
	ViewMode ViewMode
	ScrollY  float32
}

// PaneNode 是递归窗格树节点，仅允许 LeafPane 或 SplitPane 实现。
type PaneNode interface {
	isPaneNode()
}

// LeafPane 表示承载一组文件标签的叶子窗格。
type LeafPane struct {
	ID     PaneID
	Tabs   []Tab
	Active int // 当前活动标签下标；无标签时为 -1
}

func (*LeafPane) isPaneNode() {}

// ActiveTab 返回当前活动标签指针，无标签时返回 nil。
func (p *LeafPane) ActiveTab() *Tab {
	if p == nil || p.Active < 0 || p.Active >= len(p.Tabs) {
		return nil
	}
	return &p.Tabs[p.Active]
}

// SplitPane 表示将一个区域按指定方向和比例一分为二。
type SplitPane struct {
	ID     SplitID
	Axis   Axis
	Share  float32 // 前一半所占比例，范围 [0.05, 0.95]
	First  PaneNode
	Second PaneNode
}

func (*SplitPane) isPaneNode() {}

// Workspace 持有完整的工作区窗格树与活动焦点。
type Workspace struct {
	Root       PaneNode
	ActivePane PaneID

	nextPane  PaneID
	nextSplit SplitID
	nextTab   TabID
}

// New 创建默认的单窗格工作区。
func New() *Workspace {
	leaf := &LeafPane{ID: 1, Active: -1}
	return &Workspace{
		Root:       leaf,
		ActivePane: leaf.ID,
		nextPane:   2,
		nextSplit:  1,
		nextTab:    1,
	}
}

// Leaves 按从左到右、从上到下的前序顺序返回全部叶子窗格。
func (w *Workspace) Leaves() []*LeafPane {
	var out []*LeafPane
	collectLeaves(w.Root, &out)
	return out
}

func collectLeaves(node PaneNode, out *[]*LeafPane) {
	switch n := node.(type) {
	case *LeafPane:
		*out = append(*out, n)
	case *SplitPane:
		collectLeaves(n.First, out)
		collectLeaves(n.Second, out)
	}
}

// FindPane 按 PaneID 查找叶子窗格。
func (w *Workspace) FindPane(id PaneID) *LeafPane {
	for _, p := range w.Leaves() {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// FocusPane 切换活动窗格；若窗格不存在返回 false。
func (w *Workspace) FocusPane(id PaneID) bool {
	if w.FindPane(id) == nil {
		return false
	}
	w.ActivePane = id
	return true
}

// SetSplitShare 封装调整指定分割线的比例，拒绝 NaN/Inf 并钳制到安全区间。
func (w *Workspace) SetSplitShare(id SplitID, share float32) bool {
	if !isFinite32(share) {
		return false
	}
	sp := findSplit(w.Root, id)
	if sp == nil {
		return false
	}
	sp.Share = clamp32(share, minSplitShare, maxSplitShare)
	return true
}

// ResetSplitShare 将指定分割线恢复为等分（0.5）。
func (w *Workspace) ResetSplitShare(id SplitID) bool {
	return w.SetSplitShare(id, 0.5)
}

func findSplit(node PaneNode, id SplitID) *SplitPane {
	sp, ok := node.(*SplitPane)
	if !ok {
		return nil
	}
	if sp.ID == id {
		return sp
	}
	if hit := findSplit(sp.First, id); hit != nil {
		return hit
	}
	return findSplit(sp.Second, id)
}

// OpenTab 在指定窗格打开或激活文档标签，返回标签对象与是否新建。
func (w *Workspace) OpenTab(paneID PaneID, docPath string) (Tab, bool, error) {
	p := w.FindPane(paneID)
	if p == nil {
		return Tab{}, false, ErrPaneNotFound
	}
	for i, t := range p.Tabs {
		if t.DocPath == docPath {
			p.Active = i
			w.ActivePane = p.ID
			return t, false, nil
		}
	}
	tab := Tab{ID: w.nextTab, DocPath: docPath}
	w.nextTab++
	p.Tabs = append(p.Tabs, tab)
	p.Active = len(p.Tabs) - 1
	w.ActivePane = p.ID
	return tab, true, nil
}

// ActivateTab 激活指定窗格内的某个标签。
func (w *Workspace) ActivateTab(paneID PaneID, tabID TabID) bool {
	p := w.FindPane(paneID)
	if p == nil {
		return false
	}
	idx := slices.IndexFunc(p.Tabs, func(t Tab) bool { return t.ID == tabID })
	if idx < 0 {
		return false
	}
	p.Active = idx
	w.ActivePane = p.ID
	return true
}

// CloseTab 关闭指定窗格内的标签：优先激活右邻，其次左邻。
// 若该窗格变空且工作区存在其他窗格，自动合并移除该空窗格。
func (w *Workspace) CloseTab(paneID PaneID, tabID TabID) bool {
	p := w.FindPane(paneID)
	if p == nil {
		return false
	}
	idx := slices.IndexFunc(p.Tabs, func(t Tab) bool { return t.ID == tabID })
	if idx < 0 {
		return false
	}
	p.Tabs = slices.Delete(p.Tabs, idx, idx+1)
	switch {
	case len(p.Tabs) == 0:
		p.Active = -1
		if len(w.Leaves()) > 1 {
			w.ClosePane(paneID)
		}
	case p.Active > idx:
		p.Active--
	case p.Active >= len(p.Tabs):
		p.Active = len(p.Tabs) - 1
	}
	return true
}

// ReorderTab 在同一窗格内移动标签顺序，活动标签保持不变。
func (w *Workspace) ReorderTab(paneID PaneID, fromIdx, toIdx int) bool {
	p := w.FindPane(paneID)
	if p == nil || fromIdx < 0 || fromIdx >= len(p.Tabs) || toIdx < 0 || toIdx >= len(p.Tabs) || fromIdx == toIdx {
		return false
	}
	activeID := TabID(0)
	if cur := p.ActiveTab(); cur != nil {
		activeID = cur.ID
	}
	moved := p.Tabs[fromIdx]
	p.Tabs = slices.Delete(p.Tabs, fromIdx, fromIdx+1)
	p.Tabs = slices.Insert(p.Tabs, toIdx, moved)
	if activeID != 0 {
		p.Active = slices.IndexFunc(p.Tabs, func(t Tab) bool { return t.ID == activeID })
	}
	return true
}

// MoveTabToPane 将标签从一个窗格移动到另一个窗格的指定位置（insertIdx < 0 表示追加末尾）。
// 若目标窗格已打开同一路径，则激活目标标签并移除源标签；源窗格为空时自动合并。
func (w *Workspace) MoveTabToPane(fromPane PaneID, tabID TabID, toPane PaneID, insertIdx int) bool {
	if fromPane == toPane {
		return false
	}
	src := w.FindPane(fromPane)
	dst := w.FindPane(toPane)
	if src == nil || dst == nil {
		return false
	}
	srcIdx := slices.IndexFunc(src.Tabs, func(t Tab) bool { return t.ID == tabID })
	if srcIdx < 0 {
		return false
	}
	moved := src.Tabs[srcIdx]

	if dupIdx := slices.IndexFunc(dst.Tabs, func(t Tab) bool { return t.DocPath == moved.DocPath }); dupIdx >= 0 {
		dst.Active = dupIdx
		w.ActivePane = dst.ID
		w.CloseTab(fromPane, tabID)
		return true
	}

	if insertIdx < 0 || insertIdx > len(dst.Tabs) {
		insertIdx = len(dst.Tabs)
	}
	dst.Tabs = slices.Insert(dst.Tabs, insertIdx, moved)
	dst.Active = insertIdx
	w.ActivePane = dst.ID

	w.CloseTab(fromPane, tabID)
	return true
}

// RenameDocPath 在所有窗格标签中同步更新已移动或重命名文件/目录的路径，
// 支持目录前缀迁移并在同窗格目标已存在时自动去重。
func (w *Workspace) RenameDocPath(oldPath, newPath string) {
	if oldPath == "" || newPath == "" || oldPath == newPath {
		return
	}
	prefix := oldPath + "/"
	for _, p := range w.Leaves() {
		activeID := TabID(0)
		if cur := p.ActiveTab(); cur != nil {
			activeID = cur.ID
		}
		for i := range p.Tabs {
			if p.Tabs[i].DocPath == oldPath {
				p.Tabs[i].DocPath = newPath
			} else if rest, ok := strings.CutPrefix(p.Tabs[i].DocPath, prefix); ok {
				p.Tabs[i].DocPath = newPath + "/" + rest
			}
		}

		// 去重同窗格内可能撞车的路径，保持顺序并修正活动下标。
		seen := make(map[string]int, len(p.Tabs))
		dedup := make([]Tab, 0, len(p.Tabs))
		activeIdx := -1
		for _, t := range p.Tabs {
			if existingIdx, ok := seen[t.DocPath]; ok {
				if t.ID == activeID {
					activeIdx = existingIdx
				}
				continue
			}
			seen[t.DocPath] = len(dedup)
			if t.ID == activeID {
				activeIdx = len(dedup)
			}
			dedup = append(dedup, t)
		}
		p.Tabs = dedup
		if len(p.Tabs) == 0 {
			p.Active = -1
		} else if activeIdx >= 0 {
			p.Active = activeIdx
		} else {
			p.Active = min(max(0, p.Active), len(p.Tabs)-1)
		}
	}
}

// Split 在目标窗格按 axis 拆分出新窗格；当拆分会导致目标或新窗格无法容纳（或挤出已有可见窗格）时拒绝拆分。
func (w *Workspace) Split(atPane PaneID, axis Axis, before bool, initialDocPath string, totalW, totalH, gap float32) (PaneID, error) {
	if w.FindPane(atPane) == nil {
		return 0, ErrPaneNotFound
	}
	if !isFinite32(gap) || gap <= 0 {
		gap = DefaultIslandGap
	}

	beforeLayout := w.ComputeLayout(totalW, totalH, gap)
	if _, ok := beforeLayout.RectOf(atPane); !ok {
		return 0, ErrTooNarrow
	}

	newLeaf := &LeafPane{ID: w.nextPane, Active: -1}
	candidateRoot, splitDone := withSplitNode(w.Root, atPane, w.nextSplit, axis, before, newLeaf)
	if !splitDone {
		return 0, ErrPaneNotFound
	}
	candidate := Workspace{Root: candidateRoot, ActivePane: newLeaf.ID}
	afterLayout := candidate.ComputeLayout(totalW, totalH, gap)

	_, hasAt := afterLayout.RectOf(atPane)
	_, hasNew := afterLayout.RectOf(newLeaf.ID)
	if !hasAt || !hasNew || len(afterLayout.Hidden) > len(beforeLayout.Hidden) {
		return 0, ErrTooNarrow
	}

	w.nextPane++
	w.nextSplit++
	if initialDocPath != "" {
		tab := Tab{ID: w.nextTab, DocPath: initialDocPath}
		w.nextTab++
		newLeaf.Tabs = []Tab{tab}
		newLeaf.Active = 0
	}

	w.Root = candidateRoot
	w.ActivePane = newLeaf.ID
	return newLeaf.ID, nil
}

// SplitMoveTab 将 fromPane 中的 tabID 拆出至 atPane 的指定方向新窗格并激活新窗格。
// 若 fromPane 仅剩该标签，则在候选布局验证阶段先折叠 fromPane 再校验空间约束，
// 从而支持窄窗下将 `[A | B]` 拖拽重组为 `[B | A]` 或 `[B / A]`，拒绝时原树零改动。
func (w *Workspace) SplitMoveTab(fromPane PaneID, tabID TabID, atPane PaneID, axis Axis, before bool, totalW, totalH, gap float32) (PaneID, error) {
	src := w.FindPane(fromPane)
	at := w.FindPane(atPane)
	if src == nil || at == nil {
		return 0, ErrPaneNotFound
	}
	srcIdx := slices.IndexFunc(src.Tabs, func(t Tab) bool { return t.ID == tabID })
	if srcIdx < 0 {
		return 0, ErrPaneNotFound
	}
	// 单标签窗格拖向自身边缘属于无意义自拆，直接忽略。
	if fromPane == atPane && len(src.Tabs) <= 1 {
		return 0, ErrTooNarrow
	}
	if !isFinite32(gap) || gap <= 0 {
		gap = DefaultIslandGap
	}

	beforeLayout := w.ComputeLayout(totalW, totalH, gap)
	if _, ok := beforeLayout.RectOf(atPane); !ok {
		return 0, ErrTooNarrow
	}

	baseRoot := w.Root
	collapsingSrc := fromPane != atPane && len(src.Tabs) == 1
	if collapsingSrc {
		nextRoot, removed := withoutLeafNode(baseRoot, fromPane)
		if !removed {
			return 0, ErrPaneNotFound
		}
		baseRoot = nextRoot
	}

	newLeaf := &LeafPane{ID: w.nextPane, Active: -1}
	candidateRoot, splitDone := withSplitNode(baseRoot, atPane, w.nextSplit, axis, before, newLeaf)
	if !splitDone {
		return 0, ErrPaneNotFound
	}
	candidate := Workspace{Root: candidateRoot, ActivePane: newLeaf.ID}
	afterLayout := candidate.ComputeLayout(totalW, totalH, gap)

	_, hasAt := afterLayout.RectOf(atPane)
	_, hasNew := afterLayout.RectOf(newLeaf.ID)
	if !hasAt || !hasNew || len(afterLayout.Hidden) > len(beforeLayout.Hidden) {
		return 0, ErrTooNarrow
	}

	moved := src.Tabs[srcIdx]
	w.nextPane++
	w.nextSplit++
	newLeaf.Tabs = []Tab{moved}
	newLeaf.Active = 0

	if !collapsingSrc {
		src.Tabs = slices.Delete(src.Tabs, srcIdx, srcIdx+1)
		switch {
		case len(src.Tabs) == 0:
			src.Active = -1
		case src.Active > srcIdx:
			src.Active--
		case src.Active >= len(src.Tabs):
			src.Active = len(src.Tabs) - 1
		}
	}

	w.Root = candidateRoot
	w.ActivePane = newLeaf.ID
	return newLeaf.ID, nil
}

func withoutLeafNode(node PaneNode, target PaneID) (PaneNode, bool) {
	s, ok := node.(*SplitPane)
	if !ok {
		return node, false
	}
	if leaf, ok := s.First.(*LeafPane); ok && leaf.ID == target {
		return s.Second, true
	}
	if leaf, ok := s.Second.(*LeafPane); ok && leaf.ID == target {
		return s.First, true
	}
	if nextFirst, removed := withoutLeafNode(s.First, target); removed {
		return &SplitPane{ID: s.ID, Axis: s.Axis, Share: s.Share, First: nextFirst, Second: s.Second}, true
	}
	if nextSecond, removed := withoutLeafNode(s.Second, target); removed {
		return &SplitPane{ID: s.ID, Axis: s.Axis, Share: s.Share, First: s.First, Second: nextSecond}, true
	}
	return node, false
}

func withSplitNode(node PaneNode, at PaneID, splitID SplitID, axis Axis, before bool, newLeaf *LeafPane) (PaneNode, bool) {
	switch n := node.(type) {
	case *LeafPane:
		if n.ID != at {
			return n, false
		}
		if before {
			return &SplitPane{ID: splitID, Axis: axis, Share: 0.5, First: newLeaf, Second: n}, true
		}
		return &SplitPane{ID: splitID, Axis: axis, Share: 0.5, First: n, Second: newLeaf}, true
	case *SplitPane:
		if first, ok := withSplitNode(n.First, at, splitID, axis, before, newLeaf); ok {
			return &SplitPane{
				ID:     n.ID,
				Axis:   n.Axis,
				Share:  n.Share,
				First:  first,
				Second: n.Second,
			}, true
		}
		if second, ok := withSplitNode(n.Second, at, splitID, axis, before, newLeaf); ok {
			return &SplitPane{
				ID:     n.ID,
				Axis:   n.Axis,
				Share:  n.Share,
				First:  n.First,
				Second: second,
			}, true
		}
		return n, false
	default:
		return node, false
	}
}

// ClosePane 移除指定窗格并由其兄弟分支占满；仅剩一个窗格时不做移除。
func (w *Workspace) ClosePane(paneID PaneID) bool {
	if _, ok := w.Root.(*LeafPane); ok {
		return false
	}
	next, removed := removeNode(w.Root, paneID)
	if !removed {
		return false
	}
	w.Root = next
	if w.ActivePane == paneID {
		leaves := w.Leaves()
		if len(leaves) > 0 {
			w.ActivePane = leaves[0].ID
		}
	}
	return true
}

func removeNode(node PaneNode, target PaneID) (PaneNode, bool) {
	s, ok := node.(*SplitPane)
	if !ok {
		return node, false
	}
	if leaf, ok := s.First.(*LeafPane); ok && leaf.ID == target {
		return s.Second, true
	}
	if leaf, ok := s.Second.(*LeafPane); ok && leaf.ID == target {
		return s.First, true
	}
	if nextFirst, removed := removeNode(s.First, target); removed {
		s.First = nextFirst
		return s, true
	}
	if nextSecond, removed := removeNode(s.Second, target); removed {
		s.Second = nextSecond
		return s, true
	}
	return s, false
}

// ExportState 将当前窗格树导出为可持久化至 .cella/state.json 的结构。
func (w *Workspace) ExportState() *PaneState {
	return exportNode(w.Root)
}

func exportNode(node PaneNode) *PaneState {
	switch n := node.(type) {
	case *LeafPane:
		tabs := make([]TabState, len(n.Tabs))
		for i, t := range n.Tabs {
			scrollY := t.ScrollY
			if !isFinite32(scrollY) || scrollY < 0 {
				scrollY = 0
			}
			tabs[i] = TabState{
				DocPath:  t.DocPath,
				ViewMode: t.ViewMode,
				ScrollY:  scrollY,
			}
		}
		return &PaneState{
			ID:     uint32(n.ID),
			Tabs:   tabs,
			Active: max(0, n.Active),
		}
	case *SplitPane:
		axis := SplitAxisHorizontal
		if n.Axis == AxisVertical {
			axis = SplitAxisVertical
		}
		share := n.Share
		if !validShare(share) {
			share = 0.5
		}
		return &PaneState{
			Axis:   axis,
			Share:  share,
			First:  exportNode(n.First),
			Second: exportNode(n.Second),
		}
	default:
		return nil
	}
}

// Restore 从持久化状态恢复工作区：
// 自动过滤已失效路径、去重标签与窗格 ID、防止 uint32 溢出与过深嵌套、
// 保持活动标签定位准确、折叠空分屏叶子；空树或损坏时安全回退单窗格。
func Restore(state *PaneState, activePane uint32, exists func(docPath string) bool) *Workspace {
	if state == nil {
		return New()
	}
	w := &Workspace{nextPane: 1, nextSplit: 1, nextTab: 1}
	seenPanes := make(map[PaneID]bool)
	root := w.restoreNode(state, exists, seenPanes, 0)
	if root == nil {
		return New()
	}
	// 多窗格下移除因文件删除而变空的叶子窗格，保持与 CloseTab 相同的自动折叠不变量。
	root = pruneEmptyLeaves(root)
	if root == nil {
		return New()
	}

	w.Root = root
	if activePane > 0 && w.FindPane(PaneID(activePane)) != nil {
		w.ActivePane = PaneID(activePane)
	} else if leaves := w.Leaves(); len(leaves) > 0 {
		w.ActivePane = leaves[0].ID
	}
	return w
}

func (w *Workspace) restoreNode(st *PaneState, exists func(string) bool, seenPanes map[PaneID]bool, depth int) PaneNode {
	if st == nil || depth > maxRestoreDepth {
		return nil
	}
	// 只要存在任一子节点即按分割节点恢复，单边缺失时保留存活分支。
	if st.First != nil || st.Second != nil {
		first := w.restoreNode(st.First, exists, seenPanes, depth+1)
		second := w.restoreNode(st.Second, exists, seenPanes, depth+1)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		axis := AxisHorizontal
		if st.Axis == SplitAxisVertical {
			axis = AxisVertical
		}
		share := st.Share
		if !validShare(share) {
			share = 0.5
		}
		id := w.nextSplit
		w.nextSplit++
		return &SplitPane{
			ID:     id,
			Axis:   axis,
			Share:  share,
			First:  first,
			Second: second,
		}
	}

	id := w.allocRestoredPaneID(st.ID, seenPanes)
	leaf := &LeafPane{ID: id, Active: -1}

	wantActivePath := ""
	if st.Active >= 0 && st.Active < len(st.Tabs) {
		wantActivePath = st.Tabs[st.Active].DocPath
	}

	seenPaths := make(map[string]struct{}, len(st.Tabs))
	activeIdx := -1
	for _, ts := range st.Tabs {
		if ts.DocPath == "" {
			continue
		}
		if exists != nil && !exists(ts.DocPath) {
			continue
		}
		if _, dup := seenPaths[ts.DocPath]; dup {
			continue
		}
		seenPaths[ts.DocPath] = struct{}{}
		scrollY := ts.ScrollY
		if !isFinite32(scrollY) || scrollY < 0 {
			scrollY = 0
		}
		if ts.DocPath == wantActivePath {
			activeIdx = len(leaf.Tabs)
		}
		leaf.Tabs = append(leaf.Tabs, Tab{
			ID:       w.nextTab,
			DocPath:  ts.DocPath,
			ViewMode: ts.ViewMode,
			ScrollY:  scrollY,
		})
		w.nextTab++
	}
	if len(leaf.Tabs) > 0 {
		if activeIdx >= 0 {
			leaf.Active = activeIdx
		} else {
			leaf.Active = min(max(0, st.Active), len(leaf.Tabs)-1)
		}
	}
	return leaf
}

func (w *Workspace) allocRestoredPaneID(raw uint32, seen map[PaneID]bool) PaneID {
	// 防止零值、重复 ID 与接近 uint32 上限导致的溢出回绕。
	if raw > 0 && raw < math.MaxUint32-1024 {
		cand := PaneID(raw)
		if !seen[cand] {
			seen[cand] = true
			if cand >= w.nextPane {
				w.nextPane = cand + 1
			}
			return cand
		}
	}
	for seen[w.nextPane] || w.nextPane == 0 {
		w.nextPane++
	}
	id := w.nextPane
	seen[id] = true
	w.nextPane++
	return id
}

func pruneEmptyLeaves(node PaneNode) PaneNode {
	switch n := node.(type) {
	case *LeafPane:
		if len(n.Tabs) == 0 {
			return nil
		}
		return n
	case *SplitPane:
		first := pruneEmptyLeaves(n.First)
		second := pruneEmptyLeaves(n.Second)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		n.First = first
		n.Second = second
		return n
	default:
		return nil
	}
}

func validShare(v float32) bool {
	return isFinite32(v) && v >= minSplitShare && v <= maxSplitShare
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}
