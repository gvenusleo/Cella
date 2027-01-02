package ui

import (
	"slices"

	"cella/internal/app"
	"cella/internal/core/workspace"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tabDragPayload 是跨标签栏重排与四向拖拽拆分的强类型拖放负载。
type tabDragPayload struct {
	FromPane workspace.PaneID
	TabID    workspace.TabID
	DocPath  string
}

type paneDropZone uint8

const (
	dropZoneNone paneDropZone = iota
	dropZoneCenter
	dropZoneLeft
	dropZoneRight
	dropZoneTop
	dropZoneBottom
)

func equalLayoutResult(a, b workspace.LayoutResult) bool {
	return slices.Equal(a.Panes, b.Panes) &&
		slices.Equal(a.Dividers, b.Dividers) &&
		slices.Equal(a.Hidden, b.Hidden)
}

func dividerLayoutOf(res workspace.LayoutResult, id workspace.SplitID) (workspace.DividerLayout, bool) {
	for _, d := range res.Dividers {
		if d.SplitID == id {
			return d, true
		}
	}
	return workspace.DividerLayout{}, false
}

// renderWorkspacePanes 渲染右侧主工作区：以 workspace.ComputeLayout 为几何权威，
// 为每个可见叶子窗格挂载独立的 10 DIP 圆角卡片岛（以稳定 PaneID 为键，拆分与拖拽零重挂载），
// 并在相邻岛之间的 6 DIP 间隙挂载无可见线的隐形分隔热区（支持拖动调比与双击 50/50 复位）。
func renderWorkspacePanes(
	proj *Projection,
	winSize ui.Reader[ui.Size],
	titleBar ui.Reader[ui.TitleBar],
	sidebarSlotW *ui.Memo[float32],
	inspectorSlotW *ui.Memo[float32],
) {
	c := ui.Current()
	computeSize := func(w, h, leftSlot, rightSlot float32) (float32, float32) {
		cw := max(0, w-theme.IslandMargin*2-leftSlot-rightSlot)
		ch := max(0, h-theme.IslandMargin*2)
		return cw, ch
	}

	contentSizeMemo := ui.NewMemo(func() ui.Size {
		sz := winSize.Get()
		cw, ch := computeSize(sz.Width, sz.Height, sidebarSlotW.Get(), inspectorSlotW.Get())
		return ui.Size{Width: cw, Height: ch}
	})
	ui.AfterFrame(func() {
		proj.ContentSize.Set(contentSizeMemo.Peek())
	})
	ui.Watch(contentSizeMemo.Get, func(next, _ ui.Size) {
		proj.ContentSize.Set(next)
	})
	ui.OnCleanup(func() {
		proj.ContentSize.Set(ui.Size{})
	})

	layoutMemo := ui.NewMemoFunc(func() workspace.LayoutResult {
		_ = proj.WorkspaceRev.Get()
		sz := winSize.Get()
		cw, ch := computeSize(sz.Width, sz.Height, sidebarSlotW.Get(), inspectorSlotW.Get())
		if cw <= 0 || ch <= 0 {
			// 测试或首帧尚未收到尺寸时给一个保底画布，避免空窗格。
			cw = max(cw, workspace.MinSplitWidth)
			ch = max(ch, workspace.MinSplitHeight)
		}
		return proj.Ctrl.Workspace().ComputeLayout(cw, ch, theme.IslandGap)
	}, equalLayoutResult)

	visiblePanes := ui.NewMemoFunc(func() []*PaneProjection {
		res := layoutMemo.Get()
		_ = proj.Panes.Get()
		out := make([]*PaneProjection, 0, len(res.Panes))
		for _, pl := range res.Panes {
			if pp := proj.Pane(pl.ID); pp != nil {
				out = append(out, pp)
			}
		}
		return out
	}, slices.Equal)

	visibleSplits := ui.NewMemoFunc(func() []workspace.SplitID {
		res := layoutMemo.Get()
		out := make([]workspace.SplitID, len(res.Dividers))
		for i, d := range res.Dividers {
			out[i] = d.SplitID
		}
		return out
	}, slices.Equal)

	ui.Box().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
		s.Position(s.Relative),
	).Children(func() {
		ui.For(visiblePanes, func(pp *PaneProjection) workspace.PaneID { return pp.ID }, func(pp *PaneProjection) {
			renderPaneIsland(proj, pp, layoutMemo, winSize, titleBar, sidebarSlotW, inspectorSlotW)
		})

		ui.For(visibleSplits, func(id workspace.SplitID) workspace.SplitID { return id }, func(splitID workspace.SplitID) {
			renderSplitDivider(c, proj, splitID, layoutMemo)
		})
	})
}

func renderSplitDivider(
	c *ui.Context,
	proj *Projection,
	splitID workspace.SplitID,
	layoutMemo *ui.Memo[workspace.LayoutResult],
) {
	dragging := ui.NewSignal(false)
	var (
		dragAxis       workspace.Axis
		dragStartCoord float32
		dragStartShare float32
		dragMinShare   float32
		dragMaxShare   float32
		dragAvailSpan  float32
	)

	stopDrag := func() {
		if dragging.Peek() {
			dragging.Set(false)
		}
	}
	ui.Watch(c.WindowActive().Get, func(active, _ bool) {
		if !active {
			stopDrag()
		}
	})

	ui.Box().
		Role(ui.RoleSplitter).
		Label("调整窗格分割比例").
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Button != 0 {
				if ev.Kind == ui.PointerPress {
					stopDrag()
				}
				return
			}
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Clicks == 2 {
					proj.Ctrl.Dispatch(app.ResetSplitShareCmd{SplitID: splitID})
					return
				}
				div, ok := dividerLayoutOf(layoutMemo.Peek(), splitID)
				if !ok {
					return
				}
				dragAxis = div.Axis
				dragStartShare = div.Share
				dragMinShare = div.MinShare
				dragMaxShare = div.MaxShare
				if div.Axis == workspace.AxisHorizontal {
					dragStartCoord = ev.Window.X
					dragAvailSpan = max(1, div.Area.W-theme.IslandGap)
				} else {
					dragStartCoord = ev.Window.Y
					dragAvailSpan = max(1, div.Area.H-theme.IslandGap)
				}
				dragging.Set(true)
			case ui.PointerMove:
				if !dragging.Peek() {
					return
				}
				var delta float32
				if dragAxis == workspace.AxisHorizontal {
					delta = ev.Window.X - dragStartCoord
				} else {
					delta = ev.Window.Y - dragStartCoord
				}
				nextShare := min(max(dragStartShare+delta/dragAvailSpan, dragMinShare), dragMaxShare)
				proj.Ctrl.Dispatch(app.SetSplitShareCmd{
					SplitID: splitID,
					Share:   nextShare,
				})
			case ui.PointerRelease, ui.PointerCancel:
				stopDrag()
			}
		}).
		Style(
			s.Position(s.Absolute),
			s.ZIndex(6),
			s.Background(s.Transparent),
			s.Dynamic(func() s.Attr {
				div, ok := dividerLayoutOf(layoutMemo.Get(), splitID)
				if !ok {
					return s.Of(s.Width(0), s.Height(0))
				}
				cur := s.CursorResizeEW
				if div.Axis == workspace.AxisVertical {
					cur = s.CursorResizeNS
				}
				return s.Of(
					s.Left(div.Rect.X),
					s.Top(div.Rect.Y),
					s.Width(div.Rect.W),
					s.Height(div.Rect.H),
					s.Cursor(cur),
				)
			}),
		)
}

// computePaneDropZone 根据指针相对内容区矩形的落点判定四向拆分边缘（10%，钳制在 32–96 DIP）或跨窗格移入中心区。
func computePaneDropZone(bounds ui.Rect, at ui.Point, samePane bool, tabCount int) paneDropZone {
	if bounds.W <= 0 || bounds.H <= 0 {
		return dropZoneNone
	}
	// 单标签窗格不允许拖向自身边缘自拆。
	if samePane && tabCount <= 1 {
		return dropZoneNone
	}
	bandX := min(max(bounds.W*0.10, 32), 96)
	bandY := min(max(bounds.H*0.10, 32), 96)

	dL := at.X - bounds.X
	dR := bounds.X + bounds.W - at.X
	dT := at.Y - bounds.Y
	dB := bounds.Y + bounds.H - at.Y

	bestZone := dropZoneNone
	bestNorm := float32(1.01) // 归一化距离 <= 1 才落入边缘带

	if dL >= 0 && dL <= bandX {
		if n := dL / bandX; n < bestNorm {
			bestNorm, bestZone = n, dropZoneLeft
		}
	}
	if dR >= 0 && dR <= bandX {
		if n := dR / bandX; n < bestNorm {
			bestNorm, bestZone = n, dropZoneRight
		}
	}
	if dT >= 0 && dT <= bandY {
		if n := dT / bandY; n < bestNorm {
			bestNorm, bestZone = n, dropZoneTop
		}
	}
	if dB >= 0 && dB <= bandY {
		if n := dB / bandY; n < bestNorm {
			bestNorm, bestZone = n, dropZoneBottom
		}
	}
	if bestZone != dropZoneNone {
		return bestZone
	}
	if !samePane {
		return dropZoneCenter
	}
	return dropZoneNone
}

func renderSplitPreviewOverlay(c *ui.Context, zoneSig *ui.Signal[paneDropZone]) {
	ui.Show(func() bool { return zoneSig.Get() != dropZoneNone }, func() {
		ui.Box().
			PassThrough(true).
			Style(
				s.Position(s.Absolute),
				s.ZIndex(9),
				s.Radius(theme.RadiusIsland-2),
				s.BorderWidth(1.5),
				s.Dynamic(func() s.Attr {
					z := zoneSig.Get()
					pal := paletteOf(c)
					colors := s.Of(
						s.Background(pal.Accent.Alpha(0.14)),
						s.BorderColor(pal.Accent.Alpha(0.55)),
					)
					const inset = float32(6)
					switch z {
					case dropZoneLeft:
						return s.Of(colors, s.Left(inset), s.Right(s.Percent(50)), s.Top(inset), s.Bottom(inset))
					case dropZoneRight:
						return s.Of(colors, s.Left(s.Percent(50)), s.Right(inset), s.Top(inset), s.Bottom(inset))
					case dropZoneTop:
						return s.Of(colors, s.Left(inset), s.Right(inset), s.Top(inset), s.Bottom(s.Percent(50)))
					case dropZoneBottom:
						return s.Of(colors, s.Left(inset), s.Right(inset), s.Top(s.Percent(50)), s.Bottom(inset))
					default:
						return s.Of(colors, s.Left(inset), s.Right(inset), s.Top(inset), s.Bottom(inset))
					}
				}),
			)
	})
}
