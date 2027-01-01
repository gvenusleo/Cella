// Package kubai 本地移植自 github.com/kubai087/kubai-icons v0.41.1（MIT 许可，见本目录 LICENSE），
// 仅保留纯 Go 线性（Outline）图标解码与全部 14 种线性动效求值能力，不依赖任何 GUI 包。
package kubai

import (
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultStrokeWidth 对齐 Cella 视觉规范（docs/ui.md §6），固定采用 1.5 光学补偿线宽。
const DefaultStrokeWidth = 1.5

type motion struct {
	span float64
	at   func(float64) layers
}

type rawScene struct {
	SVG   string          `json:"svg"`
	Fx    []spec          `json:"fx"`
	Ghost []string        `json:"ghost"`
	Cuts  json.RawMessage `json:"cuts"`
	V     string          `json:"v"`
	G     float64         `json:"g"`
}

type scene struct {
	svg     string
	fx      []spec
	ghost   []string
	hasDash bool
	hasBend bool
}

// Icon 表示一枚惰性解码的 Kubai 线性图标定义。
// 包初始化阶段仅保存名称与压缩数据块，首次访问时按需解压并仅保留最贴近 DefaultStrokeWidth 的 outline 场景。
type Icon struct {
	name string
	blob string

	sceneOnce  sync.Once
	sc         *scene
	motionOnce sync.Once
	mot        motion
	restOnce   sync.Once
	restSVG    []byte
}

// New 构造一枚尚未解码的 Kubai 线性图标定义，供主题包在初始化阶段零开销注册。
func New(name, blob string) *Icon {
	return &Icon{name: name, blob: blob}
}

// Name 返回上游 Kubai 图标名称。
func (d *Icon) Name() string {
	if d == nil {
		return ""
	}
	return d.name
}

func (d *Icon) loadScene() *scene {
	if d == nil || d.blob == "" {
		return nil
	}
	d.sceneOnce.Do(func() {
		r := flate.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(d.blob)))
		defer r.Close()

		var all []rawScene
		if err := json.NewDecoder(r).Decode(&all); err != nil {
			panic(fmt.Sprintf("kubai: decode icon %q: %v", d.name, err))
		}

		// 仅保留最贴近 DefaultStrokeWidth（1.5）的 outline 场景，其余 11 组变体/线宽在解码后立即释放。
		var best *rawScene
		for i := range all {
			s := &all[i]
			if s.V != "outline" {
				continue
			}
			if best == nil || math.Abs(s.G-DefaultStrokeWidth) < math.Abs(best.G-DefaultStrokeWidth) {
				best = s
			}
		}
		if best == nil {
			panic(fmt.Sprintf("kubai: icon %q missing outline scene", d.name))
		}
		if len(best.Cuts) > 0 && string(best.Cuts) != "null" && string(best.Cuts) != "[]" {
			panic(fmt.Sprintf("kubai: icon %q requires unsupported mask cuts", d.name))
		}

		// 解码期一次性固化 currentColor 与 1.5 线宽；非 draw 图标顺手剥离占位 @d{...}，避免动效帧重复正则替换。
		hasDraw := false
		for _, fx := range best.Fx {
			if fx["t"] == "draw" {
				hasDraw = true
				break
			}
		}
		tpl := expandWidths(best.SVG, DefaultStrokeWidth)
		tpl = colorReplacer.Replace(tpl)
		if !hasDraw {
			tpl = dashSlot.ReplaceAllString(tpl, "")
		}

		d.sc = &scene{
			svg:     tpl,
			fx:      best.Fx,
			ghost:   best.Ghost,
			hasDash: hasDraw && strings.Contains(tpl, "@d{"),
			hasBend: strings.Contains(tpl, "@["),
		}
	})
	return d.sc
}

func (d *Icon) loadMotion() (*scene, motion) {
	sc := d.loadScene()
	if sc == nil {
		return nil, motion{}
	}
	d.motionOnce.Do(func() {
		d.mot = lineMotion(sc)
	})
	return sc, d.mot
}

// RestSVG 返回静止态 currentColor SVG 字节（惰性渲染并缓存一次，纯静止图标无需编译动效闭包）。
func (d *Icon) RestSVG() []byte {
	sc := d.loadScene()
	if sc == nil {
		return nil
	}
	d.restOnce.Do(func() {
		l := layers{}
		for _, k := range sc.ghost {
			l[k] = pose{"a": 0}
		}
		d.restSVG = []byte(sc.render(l))
	})
	return d.restSVG
}

// Player 归单个视图实例独占，管理单次悬停微动效的时间推进。
// 为保持桌面端克制反馈并允许窗口空闲，所有线性原语（含 variable/turn）每次悬停进入均最多播放一个完整周期。
type Player struct {
	sc      *scene
	mot     motion
	start   time.Time
	on      bool
	running bool
}

// Set 更新悬停状态；开启减少动态效果（still）或状态未变化时不会启动新周期。
func (p *Player) Set(d *Icon, on, still bool, now time.Time) {
	if still || d == nil {
		p.running = false
		p.on = on
		return
	}
	if on == p.on {
		return
	}
	p.on = on
	if !on {
		return
	}
	sc, mot := d.loadMotion()
	if sc == nil || mot.at == nil || mot.span <= 0 {
		p.running = false
		return
	}
	p.sc = sc
	p.mot = mot
	p.start = now
	p.running = true
}

// Running 返回当前是否处于动效播放周期内。
func (p *Player) Running() bool { return p.running }

// Reset 立即中止播放，供运行期开启「减少动态效果」时回落静止态。
func (p *Player) Reset() { p.running = false }

// Frame 求值 now 时刻的动效帧 SVG（使用 currentColor 着色）。
// 返回 more=false 时表示本周期已自然结束，调用方应直接回落至静止态图标缓存。
func (p *Player) Frame(now time.Time) ([]byte, bool) {
	if !p.running || p.sc == nil || p.mot.at == nil {
		p.running = false
		return nil, false
	}
	t := max(0, float64(now.Sub(p.start))/float64(time.Millisecond))
	if t >= p.mot.span {
		p.running = false
		return nil, false
	}
	return []byte(p.sc.render(p.mot.at(t))), true
}

var (
	colorReplacer = strings.NewReplacer(
		"@ink", "currentColor",
		"@light", "currentColor",
		"@fill", "currentColor",
		"@badge", "currentColor",
	)
	widthSlot = regexp.MustCompile(`@sw\{([^;}]+);([^}]+)\}`)
	dashSlot  = regexp.MustCompile(`@d\{([^;}]*);([^}]*)\}`)
)

func expandWidths(svg string, s float64) string {
	return widthSlot.ReplaceAllStringFunc(svg, func(slot string) string {
		m := widthSlot.FindStringSubmatch(slot)
		a, _ := strconv.ParseFloat(m[1], 64)
		b, _ := strconv.ParseFloat(m[2], 64)
		return num(a*s + b)
	})
}

func dashes(svg string, l layers) string {
	return dashSlot.ReplaceAllStringFunc(svg, func(slot string) string {
		m := dashSlot.FindStringSubmatch(slot)
		total, _ := strconv.ParseFloat(m[2], 64)
		for k := range strings.SplitSeq(m[1], "|") {
			w, ok := l[k]["w"]
			if !ok {
				continue
			}
			on := total + 1
			if w < 1 {
				on = clamp(w) * total
			}
			return fmt.Sprintf(` stroke-dasharray="%s %s"`, num(on), num(total+1))
		}
		return ""
	})
}

func num(x float64) string { return strconv.FormatFloat(math.Round(x*1000)/1000, 'f', -1, 64) }

func (s *scene) render(l layers) string {
	const origin = 12.0
	var b strings.Builder
	b.Grow(len(s.svg) + 128)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none">`)
	svg := s.svg
	var clip string
	for {
		before, after, ok := strings.Cut(svg, "@{")
		b.WriteString(before)
		if !ok {
			break
		}
		var k string
		k, svg, _ = strings.Cut(after, "}")
		v := l[k]
		if v == nil {
			continue
		}
		x, y := v.g("ox", origin), v.g("oy", origin)
		scale := v.g("s", 1)
		fmt.Fprintf(
			&b,
			` transform="translate(%s %s) rotate(%s) scale(%s %s) translate(%s %s)"`,
			num(x+v["x"]),
			num(y+v["y"]),
			num(v["r"]),
			num(scale*v.g("sx", 1)),
			num(scale*v.g("sy", 1)),
			num(-x),
			num(-y),
		)
		if a, ok := v["a"]; ok {
			fmt.Fprintf(&b, ` opacity="%s"`, num(clamp(a)))
		}
		if w, ok := v["w"]; ok {
			fmt.Fprintf(&b, ` stroke-dasharray="%s 2"`, num(clamp(w)))
			if w < .01 {
				b.WriteString(` stroke-opacity="0"`)
			}
		}
		_, cx := v["clip"]
		_, cy := v["clipY"]
		if cx || cy {
			b.WriteString(` clip-path="url(#scan)"`)
			clip = fmt.Sprintf(
				`<defs><clipPath id="scan"><rect x="-6" y="-6" width="%s" height="%s"/></clipPath></defs>`,
				num(6+v.g("clip", 30)),
				num(6+v.g("clipY", 30)),
			)
		}
	}
	b.WriteString("</svg>")
	result := b.String()
	if s.hasDash {
		result = dashes(result, l)
	}
	if clip != "" {
		result = strings.Replace(result, ">", ">"+clip, 1)
	}
	if s.hasBend {
		result = bend(result, l)
	}
	return result
}
