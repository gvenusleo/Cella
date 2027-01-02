package markdown

import (
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"cella/internal/core/ext"
	"cella/internal/core/text"
	"cella/internal/core/vault"
)

const maxLinkContextBytes = 160

type indexExtractor struct{}

func (indexExtractor) Extensions() []string { return []string{".md", ".markdown"} }

func (indexExtractor) Extract(src ext.ContentSource) (ext.ExtractedDoc, error) {
	data, err := src.ReadBytes(vault.MaxTextSize)
	if err != nil {
		return ext.ExtractedDoc{}, err
	}
	return ExtractMarkdown(string(data), src.DocPath), nil
}

// ExtractMarkdown 从 Markdown 原文提取标题、别名、属性、出链（含源码偏移与限长上下文）
// 以及按块分段的可见纯文本，供 core/index 构建派生索引与反链邻接表。
// 所有字节偏移均基于经 text.NormalizeNewlines 归一化后的 UTF-8 坐标，与编辑缓冲区完全一致。
func ExtractMarkdown(raw, docPath string) ext.ExtractedDoc {
	buf := text.NewBuffer(raw)
	snap := buf.Snapshot()
	src := snap.Text
	doc := NewEngine().Parse(snap)

	ex := mdExtractor{
		src: src,
		dl:  indexDocLines(src),
	}
	ex.extractBlocks(doc.Blocks, 0)

	title := ex.frontTitle
	if title == "" {
		for _, h := range ex.headings {
			if h.Level == 1 && h.Text != "" {
				title = h.Text
				break
			}
		}
	}
	if title == "" && len(ex.headings) > 0 {
		title = ex.headings[0].Text
	}
	if title == "" && docPath != "" {
		title = stemName(docPath)
	}

	var plainBuilder strings.Builder
	for i, seg := range ex.segments {
		if i > 0 {
			plainBuilder.WriteByte('\n')
		}
		plainBuilder.WriteString(seg.Text)
	}

	return ext.ExtractedDoc{
		Title:         title,
		Aliases:       ex.aliases,
		PlainText:     plainBuilder.String(),
		PlainSegments: ex.segments,
		Headings:      ex.headings,
		Links:         ex.links,
		Properties:    ex.props,
	}
}

type mdExtractor struct {
	src        string
	dl         docLines
	frontTitle string
	aliases    []string
	props      map[string]any
	headings   []ext.ExtractedHeading
	links      []ext.ExtractedLink
	segments   []ext.PlainSegment
}

func (e *mdExtractor) addSegment(blockStart int, txt string) {
	txt = strings.TrimSpace(txt)
	if txt == "" {
		return
	}
	e.segments = append(e.segments, ext.PlainSegment{
		BlockStart: blockStart,
		Text:       txt,
	})
}

func (e *mdExtractor) extractBlocks(blocks []Block, depth int) {
	if depth >= maxNesting {
		return
	}
	for _, blk := range blocks {
		switch blk.Kind {
		case BlockFrontmatter:
			e.extractFrontmatter(blk)
		case BlockHeading:
			headingText := strings.TrimSpace(cleanInlinePlain(blk.Inline))
			if headingText != "" {
				e.headings = append(e.headings, ext.ExtractedHeading{
					Level:      blk.Level,
					Text:       headingText,
					ByteOffset: blk.Start,
				})
				e.addSegment(blk.Start, headingText)
			}
			e.extractInlineLinks(blk.Start, blk.End, blk.Inline, false)
		case BlockParagraph:
			plain := cleanInlinePlain(blk.Inline)
			e.addSegment(blk.Start, plain)
			e.extractInlineLinks(blk.Start, blk.End, blk.Inline, false)
		case BlockCode, BlockMath:
			e.addSegment(blk.Start, blk.CodeText)
		case BlockTable:
			for _, row := range blk.Rows {
				var rowParts []string
				for ci, cell := range row.Cells {
					if pt := strings.TrimSpace(cleanInlinePlain(cell)); pt != "" {
						rowParts = append(rowParts, pt)
					}
					cStart, cEnd := row.Start, row.End
					if ci < len(row.CellRanges) {
						cStart, cEnd = row.CellRanges[ci][0], row.CellRanges[ci][1]
					}
					e.extractInlineLinks(cStart, cEnd, cell, true)
				}
				if len(rowParts) > 0 {
					e.addSegment(row.Start, strings.Join(rowParts, " | "))
				}
			}
		case BlockList:
			for _, item := range blk.Items {
				e.extractBlocks(item.Blocks, depth+1)
			}
		case BlockQuote, BlockFootnote:
			e.extractBlocks(blk.Children, depth+1)
		case BlockDetails:
			if blk.Summary != "" {
				e.addSegment(blk.Start, blk.Summary)
			}
			e.extractBlocks(blk.Children, depth+1)
		case BlockLinkDef:
			e.extractLinkDef(blk)
		}
	}
}

func (e *mdExtractor) extractFrontmatter(blk Block) {
	if len(blk.FrontProps) > 0 {
		if e.props == nil {
			e.props = make(map[string]any, len(blk.FrontProps))
		}
		for _, prop := range blk.FrontProps {
			lowerKey := strings.ToLower(prop.Key)
			if prop.IsList {
				items := slices.Clone(prop.Items)
				e.props[prop.Key] = items
				if lowerKey == "aliases" || lowerKey == "alias" {
					for _, it := range items {
						if a := strings.TrimSpace(it); a != "" {
							e.aliases = append(e.aliases, a)
						}
					}
				}
				if joined := strings.Join(items, " "); joined != "" {
					e.addSegment(prop.LineStart, joined)
				}
			} else {
				e.props[prop.Key] = prop.Value
				if lowerKey == "title" && e.frontTitle == "" {
					e.frontTitle = strings.TrimSpace(prop.Value)
				}
				if lowerKey == "aliases" || lowerKey == "alias" {
					if a := strings.TrimSpace(prop.Value); a != "" {
						e.aliases = append(e.aliases, a)
					}
				}
				e.addSegment(prop.LineStart, prop.Value)
			}
		}
	}
	// 无论简单属性还是含嵌套/块标量的复杂 YAML，均逐行扫描 Frontmatter 非注释区内的双链。
	if blk.End > blk.Start {
		fm := scanFrontmatter(e.src)
		if fm.valid {
			seen := make(map[int]struct{})
			pos := fm.bodyStart
			for pos < fm.bodyEnd {
				lineEnd := fm.bodyEnd
				if rel := strings.IndexByte(e.src[pos:fm.bodyEnd], '\n'); rel >= 0 {
					lineEnd = pos + rel
				}
				line := e.src[pos:lineEnd]
				trimmed := strings.TrimLeft(line, " \t")
				if !strings.HasPrefix(trimmed, "#") {
					scanEnd := stripYAMLInlineComment(line)
					if scanEnd > 0 {
						e.scanWikiLinksInRange(pos, pos+scanEnd, false, seen)
					}
				}
				if lineEnd >= fm.bodyEnd {
					break
				}
				pos = lineEnd + 1
			}
		}
	}
}

// stripYAMLInlineComment 返回单行 YAML 中位于行尾注释（空白后的 `#`）之前的有效字节长度（忽略引号内 `#`）。
func stripYAMLInlineComment(line string) int {
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if ch == '\\' && inDouble && i+1 < len(line) {
			i++
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if ch == '#' && !inSingle && !inDouble && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return i
		}
	}
	return len(line)
}

func (e *mdExtractor) scanWikiLinksInRange(absStart, absEnd int, inTable bool, seen map[int]struct{}) {
	raw := safeSlice(e.src, absStart, absEnd)
	pos := 0
	for pos < len(raw) {
		idx := strings.Index(raw[pos:], "[[")
		if idx < 0 {
			return
		}
		openPos := pos + idx
		embed := openPos > 0 && raw[openPos-1] == '!'
		tokenStart := openPos
		if embed {
			tokenStart = openPos - 1
		}
		absTokenStart := absStart + tokenStart
		if isEscapedBefore(e.src, absTokenStart) || (embed && isEscapedBefore(e.src, absStart+openPos)) {
			pos = openPos + 2
			continue
		}
		closePos := findWikiClose(raw, openPos+2)
		if closePos < 0 {
			pos = openPos + 2
			continue
		}
		absTokenEnd := absStart + closePos + 2
		if seen != nil {
			if _, dup := seen[absTokenStart]; dup {
				pos = closePos + 2
				continue
			}
			seen[absTokenStart] = struct{}{}
		}
		if lk, ok := e.parseWikiLinkSpan(absTokenStart, absTokenEnd, embed, inTable); ok {
			e.links = append(e.links, lk)
		}
		pos = closePos + 2
	}
}

func (e *mdExtractor) extractInlineLinks(blockStart, blockEnd int, in Inline, inTable bool) {
	for _, el := range in.Elements {
		absStart := blockStart + el.Start
		absEnd := blockStart + el.End
		if absStart < 0 || absEnd <= absStart || absEnd > len(e.src) {
			continue
		}
		switch {
		case el.Style&(StyleWikiLink|StyleEmbed) != 0:
			embed := el.Style&StyleEmbed != 0
			if lk, ok := e.parseWikiLinkSpan(absStart, absEnd, embed, inTable); ok {
				e.links = append(e.links, lk)
			}
		case el.Style&(StyleLink|StyleImage) != 0:
			embed := el.Style&StyleImage != 0
			if lk, ok := e.parseMarkdownLinkSpan(absStart, absEnd, embed, el.Dest, el.AltText); ok {
				e.links = append(e.links, lk)
			}
		}
	}
}

func (e *mdExtractor) parseWikiLinkSpan(absStart, absEnd int, embed, inTable bool) (ext.ExtractedLink, bool) {
	prefixLen := 2
	if embed {
		prefixLen = 3
	}
	if absEnd-absStart < prefixLen+2 {
		return ext.ExtractedLink{}, false
	}
	innerStart := absStart + prefixLen
	innerEnd := absEnd - 2
	inner := e.src[innerStart:innerEnd]

	pipeIdx, pipeLen := findWikiPipe(inner, inTable)
	targetRaw := inner
	display := ""
	if pipeIdx >= 0 {
		targetRaw = inner[:pipeIdx]
		display = strings.TrimSpace(inner[pipeIdx+pipeLen:])
	}

	targetPart := targetRaw
	anchor := ""
	if hashIdx := strings.IndexByte(targetRaw, '#'); hashIdx >= 0 {
		targetPart = targetRaw[:hashIdx]
		anchor = strings.TrimSpace(targetRaw[hashIdx+1:])
	}

	// 计算去除首尾 Unicode 空白后的目标字节区间，供 LinkRewriter 精准替换而不破坏 #anchor 与 |display。
	trimLeft := len(targetPart) - len(strings.TrimLeftFunc(targetPart, unicode.IsSpace))
	trimmed := strings.TrimSpace(targetPart)
	tStart := innerStart + trimLeft
	tEnd := min(innerEnd, tStart+len(trimmed))

	if trimmed == "" && anchor == "" {
		return ext.ExtractedLink{}, false
	}
	if display == "" {
		display = strings.TrimSpace(targetRaw)
	}

	return ext.ExtractedLink{
		Target:      trimmed,
		Display:     display,
		Anchor:      anchor,
		Embed:       embed,
		Wiki:        true,
		Start:       absStart,
		End:         absEnd,
		TargetStart: tStart,
		TargetEnd:   tEnd,
		Line:        e.dl.lineOf(absStart) + 1,
		Context:     extractLineContext(e.src, absStart, absEnd),
	}, true
}

func (e *mdExtractor) parseMarkdownLinkSpan(absStart, absEnd int, embed bool, parsedDest, altText string) (ext.ExtractedLink, bool) {
	raw := e.src[absStart:absEnd]
	// 自动链接 <https://...> 或 <user@example.com> 不参与本地相对文件改写，但优先采用解析器补齐协议的 parsedDest。
	if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
		rawInner := strings.TrimSpace(raw[1 : len(raw)-1])
		cand := rawInner
		if p := strings.TrimSpace(parsedDest); ext.IsExternalURL(p) {
			cand = p
		}
		dest, anchor := splitDestAnchor(cand)
		if dest == "" && anchor == "" {
			return ext.ExtractedLink{}, false
		}
		return ext.ExtractedLink{
			Target:  dest,
			Display: rawInner,
			Anchor:  anchor,
			Embed:   embed,
			Wiki:    false,
			Start:   absStart,
			End:     absEnd,
			Line:    e.dl.lineOf(absStart) + 1,
			Context: extractLineContext(e.src, absStart, absEnd),
		}, true
	}

	// 定位行内链接 `[label](dest "title")` 中的目标区间。
	tStart, tEnd, rawDest, display, isInline := locateInlineLinkDest(e.src, absStart, absEnd, embed)
	if !isInline {
		// 引用式链接 `[label][ref]` 或裸 URL：目标由对应 BlockLinkDef 承载改写，此处保留反链上下文。
		dest, anchor := splitDestAnchor(strings.TrimSpace(parsedDest))
		if dest == "" && anchor == "" {
			return ext.ExtractedLink{}, false
		}
		if display == "" {
			display = cmpDisplay(altText, dest)
		}
		return ext.ExtractedLink{
			Target:  decodeLinkTarget(dest),
			Display: display,
			Anchor:  decodeLinkTarget(anchor),
			Embed:   embed,
			Wiki:    false,
			Start:   absStart,
			End:     absEnd,
			Line:    e.dl.lineOf(absStart) + 1,
			Context: extractLineContext(e.src, absStart, absEnd),
		}, true
	}

	// 将 #anchor 留在 TargetEnd 之外，保证跨目录改写只更新文件路径而保留锚点。
	rawTarget, anchor := splitDestAnchor(rawDest)
	if len(rawTarget) < len(rawDest) {
		tEnd = tStart + len(rawTarget)
	}
	target := decodeLinkTarget(rawTarget)
	anchor = decodeLinkTarget(anchor)
	if target == "" && anchor == "" {
		return ext.ExtractedLink{}, false
	}
	if display == "" {
		display = cmpDisplay(altText, target)
	}
	return ext.ExtractedLink{
		Target:      target,
		Display:     display,
		Anchor:      anchor,
		Embed:       embed,
		Wiki:        false,
		Start:       absStart,
		End:         absEnd,
		TargetStart: tStart,
		TargetEnd:   tEnd,
		Line:        e.dl.lineOf(absStart) + 1,
		Context:     extractLineContext(e.src, absStart, absEnd),
	}, true
}

func (e *mdExtractor) extractLinkDef(blk Block) {
	// 解析 `[label]: dest "title"`（允许多个定义行紧邻合并在一个 BlockLinkDef 中）。
	pos := blk.Start
	for pos < blk.End {
		lineEnd := blk.End
		if rel := strings.IndexByte(e.src[pos:blk.End], '\n'); rel >= 0 {
			lineEnd = pos + rel
		}
		line := e.src[pos:lineEnd]
		trimmed := strings.TrimLeft(line, " \t")
		lead := len(line) - len(trimmed)
		if strings.HasPrefix(trimmed, "[") {
			closeBracket := findMatchingBracket(trimmed, 0)
			if closeBracket > 1 && closeBracket+1 < len(trimmed) && trimmed[closeBracket+1] == ':' {
				label := strings.TrimSpace(trimmed[1:closeBracket])
				afterColon := pos + lead + closeBracket + 2
				tStart, tEnd, rawDest, ok := parseDestAt(e.src, afterColon, blk.End)
				if ok {
					rawTarget, anchor := splitDestAnchor(rawDest)
					if len(rawTarget) < len(rawDest) {
						tEnd = tStart + len(rawTarget)
					}
					target := decodeLinkTarget(rawTarget)
					anchor = decodeLinkTarget(anchor)
					if target != "" || anchor != "" {
						e.links = append(e.links, ext.ExtractedLink{
							Target:      target,
							Display:     label,
							Anchor:      anchor,
							Embed:       false,
							Wiki:        false,
							Start:       pos + lead,
							End:         lineEnd,
							TargetStart: tStart,
							TargetEnd:   tEnd,
							Line:        e.dl.lineOf(pos+lead) + 1,
							Context:     extractLineContext(e.src, pos+lead, lineEnd),
						})
					}
				}
			}
		}
		if lineEnd >= blk.End {
			break
		}
		pos = lineEnd + 1
	}
}

// locateInlineLinkDest 在 `[label](dest ...)` 或 `![alt](dest ...)` 中定位 dest 的精确字节范围。
func locateInlineLinkDest(src string, absStart, absEnd int, embed bool) (tStart, tEnd int, rawDest, display string, ok bool) {
	p := absStart
	if embed && p < absEnd && src[p] == '!' {
		p++
	}
	if p >= absEnd || src[p] != '[' {
		return 0, 0, "", "", false
	}
	closeRel := findMatchingBracket(src[p:absEnd], 0)
	if closeRel < 0 {
		return 0, 0, "", "", false
	}
	display = strings.TrimSpace(src[p+1 : p+closeRel])
	after := p + closeRel + 1
	if after >= absEnd || src[after] != '(' {
		return 0, 0, "", display, false
	}
	destS, destE, destStr, found := parseDestAt(src, after+1, absEnd-1)
	if !found {
		return 0, 0, "", display, false
	}
	return destS, destE, destStr, display, true
}

// parseDestAt 从 src[pos:limit] 跳过空白后解析 CommonMark 链接目标（支持 `<...>` 包裹与括号配对）。
func parseDestAt(src string, pos, limit int) (start, end int, rawDest string, ok bool) {
	for pos < limit && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\n') {
		pos++
	}
	if pos >= limit {
		return 0, 0, "", false
	}
	if src[pos] == '<' {
		s := pos + 1
		i := s
		for i < limit {
			if src[i] == '\\' && i+1 < limit {
				i += 2
				continue
			}
			if src[i] == '>' {
				return s, i, src[s:i], true
			}
			if src[i] == '\n' {
				return 0, 0, "", false
			}
			i++
		}
		return 0, 0, "", false
	}

	s := pos
	i := pos
	depth := 0
	for i < limit {
		ch := src[i]
		if ch == '\\' && i+1 < limit {
			i += 2
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\n' {
			break
		}
		if ch == '(' {
			depth++
		} else if ch == ')' {
			if depth == 0 {
				break
			}
			depth--
		}
		i++
	}
	if i == s {
		return 0, 0, "", false
	}
	return s, i, src[s:i], true
}

// findMatchingBracket 从 s[openIdx]（必须为 '['）起匹配对应 ']'，正确跳过反斜杠转义与行内代码反引号。
func findMatchingBracket(s string, openIdx int) int {
	if openIdx >= len(s) || s[openIdx] != '[' {
		return -1
	}
	depth := 0
	for i := openIdx; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 1
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			end := findClosingBackticks(s, i+ticks, ticks)
			if end >= 0 {
				i = end + ticks - 1
			} else {
				// 未闭合的多反引号串须整段跳过，遵循 CommonMark 规则并杜绝 O(N²) 退化。
				i += ticks - 1
			}
			continue
		}
		if s[i] == '[' {
			depth++
		} else if s[i] == ']' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findClosingBackticks(s string, from, count int) int {
	for i := from; i < len(s); i++ {
		if s[i] != '`' {
			continue
		}
		run := 1
		for i+run < len(s) && s[i+run] == '`' {
			run++
		}
		if run == count {
			return i
		}
		i += run - 1
	}
	return -1
}

func splitDestAnchor(dest string) (target, anchor string) {
	// 外部协议 URL 中的片段不拆作本地文档锚点，保持完整外链。
	if ext.IsExternalURL(dest) {
		return dest, ""
	}
	before, after, ok := strings.Cut(dest, "#")
	if !ok {
		return dest, ""
	}
	return before, after
}

// decodeLinkTarget 对 Markdown 路径目标执行反斜杠去转义与百分号解码（解码失败时回退原串）。
func decodeLinkTarget(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.ContainsRune(raw, '\\') {
		var b strings.Builder
		b.Grow(len(raw))
		for i := 0; i < len(raw); i++ {
			if raw[i] == '\\' && i+1 < len(raw) && isASCIIPunct(raw[i+1]) {
				b.WriteByte(raw[i+1])
				i++
				continue
			}
			b.WriteByte(raw[i])
		}
		raw = b.String()
	}
	if strings.ContainsRune(raw, '%') {
		if unescaped, err := url.PathUnescape(raw); err == nil {
			return unescaped
		}
	}
	return raw
}

func cleanInlinePlain(in Inline) string {
	if len(in.Runs) == 0 {
		return strings.TrimSpace(in.Text)
	}
	var b strings.Builder
	b.Grow(len(in.Text))
	for _, r := range in.Runs {
		if r.Start >= r.End || r.End > len(in.Text) {
			continue
		}
		if r.Object {
			if alt := strings.TrimSpace(r.AltText); alt != "" {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(alt)
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteString(in.Text[r.Start:r.End])
	}
	return strings.TrimSpace(b.String())
}

// extractLineContext 截取链接所在行的有限长度上下文摘要（<= maxLinkContextBytes），
// 防止长段落、多链接文档膨胀索引体积，并严格对齐到合法 UTF-8 边界。
func extractLineContext(src string, linkStart, linkEnd int) string {
	ls := linkStart
	for ls > 0 && src[ls-1] != '\n' {
		ls--
	}
	le := linkEnd
	for le < len(src) && src[le] != '\n' {
		le++
	}
	line := strings.TrimSpace(src[ls:le])
	if len(line) <= maxLinkContextBytes {
		return line
	}
	// 以链接为中心裁剪窗口，并在首尾补省略号（使用与 TrimSpace 一致的 Unicode 空白剥离，防全角缩进越界）。
	rawLine := src[ls:le]
	leadTrim := len(rawLine) - len(strings.TrimLeftFunc(rawLine, unicode.IsSpace))
	relS := min(len(line), max(0, linkStart-(ls+leadTrim)))
	relE := min(len(line), max(relS, linkEnd-(ls+leadTrim)))
	half := max(24, (maxLinkContextBytes-len(line[relS:relE]))/2)
	winS := max(0, relS-half)
	winE := min(len(line), relE+half)
	if winE-winS > maxLinkContextBytes {
		winE = winS + maxLinkContextBytes
	}
	for winS > 0 && winS < len(line) && !utf8.RuneStart(line[winS]) {
		winS++
	}
	for winE > 0 && winE < len(line) && !utf8.RuneStart(line[winE]) {
		winE--
	}
	if winE <= winS {
		return ""
	}
	var b strings.Builder
	if winS > 0 {
		b.WriteString("…")
	}
	b.WriteString(strings.TrimSpace(line[winS:winE]))
	if winE < len(line) {
		b.WriteString("…")
	}
	return b.String()
}

func cmpDisplay(alt, fallback string) string {
	if s := strings.TrimSpace(alt); s != "" {
		return s
	}
	return fallback
}

func stemName(docPath string) string {
	base := path.Base(docPath)
	if extStr := path.Ext(base); extStr != "" && len(base) > len(extStr) {
		return base[:len(base)-len(extStr)]
	}
	return base
}
