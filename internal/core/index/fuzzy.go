package index

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// FuzzyMatch 对 text 执行空格分词的多词大小写不敏感子序列模糊匹配：
// 优先精确匹配、前缀匹配、词首边界与连续字符命中，并返回在 text 中的合并高亮 UTF-8 字节区间。
func FuzzyMatch(text, query string) (score int, ranges [][2]int, ok bool) {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return 0, nil, true
	}
	total := 0
	for _, term := range terms {
		s, rs, hit := fuzzyTerm(text, []rune(term))
		if !hit {
			return 0, nil, false
		}
		total += s
		ranges = append(ranges, rs...)
	}
	return total, mergeByteRanges(ranges), true
}

func fuzzyTerm(text string, q []rune) (int, [][2]int, bool) {
	if len(q) == 0 {
		return 0, nil, true
	}
	// 优先尝试每个词首位置作为起点，避免 "side" 匹配到 "Show ... side" 中的 S。
	var (
		bestScore  int
		bestRanges [][2]int
		found      bool
		prev       rune
	)
	runePos := 0
	for bytePos, r := range text {
		if foldEqualRune(r, q[0]) && isWordStart(prev, r, runePos) {
			if sc, rs, ok := fuzzyFromByte(text, q, bytePos, runePos); ok && (!found || sc > bestScore) {
				bestScore = sc
				bestRanges = rs
				found = true
			}
		}
		prev = r
		runePos++
	}
	if found {
		return bestScore, bestRanges, true
	}
	return fuzzyFromByte(text, q, 0, 0)
}

func isWordStart(prev, r rune, pos int) bool {
	if pos == 0 {
		return true
	}
	if !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
		return true
	}
	return unicode.IsLower(prev) && unicode.IsUpper(r)
}

func fuzzyFromByte(text string, q []rune, startByte, startRune int) (int, [][2]int, bool) {
	totalRunes := utf8.RuneCountInString(text)
	score := -totalRunes / 4
	at := 0
	lastRune := -2
	firstRune := -1
	var prev rune
	if startByte > 0 {
		prev, _ = utf8.DecodeLastRuneInString(text[:startByte])
	}

	ranges := make([][2]int, 0, len(q))
	runePos := startRune
	for bytePos := startByte; bytePos < len(text); {
		r, sz := utf8.DecodeRuneInString(text[bytePos:])
		if foldEqualRune(r, q[at]) {
			if firstRune < 0 {
				firstRune = runePos
			}
			score += 10 - min(runePos, 40)
			if isWordStart(prev, r, runePos) {
				score += 24
			}
			if runePos == lastRune+1 {
				score += 16
			}
			if len(ranges) > 0 && ranges[len(ranges)-1][1] == bytePos {
				ranges[len(ranges)-1][1] = bytePos + sz
			} else {
				ranges = append(ranges, [2]int{bytePos, bytePos + sz})
			}
			lastRune = runePos
			at++
			if at == len(q) {
				if firstRune == 0 && lastRune == len(q)-1 {
					score += 2000
					if totalRunes == len(q) {
						score += 2000
					}
				}
				return score, ranges, true
			}
		}
		prev = r
		runePos++
		bytePos += sz
	}
	return 0, nil, false
}

func foldEqualRune(a, b rune) bool {
	if a == b {
		return true
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		if a >= 'A' && a <= 'Z' {
			a += 'a' - 'A'
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		return a == b
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}
