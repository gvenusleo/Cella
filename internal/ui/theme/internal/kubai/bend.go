// 本地移植自 github.com/kubai087/kubai-icons v0.41.1（MIT 许可，见本目录 LICENSE）：
// 对齐上游 scalePath 几何形变（用于 folder、book-marked 等路径弯曲微动效），单轴翻转时自动反转圆弧 sweep。
package kubai

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	pathTokens = regexp.MustCompile(`[a-zA-Z]|-?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?`)
	bendPath   = regexp.MustCompile(`@\[([^\]]+)\]([^"]*)`)
)

func bend(svg string, l layers) string {
	return bendPath.ReplaceAllStringFunc(svg, func(slot string) string {
		key, d, _ := strings.Cut(slot[2:], "]")
		v := l[key]
		x, y := v.g("gx", 1), v.g("gy", 1)
		if x == 1 && y == 1 {
			return d
		}
		var b strings.Builder
		var cmd string
		var rel bool
		index := 0
		for _, token := range pathTokens.FindAllString(d, -1) {
			if c := token[0]; c >= 'A' {
				b.WriteString(token)
				cmd = strings.ToLower(token)
				rel = cmd == token
				index = 0
				continue
			}
			z, err := strconv.ParseFloat(token, 64)
			if err != nil {
				panic(err)
			}
			if index > 0 {
				b.WriteByte(' ')
			}
			j := index % 7
			switch {
			case cmd == "a" && j < 5:
				switch j {
				case 0:
					z *= math.Abs(x)
				case 1:
					z *= math.Abs(y)
				case 4:
					if x*y < 0 {
						z = 1 - z
					}
				}
			default:
				vertical := index%2 == 1
				switch cmd {
				case "a":
					vertical = j == 6
				case "h":
					vertical = false
				case "v":
					vertical = true
				}
				k, o := x, v.g("ox", 12)
				if vertical {
					k, o = y, v.g("oy", 12)
				}
				if rel {
					o = 0
				}
				z = o + (z-o)*k
			}
			b.WriteString(num(z))
			index++
		}
		return b.String()
	})
}
