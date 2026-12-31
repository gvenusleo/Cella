package workspace_test

import (
	"errors"
	"math"
	"slices"
	"testing"

	"cella/internal/core/workspace"
)

func TestTabsOrderCloseAndCrossPaneMove(t *testing.T) {
	ws := workspace.New()
	p1 := ws.ActivePane

	open := func(path string) workspace.Tab {
		t.Helper()
		tab, created, err := ws.OpenTab(p1, path)
		if err != nil || !created {
			t.Fatalf("OpenTab(%q): created=%v, err=%v", path, created, err)
		}
		return tab
	}
	open("a.md")
	t2 := open("b.md")
	t3 := open("c.md")

	if !ws.ReorderTab(p1, 2, 0) {
		t.Fatal("ReorderTab failed")
	}
	leaf1 := ws.FindPane(p1)
	if leaf1.ActiveTab().ID != t3.ID || leaf1.Tabs[0].ID != t3.ID {
		t.Fatalf("unexpected order after reorder: %+v, active=%d", leaf1.Tabs, leaf1.Active)
	}

	p2, err := ws.Split(p1, workspace.AxisHorizontal, false, "d.md", 1200, 800, 6)
	if err != nil {
		t.Fatalf("Split failed: %v", err)
	}
	if !ws.MoveTabToPane(p1, t2.ID, p2, 0) {
		t.Fatal("MoveTabToPane failed")
	}
	if got := ws.FindPane(p2).Tabs[0].DocPath; got != "b.md" {
		t.Fatalf("pane 2 first tab = %q, want b.md", got)
	}

	// 验证目录前缀重命名与同窗格去重。
	open("archive/sub.md")
	open("dir/sub.md")
	ws.RenameDocPath("dir", "archive")
	if p := ws.FindPane(p1); len(p.Tabs) != 3 || p.ActiveTab().DocPath != "archive/sub.md" {
		t.Fatalf("unexpected tabs after directory rename: %+v", p)
	}

	for _, tab := range slices.Clone(ws.FindPane(p2).Tabs) {
		ws.CloseTab(p2, tab.ID)
	}
	if len(ws.Leaves()) != 1 || ws.Leaves()[0].ID != p1 {
		t.Fatalf("expected pane 2 to collapse back to p1, leaves=%+v", ws.Leaves())
	}
}

func TestSplitConstraintsAndNarrowDegradation(t *testing.T) {
	ws := workspace.New()
	p1 := ws.ActivePane

	p2, err := ws.Split(p1, workspace.AxisHorizontal, false, "b.md", 708, 468, 6)
	if err != nil {
		t.Fatalf("expected horizontal 2-split to succeed at 708 width: %v", err)
	}
	if _, err := ws.Split(p2, workspace.AxisHorizontal, false, "c.md", 708, 468, 6); !errors.Is(err, workspace.ErrTooNarrow) {
		t.Fatalf("expected ErrTooNarrow for 3rd horizontal split at 708 width, got %v", err)
	}

	p3, err := ws.Split(p2, workspace.AxisHorizontal, false, "c.md", 1200, 800, 6)
	if err != nil {
		t.Fatalf("3-column split at 1200 width failed: %v", err)
	}
	ws.FocusPane(p3)

	narrow := ws.ComputeLayout(708, 468, 6)
	if _, ok := narrow.RectOf(p3); !ok {
		t.Fatal("active pane p3 must remain visible in narrow degradation")
	}
	if len(narrow.Hidden) == 0 {
		t.Fatalf("expected at least one pane hidden at 708 width for 3-column layout: %+v", narrow)
	}

	wide := ws.ComputeLayout(1200, 800, 6)
	if len(wide.Panes) != 3 || len(wide.Hidden) != 0 {
		t.Fatalf("expected all 3 panes restored at 1200 width, got panes=%d hidden=%d", len(wide.Panes), len(wide.Hidden))
	}

	// 有效比例应被接受，NaN 不得污染布局。
	if len(wide.Dividers) == 0 || !ws.SetSplitShare(wide.Dividers[0].SplitID, 0.4) || ws.SetSplitShare(wide.Dividers[0].SplitID, float32(math.NaN())) {
		t.Fatal("SplitID share control failed")
	}
}

func TestMirroredSplitDegradation(t *testing.T) {
	// 左右镜像的四栏布局缩窄后都应保留三栏，且活动窗格可见。
	for _, before := range []bool{false, true} {
		ws := workspace.New()
		first := ws.ActivePane
		for _, doc := range []string{"b.md", "c.md", "d.md"} {
			if _, err := ws.Split(ws.ActivePane, workspace.AxisHorizontal, before, doc, 1600, 800, 6); err != nil {
				t.Fatalf("Split(%q, before=%v): %v", doc, before, err)
			}
		}
		if !ws.FocusPane(first) {
			t.Fatal("first pane missing after split")
		}
		layout := ws.ComputeLayout(1000, 800, 6)
		if _, ok := layout.RectOf(first); !ok || len(layout.Panes) != 3 || len(layout.Hidden) != 1 {
			t.Fatalf("unexpected layout (before=%v): %+v", before, layout)
		}
	}
}

func TestWorkspaceRestoreHardening(t *testing.T) {
	// 损坏状态：重复 PaneID、uint32 边界 ID、被删除标签在前导致下标漂移、空分屏分支。
	corrupt := &workspace.PaneState{
		Axis:  workspace.SplitAxisHorizontal,
		Share: 0.5,
		First: &workspace.PaneState{
			ID: 0, // 分配 1
			Tabs: []workspace.TabState{
				{DocPath: "first.md"}, {DocPath: "gone.md"},
				{DocPath: "keep.md", ViewMode: "source", ScrollY: 88}, {DocPath: "last.md"},
			},
			Active: 2, // 删除前一项后，keep.md 应从下标 2 移至 1。
		},
		Second: &workspace.PaneState{
			Axis: workspace.SplitAxisVertical,
			First: &workspace.PaneState{
				ID:     1, // 与 First 冲突，必须自动去重分配新 ID
				Tabs:   []workspace.TabState{{DocPath: "other.md"}, {DocPath: "other.md"}},
				Active: 0,
			},
			Second: &workspace.PaneState{
				ID:   math.MaxUint32, // 边界溢出值且全删变空，应被折叠
				Tabs: []workspace.TabState{{DocPath: "gone2.md"}},
			},
		},
	}

	restored := workspace.Restore(corrupt, 1, func(docPath string) bool {
		return docPath != "gone.md" && docPath != "gone2.md"
	})

	leaves := restored.Leaves()
	if len(leaves) != 2 {
		t.Fatalf("expected empty split pane collapsed to 2 leaves, got %d", len(leaves))
	}
	if leaves[0].ID == leaves[1].ID {
		t.Fatalf("duplicate PaneID survived restore: %d", leaves[0].ID)
	}
	if tab := leaves[0].ActiveTab(); len(leaves[0].Tabs) != 3 || tab == nil || tab.DocPath != "keep.md" || tab.ViewMode != "source" || tab.ScrollY != 88 {
		t.Fatalf("active tab drifted or lost view state: %+v", tab)
	}
	if len(leaves[1].Tabs) != 1 {
		t.Fatalf("duplicate tab path not deduplicated: %+v", leaves[1].Tabs)
	}
	// 确认恢复后的树仍可正常 Split，不会因重复 ID 造成指针共享。
	if _, err := restored.Split(leaves[0].ID, workspace.AxisHorizontal, false, "new.md", 1200, 800, 6); err != nil {
		t.Fatalf("Split after restore failed: %v", err)
	}
	if len(restored.Leaves()) != 3 {
		t.Fatalf("expected 3 leaves after split, got %d", len(restored.Leaves()))
	}
}
