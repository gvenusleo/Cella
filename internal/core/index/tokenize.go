package index

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// isCJK 判定字符是否属于中日韩表意/假名/谚文字母（需走单字 + 2-gram 倒排）。
func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func isLatinWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' ||
		(!isCJK(r) && (unicode.IsLetter(r) || unicode.IsDigit(r)))
}

type indexedTokens struct {
	cjk1  []rune
	cjk2  []string
	latin []string
}

// extractTokens 从可见纯文本提取去重后的三类词元：
// CJK 单字、CJK 连续二元组（2-gram）与小写拉丁/数字词项。
func extractTokens(text string) indexedTokens {
	if text == "" {
		return indexedTokens{}
	}
	cjk1Set := make(map[rune]struct{})
	cjk2Set := make(map[string]struct{})
	latinSet := make(map[string]struct{})

	var (
		prevCJK   rune
		hasCJK    bool
		latinBuf  strings.Builder
		pairBytes [utf8.UTFMax * 2]byte
	)

	flushLatin := func() {
		if latinBuf.Len() == 0 {
			return
		}
		latinSet[latinBuf.String()] = struct{}{}
		latinBuf.Reset()
	}

	for _, r := range text {
		switch {
		case isCJK(r):
			flushLatin()
			cjk1Set[r] = struct{}{}
			if hasCJK {
				n1 := utf8.EncodeRune(pairBytes[:], prevCJK)
				n2 := utf8.EncodeRune(pairBytes[n1:], r)
				cjk2Set[string(pairBytes[:n1+n2])] = struct{}{}
			}
			prevCJK = r
			hasCJK = true
		case isLatinWordRune(r):
			hasCJK = false
			latinBuf.WriteRune(unicode.ToLower(r))
		default:
			flushLatin()
			hasCJK = false
		}
	}
	flushLatin()

	out := indexedTokens{}
	if len(cjk1Set) > 0 {
		out.cjk1 = make([]rune, 0, len(cjk1Set))
		for r := range cjk1Set {
			out.cjk1 = append(out.cjk1, r)
		}
	}
	if len(cjk2Set) > 0 {
		out.cjk2 = make([]string, 0, len(cjk2Set))
		for g := range cjk2Set {
			out.cjk2 = append(out.cjk2, g)
		}
	}
	if len(latinSet) > 0 {
		out.latin = make([]string, 0, len(latinSet))
		for w := range latinSet {
			out.latin = append(out.latin, w)
		}
	}
	return out
}

// countWords 统计文档纯文本中的中文字数、英文/数字词数与非空白字符总数（供检视抽屉信息页使用）。
func countWords(plain string) (cjkChars, latinWords, totalChars int) {
	inWord := false
	for _, r := range plain {
		if !unicode.IsSpace(r) {
			totalChars++
		}
		switch {
		case isCJK(r):
			cjkChars++
			inWord = false
		case isLatinWordRune(r):
			if !inWord {
				latinWords++
				inWord = true
			}
		default:
			inWord = false
		}
	}
	return cjkChars, latinWords, totalChars
}

// FindSubstringFold 在 text 中执行大小写折叠后的线性时间连续子串查找，返回首个匹配的 UTF-8 字节区间。
func FindSubstringFold(text, needle string) (start, end int, ok bool) {
	FindAllSubstringFold(text, needle, 1, func(s, e int) bool {
		start, end, ok = s, e, true
		return true
	})
	return start, end, ok
}

// FindAllSubstringFold 单次预处理并单趟扫描 text，按严格 O(N) 线性时间找出全部大小写折叠连续匹配。
// 仅在入口判定一次纯 ASCII 与构表，杜绝循环反复扫描剩余文本带来的 O(N·K) 退化；
// 回调 onMatch 返回 true 表示接受该非重叠匹配（limit > 0 时达到上限立即终止），
// 返回 false 表示被调用方过滤器（如全词边界）拒收并经 KMP 前缀表无回溯续扫。
func FindAllSubstringFold(text, needle string, limit int, onMatch func(start, end int) bool) {
	if needle == "" || text == "" || onMatch == nil {
		return
	}
	if isASCIIString(needle) && isASCIIString(text) {
		findAllSubstringASCIIFoldKMP(text, strings.ToLower(needle), limit, onMatch)
		return
	}
	findAllSubstringUnicodeFoldKMP(text, needle, limit, onMatch)
}

func findSubstringFold(text, needle string) (start, end int, ok bool) {
	return FindSubstringFold(text, needle)
}

func findAllSubstringASCIIFoldKMP(text, lowerNeedle string, limit int, onMatch func(start, end int) bool) {
	m := len(lowerNeedle)
	if m == 0 || m > len(text) {
		return
	}
	count := 0
	if m == 1 {
		target := lowerNeedle[0]
		for i := range len(text) {
			c := text[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c == target && onMatch(i, i+1) {
				count++
				if limit > 0 && count >= limit {
					return
				}
			}
		}
		return
	}
	lps := make([]int, m)
	for i, k := 1, 0; i < m; {
		if lowerNeedle[i] == lowerNeedle[k] {
			k++
			lps[i] = k
			i++
		} else if k > 0 {
			k = lps[k-1]
		} else {
			i++
		}
	}
	for i, j := 0, 0; i < len(text); {
		c := text[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c == lowerNeedle[j] {
			i++
			j++
			if j == m {
				if onMatch(i-m, i) {
					count++
					if limit > 0 && count >= limit {
						return
					}
					j = 0
				} else {
					j = lps[m-1]
				}
			}
		} else if j > 0 {
			j = lps[j-1]
		} else {
			i++
		}
	}
}

func findAllSubstringUnicodeFoldKMP(text, needle string, limit int, onMatch func(start, end int) bool) {
	pat := make([]rune, 0, len(needle))
	for _, r := range needle {
		pat = append(pat, unicode.ToLower(r))
	}
	m := len(pat)
	if m == 0 {
		return
	}
	lps := make([]int, m)
	for i, k := 1, 0; i < m; {
		if pat[i] == pat[k] {
			k++
			lps[i] = k
			i++
		} else if k > 0 {
			k = lps[k-1]
		} else {
			i++
		}
	}
	// 用长度为 m 的环形缓冲记录当前已匹配窗口内各字符的原始起始字节偏移，避免为整篇文档分配切片。
	ringStart := make([]int, m)
	ringHead := 0
	j := 0
	count := 0
	for i := 0; i < len(text); {
		r, sz := utf8.DecodeRuneInString(text[i:])
		lr := unicode.ToLower(r)
		for j > 0 && lr != pat[j] {
			prevJ := j
			j = lps[j-1]
			ringHead = (ringHead + (prevJ - j)) % m
		}
		if lr == pat[j] {
			if j == 0 {
				ringHead = 0
			}
			ringStart[(ringHead+j)%m] = i
			j++
			if j == m {
				if onMatch(ringStart[ringHead], i+sz) {
					count++
					if limit > 0 && count >= limit {
						return
					}
					j = 0
					ringHead = 0
				} else {
					prevJ := j
					j = lps[m-1]
					ringHead = (ringHead + (prevJ - j)) % m
				}
			}
		}
		i += sz
	}
}

func isASCIIString(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// buildSnippet 围绕 [matchS, matchE) 裁剪出适合列表展示的干净摘要，并返回调整后的高亮字节区间。
func buildSnippet(text string, matchS, matchE, maxBytes int) (snippet string, hiStart, hiEnd int) {
	if maxBytes <= 0 {
		maxBytes = 140
	}
	// 合并段内换行为单空格，同时同步偏移。
	clean := strings.ReplaceAll(text, "\n", " ")
	matchS = clampIdx(matchS, 0, len(clean))
	matchE = clampIdx(matchE, matchS, len(clean))

	if len(clean) <= maxBytes {
		return clean, matchS, matchE
	}
	matchLen := matchE - matchS
	lead := max(24, (maxBytes-matchLen)/3)
	winS := max(0, matchS-lead)
	winE := min(len(clean), winS+maxBytes)
	if winE < matchE {
		winE = min(len(clean), matchE+16)
		winS = max(0, winE-maxBytes)
	}
	for winS > 0 && winS < len(clean) && !utf8.RuneStart(clean[winS]) {
		winS++
	}
	for winE > 0 && winE < len(clean) && !utf8.RuneStart(clean[winE]) {
		winE--
	}
	if winE <= winS {
		return "", 0, 0
	}
	var b strings.Builder
	prefixLen := 0
	if winS > 0 {
		b.WriteString("…")
		prefixLen = len("…")
	}
	b.WriteString(clean[winS:winE])
	if winE < len(clean) {
		b.WriteString("…")
	}
	hiS := prefixLen + max(0, matchS-winS)
	hiE := prefixLen + min(winE-winS, max(0, matchE-winS))
	return b.String(), hiS, hiE
}

func clampIdx(v, lo, hi int) int {
	return min(max(v, lo), hi)
}

// mergeByteRanges 合并并排序多词命中的高亮字节区间。
func mergeByteRanges(ranges [][2]int) [][2]int {
	if len(ranges) <= 1 {
		return ranges
	}
	slices.SortFunc(ranges, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	out := ranges[:0]
	for _, r := range ranges {
		if r[0] >= r[1] {
			continue
		}
		if len(out) > 0 && r[0] <= out[len(out)-1][1] {
			if r[1] > out[len(out)-1][1] {
				out[len(out)-1][1] = r[1]
			}
			continue
		}
		out = append(out, r)
	}
	return out
}
