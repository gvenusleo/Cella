package markdown

import (
	"strings"

	"cella/internal/core/text"
)

type frontmatterSpec struct {
	valid        bool
	closingStart int  // 闭合行 `---` 或 `...` 的起始字节偏移
	closingDots  bool // 闭合行是否为 `...`
	end          int  // 闭合行末尾（不含 \n）
	bodyStart    int  // 元数据正文起始字节偏移
	bodyEnd      int  // 元数据正文结束字节偏移
}

func touchesFrontmatter(changes []text.Change, fmEnd int) bool {
	limit := fmEnd + 4
	for _, ch := range changes {
		if ch.Start <= limit {
			return true
		}
	}
	return false
}

// scanFrontmatter 严格按文档 §3.1 判定文首 YAML Frontmatter：
// 仅接受从字节 0 开始（显式排除 UTF-8 BOM）的独立 `---` 行（<=256 字节），
// 并匹配首个合法的 `---` 或 `...` 闭合行。
func scanFrontmatter(src string) frontmatterSpec {
	if len(src) < 3 || src[0] != '-' {
		return frontmatterSpec{}
	}
	nl := strings.IndexByte(src, '\n')
	if nl < 0 || nl > maxFenceLine {
		return frontmatterSpec{}
	}
	if !isExactFence(src[:nl], "---") {
		return frontmatterSpec{}
	}

	pos := nl + 1
	bodyStart := pos
	for pos < len(src) {
		end := len(src)
		next := len(src)
		if rel := strings.IndexByte(src[pos:], '\n'); rel >= 0 {
			end = pos + rel
			next = end + 1
		}
		line := src[pos:end]
		if len(line) <= maxFenceLine {
			if isExactFence(line, "---") {
				return frontmatterSpec{
					valid:        true,
					closingStart: pos,
					closingDots:  false,
					end:          end,
					bodyStart:    bodyStart,
					bodyEnd:      pos,
				}
			}
			if isExactFence(line, "...") {
				return frontmatterSpec{
					valid:        true,
					closingStart: pos,
					closingDots:  true,
					end:          end,
					bodyStart:    bodyStart,
					bodyEnd:      pos,
				}
			}
		}
		pos = next
	}
	return frontmatterSpec{}
}

func isExactFence(line, marker string) bool {
	if !strings.HasPrefix(line, marker) {
		return false
	}
	for i := len(marker); i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return false
		}
	}
	return true
}

func patchDotsFrontmatter(src string, closingStart int) string {
	b := []byte(src)
	b[closingStart] = '-'
	b[closingStart+1] = '-'
	b[closingStart+2] = '-'
	return string(b)
}

// parseFrontmatterProps 解析文档顶部简单 YAML Frontmatter 属性，支持标量、行内数组 `[a, b]`
// 与单层多行列表（`- item`）；遇嵌套映射或块标量（`|`/`>`）时返回 nil，由视图回退为 YAML 代码卡片。
func parseFrontmatterProps(body string, bodyStart int) []FrontmatterProp {
	var props []FrontmatterProp
	acceptListItem := false

	pos := 0
	for pos <= len(body) {
		end := len(body)
		if rel := strings.IndexByte(body[pos:], '\n'); rel >= 0 {
			end = pos + rel
		}
		rawLine := strings.TrimRight(body[pos:end], "\r")
		lineStartAbs := bodyStart + pos
		lineEndAbs := bodyStart + pos + len(rawLine)
		trimmed := strings.TrimSpace(rawLine)

		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if end >= len(body) {
				break
			}
			pos = end + 1
			continue
		}

		// 单层 YAML 列表项（`- item` 或缩进 `  - item`），归属紧邻的前一个空值键。
		if strings.HasPrefix(trimmed, "-") && (len(trimmed) == 1 || trimmed[1] == ' ' || trimmed[1] == '\t') {
			if !acceptListItem || len(props) == 0 {
				return nil
			}
			itemText := strings.TrimSpace(trimmed[1:])
			// 若列表项自身包含嵌套键值或块标量则保守退回 YAML 卡片。
			if strings.HasPrefix(itemText, "{") || strings.HasPrefix(itemText, "[") || itemText == "|" || itemText == ">" {
				return nil
			}
			last := &props[len(props)-1]
			last.IsList = true
			if itemText != "" {
				last.Items = append(last.Items, unquoteYAMLString(itemText))
			}
			if end >= len(body) {
				break
			}
			pos = end + 1
			continue
		}

		// 非列表项的缩进行说明存在嵌套映射或折行块标量，回退 YAML 卡片。
		if rawLine[0] == ' ' || rawLine[0] == '\t' {
			return nil
		}

		key, val, ok := strings.Cut(rawLine, ":")
		if !ok {
			return nil
		}
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, " \t") {
			return nil
		}
		val = strings.TrimSpace(val)

		// YAML 块标量（| / >）或行内映射（{...}）退回 YAML 卡片，避免误解析。
		if val == "|" || val == ">" || val == "|-" || val == ">-" || val == "|+" || val == ">+" ||
			strings.HasPrefix(val, "{") {
			return nil
		}

		if val == "" {
			props = append(props, FrontmatterProp{
				Key:       key,
				LineStart: lineStartAbs,
				LineEnd:   lineEndAbs,
			})
			acceptListItem = true
		} else if len(val) >= 2 && val[0] == '[' && val[len(val)-1] == ']' && !strings.HasPrefix(val, "[[") {
			items, validList := parseYAMLInlineList(val[1 : len(val)-1])
			if !validList {
				return nil
			}
			props = append(props, FrontmatterProp{
				Key:       key,
				Items:     items,
				IsList:    true,
				LineStart: lineStartAbs,
				LineEnd:   lineEndAbs,
			})
			acceptListItem = false
		} else {
			props = append(props, FrontmatterProp{
				Key:       key,
				Value:     unquoteYAMLString(val),
				LineStart: lineStartAbs,
				LineEnd:   lineEndAbs,
			})
			acceptListItem = false
		}

		if end >= len(body) {
			break
		}
		pos = end + 1
	}
	if len(props) == 0 {
		return nil
	}
	return props
}

func unquoteYAMLString(v string) string {
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	return v
}

func parseYAMLInlineList(inner string) ([]string, bool) {
	if strings.TrimSpace(inner) == "" {
		return nil, true
	}
	var (
		items []string
		cur   strings.Builder
		quote byte
	)
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(inner) {
				i++
				cur.WriteByte(inner[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case '"', '\'':
			quote = ch
			cur.WriteByte(ch)
		case '[', ']', '{', '}':
			return nil, false
		case ',':
			item := strings.TrimSpace(cur.String())
			if item != "" {
				items = append(items, unquoteYAMLString(item))
			}
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil, false
	}
	if tail := strings.TrimSpace(cur.String()); tail != "" {
		items = append(items, unquoteYAMLString(tail))
	}
	return items, true
}
