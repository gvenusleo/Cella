package theme

import (
	"math"
	"sync"

	"cella/internal/ui/theme/internal/kubai"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var zeroColor s.Color

// Icon 封装单枚 Cella 线性图标（固定 1.5px 光学线宽）。
// 对外隐藏底层 kubai 引擎：调用方仅需按场景使用 StaticSVG（静态图集）或 View（低频悬浮微动效）。
type Icon struct {
	raw        *kubai.Icon
	staticOnce sync.Once
	staticSVG  *ui.SVG
}

// IconOptions 控制线性图标在悬浮动效视图中的尺寸、着色与父级悬停驱动信号。
type IconOptions struct {
	Size       float32          // 画布边长（DIP），默认 16
	Color      s.Color          // 静止前景色，零值默认 s.Palette.TextMuted
	HoverColor s.Color          // 悬停前景色（可选，零值时沿用 Color）
	ColorFn    func() s.Color   // 响应式前景色（如导航项选中/未选中切换），优先于 Color/HoverColor
	Hovered    *ui.Signal[bool] // 由父按钮 OnHover 驱动的悬停信号；为空时响应自身悬停
}

func newLineIcon(name, blob string) *Icon {
	return &Icon{raw: kubai.New(name, blob)}
}

// Name 返回底层图标名称。
func (ic *Icon) Name() string {
	if ic == nil || ic.raw == nil {
		return ""
	}
	return ic.raw.Name()
}

// StaticSVG 返回以 currentColor 着色的静止态 *ui.SVG（惰性解码并缓存）。
// 配合 ui.Icon 或 Painter.Icon 直接命中 MyGo GPU 字形图集，重绘零解析、零分配。
func (ic *Icon) StaticSVG() *ui.SVG {
	if ic == nil || ic.raw == nil {
		return nil
	}
	ic.staticOnce.Do(func() {
		if raw := ic.raw.RestSVG(); len(raw) > 0 {
			ic.staticSVG = ui.MustParseSVG(raw)
		}
	})
	return ic.staticSVG
}

// View 渲染支持单周期克制悬浮微动效的线性图标。
// 静止态命中常驻 GPU 字形图集；动效帧同样经 Painter.Icon 走 MyGo 瞬态图集区，
// 零独立 GPU 纹理分配、保留完整透明度，且在单周期结束或开启「减少动态效果」时立即回落静止缓存。
func (ic *Icon) View(opts IconOptions) ui.Element {
	size := opts.Size
	if !(size > 0) || math.IsInf(float64(size), 0) {
		size = 16
	}

	c := ui.Current()
	var (
		player   kubai.Player
		el       ui.Element
		rawColor s.Color
	)

	hovered := opts.Hovered
	ownHover := hovered == nil
	if ownHover {
		hovered = ui.NewSignal(false)
	}

	if ic != nil && ic.raw != nil {
		player.Set(ic.raw, hovered.Peek(), true, c.Now())
	}

	if opts.ColorFn != nil {
		// ui.Watch 构造期会同步执行首次求值并记录 rawColor，绘制期再经 pt.Theme().Resolve 解析，
		// 保证失焦窗口的 InactiveAccent 淡化与 ui.Themed 局部主题语义与内置控件完全一致。
		ui.Watch(opts.ColorFn, func(next, _ s.Color) {
			rawColor = next
			if el.Valid() {
				el.Repaint()
			}
		})
	}
	ui.Watch(func() *ui.Theme {
		return c.Theme()
	}, func(_, _ *ui.Theme) {
		if el.Valid() {
			el.Repaint()
		}
	})

	ui.Watch(hovered.Get, func(on, _ bool) {
		if ic != nil && ic.raw != nil {
			player.Set(ic.raw, on, c.Preferences().ReduceMotion, c.Now())
		}
		if el.Valid() {
			el.Repaint()
		}
	})

	box := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	if ownHover {
		box.OnHover(hovered.Set)
	}
	box.Draw(func(pt *ui.Painter, r ui.Rect) {
		staticSVG := ic.StaticSVG()
		if staticSVG == nil {
			return
		}

		var ink s.Color
		switch {
		case opts.ColorFn != nil:
			ink = pt.Theme().Resolve(rawColor)
		case hovered.Peek() && opts.HoverColor != zeroColor:
			ink = pt.Theme().Resolve(opts.HoverColor)
		case opts.Color != zeroColor:
			ink = pt.Theme().Resolve(opts.Color)
		default:
			ink = pt.Theme().Resolve(s.Palette.TextMuted)
		}

		if pt.ReduceMotion() {
			player.Reset()
			pt.Icon(staticSVG, r, ink)
			return
		}
		if !player.Running() {
			pt.Icon(staticSVG, r, ink)
			return
		}

		svgBytes, more := player.Frame(pt.Now())
		if !more {
			pt.Icon(staticSVG, r, ink)
			return
		}
		pt.Icon(ui.MustParseSVG(svgBytes), r, ink)
		pt.AnimationFrame()
	}).Ref(&el)

	return box
}
