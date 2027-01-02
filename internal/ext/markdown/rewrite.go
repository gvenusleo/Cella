package markdown

import (
	"cmp"
	"net/url"
	"slices"
	"strings"

	"cella/internal/core/ext"
	"cella/internal/core/text"
)

type linkRewriter struct{}

func (linkRewriter) Extensions() []string { return []string{".md", ".markdown"} }

// RewriteLinks 按 core/index 计算出的无歧义目标列表生成精确且非重叠的 []text.Change，
// 并返回因偏移校验、Wiki 语法限制或 Frontmatter YAML 引号冲突而被安全跳过的目标条数。
func (linkRewriter) RewriteLinks(src string, targets []ext.LinkRewriteTarget) ([]text.Change, int) {
	return RewriteMarkdownLinks(src, targets)
}

// RewriteMarkdownLinks 为 Markdown 源码中的 Wiki 双链、行内链接/图片与引用式链接定义生成最小精确改写，
// 同时返回无法安全改写而跳过的目标数量，供上层向用户反馈部分跳过情况。
func RewriteMarkdownLinks(src string, targets []ext.LinkRewriteTarget) ([]text.Change, int) {
	if len(targets) == 0 || src == "" {
		return nil, 0
	}
	sorted := slices.Clone(targets)
	slices.SortFunc(sorted, func(a, b ext.LinkRewriteTarget) int {
		if a.Link.TargetStart != b.Link.TargetStart {
			return cmp.Compare(a.Link.TargetStart, b.Link.TargetStart)
		}
		return cmp.Compare(a.Link.TargetEnd, b.Link.TargetEnd)
	})

	fm := scanFrontmatter(src)
	changes := make([]text.Change, 0, len(sorted))
	lastEnd := 0
	skipped := 0
	for _, t := range sorted {
		if t.NewDest == "" {
			continue
		}
		s, e := t.Link.TargetStart, t.Link.TargetEnd
		if s < 0 || e <= s || e > len(src) || s < lastEnd {
			skipped++
			continue
		}
		rawSlice := src[s:e]
		if !rawSliceMatchesTarget(src, s, e, t.Link) {
			skipped++
			continue
		}

		var replacement string
		if t.Link.Wiki {
			var ok bool
			replacement, ok = formatWikiDest(t.NewDest)
			if !ok {
				skipped++
				continue
			}
		} else {
			inAngle := isAngleBracketedDest(src, s, e)
			replacement = formatMarkdownDest(t.NewDest, inAngle)
		}
		if fm.valid && s >= fm.bodyStart && e <= fm.bodyEnd && frontmatterQuoteConflict(src, fm, s, replacement) {
			skipped++
			continue
		}
		if replacement == rawSlice {
			continue
		}
		changes = append(changes, text.Change{
			Start:  s,
			End:    e,
			Insert: replacement,
		})
		lastEnd = e
	}
	return changes, skipped
}

// rawSliceMatchesTarget 同时校验目标切片文本与外围链接界定符，防止任何字节偏移漂移误改普通正文。
func rawSliceMatchesTarget(src string, s, e int, lk ext.ExtractedLink) bool {
	rawSlice := src[s:e]
	if lk.Wiki {
		if strings.TrimSpace(rawSlice) != lk.Target {
			return false
		}
		before := strings.TrimRight(src[:s], " \t")
		if !strings.HasSuffix(before, "[[") {
			return false
		}
		after := strings.TrimLeft(src[e:], " \t")
		return strings.HasPrefix(after, "]]") ||
			strings.HasPrefix(after, "#") ||
			strings.HasPrefix(after, "|") ||
			strings.HasPrefix(after, "\\|")
	}
	if decodeLinkTarget(rawSlice) != lk.Target {
		return false
	}
	// 行内链接目标紧接 '('、'<' 或空白，引用定义目标位于 ':' 后。
	if s <= 0 {
		return false
	}
	prev := src[s-1]
	if prev != '(' && prev != '<' && prev != ' ' && prev != '\t' && prev != '\n' && prev != ':' {
		return false
	}
	return true
}

func isAngleBracketedDest(src string, s, e int) bool {
	if s <= 0 || src[s-1] != '<' {
		return false
	}
	// 允许目标之后紧跟 #anchor 再闭合 '>'（如 `<notes/my note.md#sec>`）。
	for i := e; i < len(src); i++ {
		switch src[i] {
		case '>':
			return true
		case '\n', '<':
			return false
		}
	}
	return false
}

func formatWikiDest(dest string) (string, bool) {
	// Wiki 双链目标不可含 '|'（别名分隔）、'#'（锚点分隔）、方括号或换行，
	// 避免把含特殊字符的文件名写成语义分裂的失效双链。
	if strings.ContainsAny(dest, "|#[]\r\n") {
		return "", false
	}
	return dest, true
}

// frontmatterQuoteConflict 从 Frontmatter 正文起点追踪跨行引号与块标量状态至偏移 s，
// 判断写入 replacement 是否会破坏单行或跨行 YAML 引号及未加引号标量语法。
func frontmatterQuoteConflict(src string, fm frontmatterSpec, s int, replacement string) bool {
	var (
		quote         byte
		inBlockScalar bool
		blockIndent   int
	)
	for lineS := fm.bodyStart; lineS < s && lineS < fm.bodyEnd; {
		lineE := lineS
		for lineE < fm.bodyEnd && src[lineE] != '\n' {
			lineE++
		}
		stop := min(lineE, s)

		if quote == 0 {
			indent := 0
			for lineS+indent < lineE && src[lineS+indent] == ' ' {
				indent++
			}
			if inBlockScalar {
				if lineS+indent < lineE && indent <= blockIndent {
					inBlockScalar = false
				} else {
					lineS = lineE + 1
					continue
				}
			}
			for i := lineS; i < stop; i++ {
				ch := src[i]
				switch quote {
				case 0:
					if ch == '#' && (i == lineS || src[i-1] == ' ' || src[i-1] == '\t') {
						i = stop
						continue
					}
					if (ch == '|' || ch == '>') && (i == lineS || src[i-1] == ' ' || src[i-1] == '\t' || src[i-1] == ':') && isYAMLBlockScalarHeader(src[i+1:lineE]) {
						inBlockScalar = true
						blockIndent = indent
						i = stop
						continue
					}
					if ch == '\'' || ch == '"' {
						// 仅在行首或 YAML 值分隔符之后才开启引号字符串，避免把普通标量中的撇号误判为引号。
						if i == lineS || src[i-1] == ' ' || src[i-1] == '\t' || src[i-1] == ':' || src[i-1] == ',' || src[i-1] == '[' {
							quote = ch
						}
					}
				case '\'':
					if ch == '\'' {
						if i+1 < lineE && src[i+1] == '\'' {
							i++
						} else {
							quote = 0
						}
					}
				case '"':
					if ch == '\\' {
						i++
					} else if ch == '"' {
						quote = 0
					}
				}
			}
		} else {
			for i := lineS; i < stop; i++ {
				ch := src[i]
				switch quote {
				case '\'':
					if ch == '\'' {
						if i+1 < lineE && src[i+1] == '\'' {
							i++
						} else {
							quote = 0
						}
					}
				case '"':
					if ch == '\\' {
						i++
					} else if ch == '"' {
						quote = 0
					}
				}
			}
		}
		lineS = lineE + 1
	}

	if inBlockScalar {
		return false
	}
	switch quote {
	case '\'':
		return strings.ContainsRune(replacement, '\'')
	case '"':
		return strings.ContainsAny(replacement, "\"\\")
	default:
		return strings.Contains(replacement, ": ") || strings.Contains(replacement, " #")
	}
}

func isYAMLBlockScalarHeader(rest string) bool {
	trimmed := strings.TrimSpace(rest)
	if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	for i := range len(trimmed) {
		ch := trimmed[i]
		if ch != '+' && ch != '-' && (ch < '1' || ch > '9') {
			return false
		}
	}
	return true
}

// formatMarkdownDest 按 CommonMark 与 URL 百分号编码安全格式化目标路径：
// 始终编码 '#'、'%' 与 '|' 以防被误拆为锚点/二次解码或破坏表格列分隔；
// 非尖括号路径额外编码空格、括号与引号，保留 '/' 与合法中文路径可读性。
func formatMarkdownDest(dest string, inAngle bool) string {
	var b strings.Builder
	b.Grow(len(dest) + 8)
	for i := 0; i < len(dest); i++ {
		ch := dest[i]
		switch {
		case ch == '%' || ch == '#' || ch == '|':
			b.WriteString(url.PathEscape(string(ch)))
		case inAngle && (ch == '<' || ch == '>'):
			b.WriteString(url.PathEscape(string(ch)))
		case !inAngle && (ch == ' ' || ch == '\t' || ch == '(' || ch == ')' || ch == '<' || ch == '>' || ch == '"' || ch == '\''):
			b.WriteString(url.PathEscape(string(ch)))
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}
