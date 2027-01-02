package index

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strings"

	"cella/internal/core/ext"
	"cella/internal/core/vault"
)

// ResolveLink 按当前合并索引视图解析单条出链，统一供反链构建、编辑器虚线着色、⌘+单击跳转与双向改链消费。
func (idx *Index) ResolveLink(fromDoc string, lk ext.ExtractedLink) ResolveResult {
	idx.ensurePathIndex()
	return idx.resolveLinkLocked(fromDoc, lk)
}

// ResolveWikiTarget 解析 Wiki 目标（如 "note"、"sub/note"、"note.md" 或 Frontmatter 别名），
// 同名消歧遵循：精确相对路径 > 路径后缀/文件名 > 别名；同级按共同祖先目录最多 → 路径最短 → 字典序稳定。
func (idx *Index) ResolveWikiTarget(fromDoc, rawTarget string) (string, bool) {
	idx.ensurePathIndex()
	return idx.resolveWikiTargetLocked(fromDoc, rawTarget)
}

// ShortestWikiTarget 计算从 fromDoc 指向 targetPath 的最短无歧义 Wiki 目标名（不含 .md 后缀）；
// 若 Vault 内仅有一个同名笔记则返回短名，存在同名冲突时逐步补齐最少父目录前缀直至唯一可解析。
func (idx *Index) ShortestWikiTarget(fromDoc, targetPath string) string {
	idx.ensurePathIndex()
	return idx.shortestWikiTargetLocked(fromDoc, targetPath)
}

func (idx *Index) resolveLinkLocked(fromDoc string, lk ext.ExtractedLink) ResolveResult {
	target := strings.TrimSpace(lk.Target)
	anchor := strings.TrimSpace(lk.Anchor)

	if ext.IsExternalURL(target) {
		return ResolveResult{IsExternal: true}
	}
	if target == "" {
		if anchor != "" {
			return ResolveResult{
				TargetPath: fromDoc,
				Anchor:     anchor,
				Exists:     true,
				SameDoc:    true,
			}
		}
		return ResolveResult{}
	}

	if lk.Wiki {
		if resolved, ok := idx.resolveWikiTargetLocked(fromDoc, target); ok {
			return ResolveResult{
				TargetPath: resolved,
				Anchor:     anchor,
				Exists:     true,
			}
		}
		if lk.Embed {
			return ResolveResult{
				Anchor:      anchor,
				BrokenLocal: true,
			}
		}
		return ResolveResult{
			Anchor:         anchor,
			UnresolvedWiki: true,
		}
	}

	if resolved, ok := idx.resolveRelativeTargetLocked(fromDoc, target); ok {
		return ResolveResult{
			TargetPath: resolved,
			Anchor:     anchor,
			Exists:     true,
		}
	}
	return ResolveResult{
		Anchor:      anchor,
		BrokenLocal: true,
	}
}

func (idx *Index) resolveRelativeTargetLocked(fromDoc, rawTarget string) (string, bool) {
	cleanTarget := strings.ReplaceAll(strings.TrimSpace(rawTarget), "\\", "/")
	if cleanTarget == "" {
		return "", false
	}
	// 注意：ExtractedLink.Target 已在提取阶段做过一次反斜杠与百分号解码，此处绝不二次 PathUnescape，
	// 避免合法含 `%20` 字面量的文件名（如 `a%2520b.md` -> `a%20b.md`）被错解为 `a b.md`。
	var candidate string
	if after, ok := strings.CutPrefix(cleanTarget, "/"); ok {
		candidate = after
	} else {
		dir := path.Dir(fromDoc)
		if dir == "." || dir == "" {
			candidate = cleanTarget
		} else {
			candidate = path.Join(dir, cleanTarget)
		}
	}
	cleaned, err := vault.CleanDocPath(candidate)
	if err != nil {
		return "", false
	}
	if _, ok := idx.allFiles[cleaned]; ok {
		return cleaned, true
	}
	// 大小写不敏感兜底（匹配 macOS / Windows 常见写法）。
	if exact, ok := idx.lowerPaths[strings.ToLower(cleaned)]; ok {
		return exact, true
	}
	return "", false
}

func wikiTargetCandidates(wanted string) []string {
	lowerWanted := strings.ToLower(wanted)
	if strings.HasSuffix(lowerWanted, ".md") || strings.HasSuffix(lowerWanted, ".markdown") {
		return []string{wanted}
	}
	if path.Ext(wanted) == "" {
		return []string{wanted + ".md", wanted + ".markdown", wanted}
	}
	return []string{wanted, wanted + ".md", wanted + ".markdown"}
}

func (idx *Index) resolveExactPathLocked(cand string) (string, bool) {
	cleaned, err := vault.CleanDocPath(cand)
	if err != nil {
		return "", false
	}
	if _, ok := idx.allFiles[cleaned]; ok {
		return cleaned, true
	}
	if exact, ok := idx.lowerPaths[strings.ToLower(cleaned)]; ok {
		return exact, true
	}
	return "", false
}

func (idx *Index) resolveWikiTargetLocked(fromDoc, rawTarget string) (string, bool) {
	raw := strings.TrimSpace(strings.ReplaceAll(rawTarget, "\\", "/"))
	if raw == "" {
		return "", false
	}

	// 1. 显式相对路径（./ 或 ../）：严格相对当前文档所在目录解析，不被根目录同名文件截胡。
	if strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		for _, cand := range wikiTargetCandidates(raw) {
			if p, ok := idx.resolveRelativeTargetLocked(fromDoc, cand); ok {
				return p, true
			}
		}
		return "", false
	}

	// 2. 显式 Vault 根路径（以 / 开头）：严格按知识库根目录精确解析。
	if after, isRoot := strings.CutPrefix(raw, "/"); isRoot {
		if after == "" {
			return "", false
		}
		for _, cand := range wikiTargetCandidates(after) {
			if p, ok := idx.resolveExactPathLocked(cand); ok {
				return p, true
			}
		}
		return "", false
	}

	candidates := wikiTargetCandidates(raw)

	// 3. 含目录分隔符的路径：优先根路径精确匹配，再经 baseIndex 收缩做路径后缀最近邻消歧，最后别名与相对目录兜底。
	if strings.ContainsRune(raw, '/') {
		for _, cand := range candidates {
			if p, ok := idx.resolveExactPathLocked(cand); ok {
				return p, true
			}
		}
		for _, cand := range candidates {
			lowerCand := strings.ToLower(cand)
			baseKey := path.Base(lowerCand)
			var suffixHits []string
			for _, p := range idx.baseIndex[baseKey] {
				if matchPathSuffixFold(p, lowerCand) {
					suffixHits = append(suffixHits, p)
				}
			}
			if len(suffixHits) > 0 {
				return pickNearestPath(fromDoc, suffixHits), true
			}
		}
		if hits := idx.aliasIndex[strings.ToLower(raw)]; len(hits) > 0 {
			return pickNearestPath(fromDoc, hits), true
		}
		for _, cand := range candidates {
			if p, ok := idx.resolveRelativeTargetLocked(fromDoc, cand); ok {
				return p, true
			}
		}
		return "", false
	}

	// 4. 纯短名（不含 '/'）：直接经 baseIndex 执行最近邻消歧（共享祖先目录最多 -> 路径最短 -> 字典序），
	//    确保子目录内同名笔记优先命中同目录而非根目录；未命中再按 Frontmatter aliases 消歧。
	for _, cand := range candidates {
		if hits := idx.baseIndex[strings.ToLower(cand)]; len(hits) > 0 {
			return pickNearestPath(fromDoc, hits), true
		}
	}
	if hits := idx.aliasIndex[strings.ToLower(raw)]; len(hits) > 0 {
		return pickNearestPath(fromDoc, hits), true
	}
	return "", false
}

func (idx *Index) shortestWikiTargetLocked(fromDoc, targetPath string) string {
	tryPath := func(p string) (string, bool) {
		parts := strings.Split(p, "/")
		// 从最短文件名起逐步向前拼接父目录，直到从 fromDoc 解析唯一落回 targetPath。
		for i := len(parts) - 1; i >= 0; i-- {
			cand := strings.Join(parts[i:], "/")
			if resolved, ok := idx.resolveWikiTargetLocked(fromDoc, cand); ok && resolved == targetPath {
				return cand, true
			}
		}
		// 根目录笔记被子目录同名笔记遮蔽时，使用显式根路径 `/name` 精确指回根目录。
		rootCand := "/" + p
		if resolved, ok := idx.resolveWikiTargetLocked(fromDoc, rootCand); ok && resolved == targetPath {
			return rootCand, true
		}
		return "", false
	}

	trimmed := trimMDExt(targetPath)
	if cand, ok := tryPath(trimmed); ok {
		return cand
	}
	// 同目录下 .md 与 .markdown 共存时，回退至带完整扩展名的最短无歧义路径。
	if trimmed != targetPath {
		if cand, ok := tryPath(targetPath); ok {
			return cand
		}
	}
	return "/" + targetPath
}

// matchPathSuffixFold 检查 Vault 相对路径 p 在统一小写化后是否于 '/' 边界处以 lowerSuffix 结尾，
// 正确兼容 İ / K / Ⱥ 等大小写转换前后 UTF-8 字节长度不同的 Unicode 字符。
func matchPathSuffixFold(p, lowerSuffix string) bool {
	lp := strings.ToLower(p)
	if len(lp) < len(lowerSuffix) {
		return false
	}
	at := len(lp) - len(lowerSuffix)
	if at > 0 && lp[at-1] != '/' {
		return false
	}
	return lp[at:] == lowerSuffix
}

// pickNearestPath 对同名候选执行确定性消歧：共同祖先目录最多 → 路径段数最少 → 字典序最小。
func pickNearestPath(fromDoc string, paths []string) string {
	if len(paths) == 1 {
		return paths[0]
	}
	fromDir := path.Dir(fromDoc)
	var fromSegs []string
	if fromDir != "." && fromDir != "" {
		fromSegs = strings.Split(fromDir, "/")
	}

	best := paths[0]
	bestScore := pathNearness(fromSegs, best)
	for _, cand := range paths[1:] {
		sc := pathNearness(fromSegs, cand)
		if sc.betterThan(bestScore) {
			best = cand
			bestScore = sc
		}
	}
	return best
}

type nearnessScore struct {
	sharedDirs int
	depth      int
	path       string
}

func (a nearnessScore) betterThan(b nearnessScore) bool {
	if a.sharedDirs != b.sharedDirs {
		return a.sharedDirs > b.sharedDirs
	}
	if a.depth != b.depth {
		return a.depth < b.depth
	}
	return cmp.Compare(a.path, b.path) < 0
}

func pathNearness(fromSegs []string, target string) nearnessScore {
	dir := path.Dir(target)
	var segs []string
	if dir != "." && dir != "" {
		segs = strings.Split(dir, "/")
	}
	shared := 0
	for i := range min(len(fromSegs), len(segs)) {
		if fromSegs[i] != segs[i] {
			break
		}
		shared++
	}
	return nearnessScore{
		sharedDirs: shared,
		depth:      strings.Count(target, "/"),
		path:       target,
	}
}

func trimMDExt(docPath string) string {
	lower := strings.ToLower(docPath)
	switch {
	case strings.HasSuffix(lower, ".md") && len(docPath) > 3:
		return docPath[:len(docPath)-3]
	case strings.HasSuffix(lower, ".markdown") && len(docPath) > 9:
		return docPath[:len(docPath)-9]
	default:
		return docPath
	}
}

// MatchHeadingOffset 在标题列表中按精确文本（大小写折叠）或归一化 slug 查找与 anchor 匹配的标题字节偏移。
func MatchHeadingOffset(headings []ext.ExtractedHeading, anchor string) (int, bool) {
	want := strings.TrimSpace(strings.TrimPrefix(anchor, "#"))
	if want == "" {
		return 0, false
	}
	if decoded, err := url.PathUnescape(want); err == nil {
		want = decoded
	}
	wantLower := strings.ToLower(want)
	wantSlug := NormalizeHeadingSlug(want)
	for _, h := range headings {
		ht := strings.TrimSpace(h.Text)
		if strings.EqualFold(ht, want) || strings.ToLower(ht) == wantLower {
			return h.ByteOffset, true
		}
	}
	for _, h := range headings {
		if NormalizeHeadingSlug(h.Text) == wantSlug && wantSlug != "" {
			return h.ByteOffset, true
		}
	}
	return 0, false
}

// NormalizeHeadingSlug 生成与常见 Markdown 锚点兼容的标题归一化标识。
func NormalizeHeadingSlug(text string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case r == ' ' || r == '\t' || r == '-':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		case isCJK(r) || isLatinWordRune(r):
			b.WriteRune(r)
			prevDash = false
		}
	}
	return strings.Trim(b.String(), "-")
}

// ResolveWikiCreatePath 计算未解析 Wiki 双链触发建档时的目标 Vault 相对路径；
// 若带显式相对路径则校验其合法性，否则落于当前文档所在目录，自动补 .md 后缀。
func ResolveWikiCreatePath(fromDoc, rawTarget string) (string, error) {
	t := strings.TrimSpace(strings.ReplaceAll(rawTarget, "\\", "/"))
	if t == "" || ext.IsExternalURL(t) || strings.HasPrefix(t, "#") || strings.HasSuffix(t, "/") {
		return "", vault.ErrInvalidPath
	}
	lowerT := strings.ToLower(t)
	if !strings.HasSuffix(lowerT, ".md") && !strings.HasSuffix(lowerT, ".markdown") {
		t += ".md"
	}
	var candidate string
	if strings.ContainsRune(t, '/') {
		if after, ok := strings.CutPrefix(t, "/"); ok {
			candidate = after
		} else if strings.HasPrefix(t, "./") || strings.HasPrefix(t, "../") {
			dir := path.Dir(fromDoc)
			if dir == "." || dir == "" {
				candidate = t
			} else {
				candidate = path.Join(dir, t)
			}
		} else {
			candidate = t
		}
	} else {
		dir := path.Dir(fromDoc)
		if dir == "." || dir == "" {
			candidate = t
		} else {
			candidate = path.Join(dir, t)
		}
	}
	cleaned, err := vault.CleanDocPath(candidate)
	if err != nil {
		return "", err
	}
	base := path.Base(cleaned)
	if base == ".md" || base == ".markdown" {
		return "", vault.ErrInvalidPath
	}
	return cleaned, nil
}

// CloneWithPathMoves 复制文件表与别名表并应用一次路径迁移（oldPrefix -> newPrefix），
// 用于在 5B 改链规划阶段预演移动后的无歧义解析结果而不提前修改真实索引。
func (idx *Index) cloneAfterMove(pathMap map[string]string) *Index {
	idx.ensurePathIndex()
	sim := New()
	for oldP, fe := range idx.allFiles {
		newP := oldP
		if mapped, ok := pathMap[oldP]; ok {
			newP = mapped
		}
		fe.Path = newP
		sim.allFiles[newP] = fe
	}
	for oldP, rec := range idx.diskDocs {
		newP := oldP
		if mapped, ok := pathMap[oldP]; ok {
			newP = mapped
		}
		if len(rec.Aliases) > 0 {
			sim.diskDocs[newP] = &docRecord{Aliases: slices.Clone(rec.Aliases)}
		}
	}
	for oldP, rec := range idx.overlayDocs {
		newP := oldP
		if mapped, ok := pathMap[oldP]; ok {
			newP = mapped
		}
		sim.overlayDocs[newP] = &docRecord{Aliases: slices.Clone(rec.Aliases)}
	}
	sim.pathIndexDirty = true
	sim.ensurePathIndex()
	return sim
}

// SnapshotResolver 返回当前路径表与别名表的只读冻结副本，供异步移动期间已编辑文档补算改链。
func (idx *Index) SnapshotResolver() *Index {
	return idx.cloneAfterMove(nil)
}
