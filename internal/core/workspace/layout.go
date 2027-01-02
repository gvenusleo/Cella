package workspace

// Rect 表示逻辑像素（DIP）矩形。
type Rect struct {
	X, Y, W, H float32
}

// PaneLayout 描述单个可见窗格在当前视口中的矩形。
type PaneLayout struct {
	ID   PaneID
	Rect Rect
}

// DividerLayout 描述两个相邻可见分支之间可拖动的分割间隙，暴露只读 SplitID、父区几何与当前生效比例范围。
type DividerLayout struct {
	SplitID  SplitID
	Axis     Axis
	Rect     Rect
	Area     Rect
	Share    float32 // 当前实际渲染比例（已按最小宽高钳制，消除拖动死区）
	MinShare float32
	MaxShare float32
}

// LayoutResult 保存某次布局计算的结果：可见窗格、可拖动分割线及因窄屏暂时隐藏的窗格。
type LayoutResult struct {
	Panes    []PaneLayout
	Dividers []DividerLayout
	Hidden   []PaneID
}

// RectOf 查询指定窗格在当前布局中是否可见及其矩形。
func (r LayoutResult) RectOf(id PaneID) (Rect, bool) {
	for _, p := range r.Panes {
		if p.ID == id {
			return p.Rect, true
		}
	}
	return Rect{}, false
}

type nodeMetrics struct {
	minW      float32
	minH      float32
	hasActive bool
}

// ComputeLayout 根据内容区总宽高与间隙计算各窗格的逻辑几何（单次自底向上汇总，O(N)）。
// 当窗口缩窄至无法同时满足多个窗格的最小宽高时，优先保障包含活动窗格的分支，
// 将无法容纳的其余分支暂记入 Hidden，绝不破坏原窗格树拓扑。
func (w *Workspace) ComputeLayout(totalW, totalH, gap float32) LayoutResult {
	if !isFinite32(gap) || gap <= 0 {
		gap = DefaultIslandGap
	}
	var res LayoutResult
	if w.Root == nil || !isFinite32(totalW) || !isFinite32(totalH) || totalW <= 0 || totalH <= 0 {
		return res
	}
	metrics := make(map[PaneNode]nodeMetrics)
	w.measureNode(w.Root, gap, metrics)
	w.layoutNode(w.Root, Rect{X: 0, Y: 0, W: totalW, H: totalH}, gap, metrics, &res)
	return res
}

func (w *Workspace) measureNode(node PaneNode, gap float32, out map[PaneNode]nodeMetrics) nodeMetrics {
	switch n := node.(type) {
	case *LeafPane:
		m := nodeMetrics{
			minW:      MinSplitWidth,
			minH:      MinSplitHeight,
			hasActive: n.ID == w.ActivePane,
		}
		out[n] = m
		return m
	case *SplitPane:
		m1 := w.measureNode(n.First, gap, out)
		m2 := w.measureNode(n.Second, gap, out)
		var m nodeMetrics
		if n.Axis == AxisHorizontal {
			m = nodeMetrics{
				minW:      m1.minW + m2.minW + gap,
				minH:      max(m1.minH, m2.minH),
				hasActive: m1.hasActive || m2.hasActive,
			}
		} else {
			m = nodeMetrics{
				minW:      max(m1.minW, m2.minW),
				minH:      m1.minH + m2.minH + gap,
				hasActive: m1.hasActive || m2.hasActive,
			}
		}
		out[n] = m
		return m
	default:
		return nodeMetrics{}
	}
}

func (w *Workspace) layoutNode(node PaneNode, area Rect, gap float32, metrics map[PaneNode]nodeMetrics, res *LayoutResult) {
	switch n := node.(type) {
	case *LeafPane:
		res.Panes = append(res.Panes, PaneLayout{ID: n.ID, Rect: area})
	case *SplitPane:
		m1 := metrics[n.First]
		m2 := metrics[n.Second]

		canFitBoth := false
		if n.Axis == AxisHorizontal {
			canFitBoth = area.W >= MinSplitWidth*2+gap
		} else {
			canFitBoth = area.H >= MinSplitHeight*2+gap
		}

		if !canFitBoth {
			if m2.hasActive {
				collectPaneIDs(n.First, &res.Hidden)
				w.layoutNode(n.Second, area, gap, metrics, res)
			} else {
				collectPaneIDs(n.Second, &res.Hidden)
				w.layoutNode(n.First, area, gap, metrics, res)
			}
			return
		}

		share := n.Share
		if !validShare(share) {
			share = 0.5
		}

		if n.Axis == AxisHorizontal {
			avail := area.W - gap
			firstW := splitSpan(avail, share, m1.minW, m2.minW, MinSplitWidth, m2.hasActive)
			secondW := avail - firstW
			minS, maxS := effectiveShareBounds(avail, m1.minW, m2.minW, MinSplitWidth, m2.hasActive)
			effShare := clamp32(firstW/max(1, avail), minS, maxS)

			firstRect := Rect{X: area.X, Y: area.Y, W: firstW, H: area.H}
			divRect := Rect{X: area.X + firstW, Y: area.Y, W: gap, H: area.H}
			secondRect := Rect{X: area.X + firstW + gap, Y: area.Y, W: secondW, H: area.H}

			res.Dividers = append(res.Dividers, DividerLayout{
				SplitID:  n.ID,
				Axis:     n.Axis,
				Rect:     divRect,
				Area:     area,
				Share:    effShare,
				MinShare: minS,
				MaxShare: maxS,
			})
			w.layoutNode(n.First, firstRect, gap, metrics, res)
			w.layoutNode(n.Second, secondRect, gap, metrics, res)
			return
		}

		avail := area.H - gap
		firstH := splitSpan(avail, share, m1.minH, m2.minH, MinSplitHeight, m2.hasActive)
		secondH := avail - firstH
		minS, maxS := effectiveShareBounds(avail, m1.minH, m2.minH, MinSplitHeight, m2.hasActive)
		effShare := clamp32(firstH/max(1, avail), minS, maxS)

		firstRect := Rect{X: area.X, Y: area.Y, W: area.W, H: firstH}
		divRect := Rect{X: area.X, Y: area.Y + firstH, W: area.W, H: gap}
		secondRect := Rect{X: area.X, Y: area.Y + firstH + gap, W: area.W, H: secondH}

		res.Dividers = append(res.Dividers, DividerLayout{
			SplitID:  n.ID,
			Axis:     n.Axis,
			Rect:     divRect,
			Area:     area,
			Share:    effShare,
			MinShare: minS,
			MaxShare: maxS,
		})
		w.layoutNode(n.First, firstRect, gap, metrics, res)
		w.layoutNode(n.Second, secondRect, gap, metrics, res)
	}
}

// splitSpan 在可用轴向跨度 avail 中对称分配首分支尺寸：
// 若两分支最小需求均可满足，按各自最小需求钳制 share；
// 若总可用跨度不足以同时满足两棵子树，复用同一优先侧算法保障活动分支且避免过早隐藏兄弟窗格。
func splitSpan(avail, share, minFirst, minSecond, leafMin float32, secondHasActive bool) float32 {
	desired := avail * share
	if minFirst+minSecond <= avail {
		return clamp32(desired, minFirst, avail-minSecond)
	}
	if secondHasActive {
		return avail - prioritizedSpan(avail, 1-share, minSecond, minFirst, leafMin)
	}
	return prioritizedSpan(avail, share, minFirst, minSecond, leafMin)
}

func prioritizedSpan(avail, share, minPri, minOther, leafMin float32) float32 {
	priNeed := min(minPri, avail-leafMin)
	hi := max(priNeed, avail-minOther)
	return clamp32(avail*share, priNeed, hi)
}

func effectiveShareBounds(avail, minFirst, minSecond, leafMin float32, secondHasActive bool) (float32, float32) {
	if avail <= 0 {
		return minSplitShare, maxSplitShare
	}
	loSpan := splitSpan(avail, minSplitShare, minFirst, minSecond, leafMin, secondHasActive)
	hiSpan := splitSpan(avail, maxSplitShare, minFirst, minSecond, leafMin, secondHasActive)
	lo := clamp32(loSpan/avail, minSplitShare, maxSplitShare)
	hi := clamp32(hiSpan/avail, lo, maxSplitShare)
	return lo, hi
}

func collectPaneIDs(node PaneNode, out *[]PaneID) {
	switch n := node.(type) {
	case *LeafPane:
		*out = append(*out, n.ID)
	case *SplitPane:
		collectPaneIDs(n.First, out)
		collectPaneIDs(n.Second, out)
	}
}

func clamp32(v, lo, hi float32) float32 {
	if !isFinite32(v) || hi < lo {
		return lo
	}
	return min(max(v, lo), hi)
}
