package markdown

import (
	"cmp"
	"fmt"
	"net/url"
	"path"
	"strings"

	"cella/internal/core/text"
)

// FormatToggleChanges 在单行选区上切换行内标记（`**`、`*`、“ ` “、`~~`），支持空选区跳出与成对删空。
func FormatToggleChanges(buf *text.Buffer, sel text.Selection, mark string) ([]text.Change, text.Selection, bool) {
	if buf == nil || mark == "" {
		return nil, sel, false
	}
	src := buf.String()
	dl := indexDocLines(src)
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	line := dl.lineOf(sMin)
	if line != dl.lineOf(sMax) {
		return nil, sel, false
	}
	ls := dl.start(line)
	lineText := dl.text(line)
	start := sMin - ls
	end := sMax - ls

	c := mark[0]
	n := len(mark)
	runCount := func(s string, back bool) int {
		cnt := 0
		if back {
			for i := len(s) - 1; i >= 0 && s[i] == c; i-- {
				cnt++
			}
		} else {
			for i := 0; i < len(s) && s[i] == c; i++ {
				cnt++
			}
		}
		return cnt
	}
	isMarked := func(cnt int) bool {
		if n == 1 {
			return cnt%2 == 1
		}
		return cnt >= n
	}

	before := isMarked(runCount(lineText[:start], true))
	after := isMarked(runCount(lineText[end:], false))

	if start == end {
		switch {
		case before && after:
			return []text.Change{{Start: ls + start - n, End: ls + end + n, Insert: ""}}, text.Caret(ls + start - n), true
		case after:
			return nil, text.Caret(ls + start + n), true
		default:
			return []text.Change{{Start: ls + start, End: ls + start, Insert: mark + mark}}, text.Caret(ls + start + n), true
		}
	}

	inner := lineText[start:end]
	if before && after {
		return []text.Change{{Start: ls + start - n, End: ls + end + n, Insert: inner}},
			text.Selection{Anchor: ls + start - n, Head: ls + end - n}, true
	}
	if len(inner) >= 2*n && isMarked(runCount(inner, false)) && isMarked(runCount(inner, true)) {
		unwrapped := inner[n : len(inner)-n]
		return []text.Change{{Start: ls + start, End: ls + end, Insert: unwrapped}},
			text.Selection{Anchor: ls + start, Head: ls + start + len(unwrapped)}, true
	}

	lead := len(inner) - len(strings.TrimLeft(inner, " \t"))
	core := strings.TrimSpace(inner)
	if core == "" {
		return []text.Change{{Start: ls + start, End: ls + end, Insert: mark + inner + mark}},
			text.Selection{Anchor: ls + start + n, Head: ls + end + n}, true
	}
	tail := inner[lead+len(core):]
	out := inner[:lead] + mark + core + mark + tail
	return []text.Change{{Start: ls + start, End: ls + end, Insert: out}},
		text.Selection{Anchor: ls + start + lead + n, Head: ls + start + lead + n + len(core)}, true
}

// InsertLinkChanges 响应 ⌘K 插入 Markdown 链接：已选 URL 自动填目标，已选文本自动作链接文字。
func InsertLinkChanges(buf *text.Buffer, sel text.Selection) ([]text.Change, text.Selection, bool) {
	if buf == nil {
		return nil, sel, false
	}
	src := buf.String()
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	selected := src[sMin:sMax]
	if strings.ContainsRune(selected, '\n') {
		return nil, sel, false
	}
	if selected == "" {
		return []text.Change{{Start: sMin, End: sMin, Insert: "[]()"}}, text.Caret(sMin + 1), true
	}
	if isLikelyURL(selected) {
		ins := "[](" + selected + ")"
		return []text.Change{{Start: sMin, End: sMax, Insert: ins}}, text.Caret(sMin + 1), true
	}
	ins := "[" + selected + "]()"
	caret := sMin + len(selected) + 3
	return []text.Change{{Start: sMin, End: sMax, Insert: ins}}, text.Caret(caret), true
}

func isLikelyURL(s string) bool {
	if strings.ContainsAny(s, " \t\n\r") {
		return false
	}
	for _, p := range []string{"https://", "http://", "mailto:"} {
		if len(s) > len(p) && strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// WrapSelectionChanges 当存在单行非空选区且键入成对标点（* / ~ / ` / [）时，将选区包裹并保持选中内部文字。
func WrapSelectionChanges(buf *text.Buffer, sel text.Selection, ch string) ([]text.Change, text.Selection, bool) {
	if buf == nil || sel.Empty() {
		return nil, sel, false
	}
	var closeCh string
	switch ch {
	case "*", "~", "`":
		closeCh = ch
	case "[":
		closeCh = "]"
	default:
		return nil, sel, false
	}
	src := buf.String()
	sMin := clampInt(sel.Min(), 0, len(src))
	sMax := clampInt(sel.Max(), sMin, len(src))
	inner := src[sMin:sMax]
	if strings.ContainsRune(inner, '\n') {
		return nil, sel, false
	}
	ins := ch + inner + closeCh
	return []text.Change{{Start: sMin, End: sMax, Insert: ins}},
		text.Selection{Anchor: sMin + len(ch), Head: sMin + len(ch) + len(inner)}, true
}

// FormatImageLink 生成相对于 docPath 的标准 Markdown 图片语法 `![alt](relPath)`，
// 过滤可能破坏 CommonMark 语法的控制字符、括号、反斜杠与反引号，并对路径特殊字符做百分号编码。
func FormatImageLink(docPath, savedPath, alt string) string {
	return fmt.Sprintf("![%s](%s)", SanitizeImageAlt(alt), MarkdownRelativePath(docPath, savedPath))
}

// SanitizeImageAlt 清洗图片替代文字，避免 `[`、`]`、`\`、反引号与控制字符破坏 Markdown 图片语法。
func SanitizeImageAlt(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := range len(raw) {
		ch := raw[i]
		switch {
		case ch == '[' || ch == ']' || ch == '\\' || ch == '`':
			continue
		case ch < 0x20 || ch == 0x7f:
			b.WriteByte(' ')
		default:
			b.WriteByte(ch)
		}
	}
	return cmp.Or(strings.TrimSpace(b.String()), "image")
}

// MarkdownRelativePath 计算从文档 docPath 所在目录到附件 savedPath 的 POSIX 相对路径，
// 并对空格、括号、反斜杠与控制字符执行路径段百分号编码。
func MarkdownRelativePath(docPath, savedPath string) string {
	docDir := path.Dir(path.Clean(docPath))
	target := path.Clean(savedPath)

	var rel string
	if docDir == "." || docDir == "" || docDir == "/" {
		rel = target
	} else {
		fromParts := strings.Split(docDir, "/")
		toParts := strings.Split(target, "/")
		common := 0
		for common < len(fromParts) && common < len(toParts) && fromParts[common] == toParts[common] {
			common++
		}
		parts := make([]string, 0, len(fromParts)-common+len(toParts)-common)
		for range len(fromParts) - common {
			parts = append(parts, "..")
		}
		parts = append(parts, toParts[common:]...)
		rel = strings.Join(parts, "/")
	}

	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		if seg == "." || seg == ".." {
			continue
		}
		segs[i] = encodeMarkdownPathSeg(seg)
	}
	return strings.Join(segs, "/")
}

func encodeMarkdownPathSeg(seg string) string {
	var b strings.Builder
	b.Grow(len(seg))
	for i := range len(seg) {
		ch := seg[i]
		switch {
		case ch <= 0x20 || ch == 0x7f:
			b.WriteString(url.PathEscape(string(ch)))
		case ch == '(' || ch == ')' || ch == '<' || ch == '>' || ch == '#' || ch == '?' || ch == '%' || ch == '"' || ch == '\'' || ch == '\\':
			b.WriteString(url.PathEscape(string(ch)))
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}
