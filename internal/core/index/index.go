package index

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"

	"cella/internal/core/ext"
)

type docRecord struct {
	FileEntry
	Title         string
	Aliases       []string
	Headings      []ext.ExtractedHeading
	Links         []ext.ExtractedLink
	Properties    map[string]any
	PlainSegments []ext.PlainSegment
	CJKChars      int
	LatinWords    int
	TotalChars    int
}

func makeDocRecord(fe FileEntry, doc ext.ExtractedDoc) *docRecord {
	var cjk, latin, total int
	if doc.PlainText != "" {
		cjk, latin, total = countWords(doc.PlainText)
	} else {
		for _, seg := range doc.PlainSegments {
			c, l, t := countWords(seg.Text)
			cjk += c
			latin += l
			total += t
		}
	}
	title := strings.TrimSpace(doc.Title)
	if title == "" {
		title = trimMDExt(path.Base(fe.Path))
	}
	rec := &docRecord{
		FileEntry:     fe,
		Title:         title,
		Aliases:       cleanAliases(doc.Aliases),
		Headings:      slices.Clone(doc.Headings),
		Links:         slices.Clone(doc.Links),
		PlainSegments: slices.Clone(doc.PlainSegments),
		CJKChars:      cjk,
		LatinWords:    latin,
		TotalChars:    total,
	}
	if len(doc.Properties) > 0 {
		rec.Properties = cloneProperties(doc.Properties)
	}
	return rec
}

func cleanAliases(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, a := range raw {
		if s := strings.TrimSpace(a); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func cloneProperties(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		if ss, ok := v.([]string); ok {
			out[k] = slices.Clone(ss)
		} else {
			out[k] = v
		}
	}
	return out
}

// Index 维护 Vault 的纯 Go 双层派生索引：
//   - diskDocs：来自磁盘扫描、文件监听与保存成功快照，是唯一持久化到 .cella/index.bin 的基准层；
//   - overlayDocs：来自已打开且尚未落盘文档的内存快照，绝不落盘，在保存/关闭/重载时撤销。
//
// 所有查询、反链、双链解析与全文倒排统一消费「会话覆盖优先于磁盘基准」的合并视图。
// 调用方（internal/app）保证在主线程读写；持久化快照先生成不可变字节再交后台落盘。
type Index struct {
	allFiles    map[string]FileEntry
	diskDocs    map[string]*docRecord
	overlayDocs map[string]*docRecord

	diskReady  bool
	resolveGen uint64
	contentGen uint64

	// 合并视图增量倒排索引（支持 O(单篇词元数) 实时增量更新）。
	nextID         uint32
	pathToID       map[string]uint32
	idToPath       map[uint32]string
	docTokens      map[uint32]indexedTokens
	cjk1Postings   map[rune]map[uint32]struct{}
	cjk2Postings   map[string]map[uint32]struct{}
	latinPostings  map[string]map[uint32]struct{}
	latinKeys      []string
	latinKeysDirty bool

	// 双链解析与反链增量图：
	//   - pathIndexDirty 仅在文件集或别名集变化时置位，驱动 lowerPaths/baseIndex/aliasIndex 重建与全量反链重算；
	//   - 普通单篇编辑仅标记 dirtyOutDocs[docPath]，经 outLinks 在 O(出链数) 内增量维护 inLinks。
	pathIndexDirty   bool
	fullInLinksDirty bool
	dirtyOutDocs     map[string]struct{}
	lowerPaths       map[string]string
	baseIndex        map[string][]string
	aliasIndex       map[string][]string
	outLinks         map[string][]resolvedOutEdge
	inLinks          map[string][]Backlink
}

type resolvedOutEdge struct {
	targetPath string
	backlink   Backlink
}

// New 创建空的双层派生索引实例。
func New() *Index {
	return &Index{
		allFiles:         make(map[string]FileEntry),
		diskDocs:         make(map[string]*docRecord),
		overlayDocs:      make(map[string]*docRecord),
		resolveGen:       1,
		contentGen:       1,
		pathToID:         make(map[string]uint32),
		idToPath:         make(map[uint32]string),
		docTokens:        make(map[uint32]indexedTokens),
		cjk1Postings:     make(map[rune]map[uint32]struct{}),
		cjk2Postings:     make(map[string]map[uint32]struct{}),
		latinPostings:    make(map[string]map[uint32]struct{}),
		pathIndexDirty:   true,
		fullInLinksDirty: true,
		dirtyOutDocs:     make(map[string]struct{}),
		outLinks:         make(map[string][]resolvedOutEdge),
		inLinks:          make(map[string][]Backlink),
	}
}

// Reset 清空全部索引数据（用于切换 Vault 或快照损坏重建）。
func (idx *Index) Reset() {
	clear(idx.allFiles)
	clear(idx.diskDocs)
	clear(idx.overlayDocs)
	idx.diskReady = false
	idx.resolveGen++
	idx.contentGen++
	idx.nextID = 0
	clear(idx.pathToID)
	clear(idx.idToPath)
	clear(idx.docTokens)
	clear(idx.cjk1Postings)
	clear(idx.cjk2Postings)
	clear(idx.latinPostings)
	idx.latinKeys = nil
	idx.latinKeysDirty = false
	idx.pathIndexDirty = true
	idx.fullInLinksDirty = true
	clear(idx.dirtyOutDocs)
	clear(idx.outLinks)
	clear(idx.inLinks)
}

// DiskReady 报告首次全量磁盘索引对账是否已完成。
func (idx *Index) DiskReady() bool { return idx.diskReady }

// MarkDiskReady 标记首次全量磁盘索引已就绪；从未就绪切至就绪时递增 ResolveGen，
// 确保冷/热启动期间提前渲染的标签立即刷新未解析双链与断链虚线。
func (idx *Index) MarkDiskReady() {
	if !idx.diskReady {
		idx.diskReady = true
		idx.resolveGen++
		idx.contentGen++
	}
}

// ResolveGen 返回仅在文件集合或别名集合变化时递增的链接解析代际（驱动编辑器 ResolveGen 按块精准失效）。
func (idx *Index) ResolveGen() uint64 { return idx.resolveGen }

// ContentGen 返回在任意文档内容、标题、链接或文件表变更时递增的通用内容代际。
func (idx *Index) ContentGen() uint64 { return idx.contentGen }

// HasFile 报告指定路径当前是否仍在磁盘文件表中（用于防止延迟回执复活已删文件）。
func (idx *Index) HasFile(docPath string) bool {
	_, ok := idx.allFiles[docPath]
	return ok
}

// DiskSHA256 返回指定路径在磁盘基准层（不经 overlayDocs 遮蔽）已记录的内容哈希。
func (idx *Index) DiskSHA256(docPath string) ([32]byte, bool) {
	rec, ok := idx.diskDocs[docPath]
	if !ok {
		return [32]byte{}, false
	}
	var zero [32]byte
	if rec.SHA256 == zero {
		return zero, false
	}
	return rec.SHA256, true
}

// SyncFileList 将最新目录扫描到的文件列表与磁盘基准层对账：
// 移除已删除条目、登记新增文件元数据，并返回 (mtime, size) 变化或尚无磁盘提取记录的文件清单。
func (idx *Index) SyncFileList(scanned []FileEntry, extractable func(docPath string) bool) (needExtract []FileEntry, removed []string) {
	present := make(map[string]FileEntry, len(scanned))
	for _, fe := range scanned {
		present[fe.Path] = fe
	}

	filesChanged := false
	for p := range idx.allFiles {
		if _, ok := present[p]; !ok {
			removed = append(removed, p)
			delete(idx.allFiles, p)
			if old, hadDisk := idx.diskDocs[p]; hadDisk {
				delete(idx.diskDocs, p)
				if _, hasOverlay := idx.overlayDocs[p]; !hasOverlay {
					idx.removeDocFromInverted(p)
					if len(old.Aliases) > 0 {
						filesChanged = true
					}
				}
			}
			filesChanged = true
		}
	}

	for p, fe := range present {
		oldFE, existed := idx.allFiles[p]
		if !existed {
			filesChanged = true
		}
		// 保留磁盘已有 SHA256，直到真实读取重提取更新。
		if existed && oldFE.Size == fe.Size && oldFE.ModTimeUnixNano == fe.ModTimeUnixNano {
			fe.SHA256 = oldFE.SHA256
		}
		idx.allFiles[p] = fe

		if extractable != nil && !extractable(p) {
			if _, hadDisk := idx.diskDocs[p]; hadDisk {
				delete(idx.diskDocs, p)
				if _, hasOverlay := idx.overlayDocs[p]; !hasOverlay {
					idx.removeDocFromInverted(p)
				}
				idx.pathIndexDirty = true
				idx.fullInLinksDirty = true
			}
			continue
		}

		existing, ok := idx.diskDocs[p]
		if !ok || existing.Size != fe.Size || existing.ModTimeUnixNano != fe.ModTimeUnixNano {
			needExtract = append(needExtract, fe)
		}
	}

	if filesChanged {
		idx.resolveGen++
		idx.contentGen++
		idx.pathIndexDirty = true
		idx.fullInLinksDirty = true
	} else if len(removed) > 0 {
		idx.contentGen++
		idx.pathIndexDirty = true
		idx.fullInLinksDirty = true
	}
	slices.Sort(removed)
	slices.SortFunc(needExtract, func(a, b FileEntry) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return needExtract, removed
}

// UpsertDiskDoc 将磁盘扫描、文件监听或保存成功后的不可变提取结果写入磁盘基准层。
// 若该路径当前存在未保存的会话覆盖层，倒排与查询视图继续优先展示覆盖层，但磁盘基准保持最新。
func (idx *Index) UpsertDiskDoc(fe FileEntry, doc ext.ExtractedDoc) {
	_, fileExisted := idx.allFiles[fe.Path]
	idx.allFiles[fe.Path] = fe

	rec := makeDocRecord(fe, doc)
	oldEff := idx.effectiveDoc(fe.Path)
	var oldAliases []string
	if oldEff != nil {
		oldAliases = oldEff.Aliases
	}

	idx.diskDocs[fe.Path] = rec
	_, hasOverlay := idx.overlayDocs[fe.Path]
	if !hasOverlay {
		idx.upsertDocInverted(fe.Path, rec)
		if !slices.Equal(oldAliases, rec.Aliases) {
			idx.resolveGen++
			idx.pathIndexDirty = true
			idx.fullInLinksDirty = true
		} else {
			idx.dirtyOutDocs[fe.Path] = struct{}{}
		}
		idx.contentGen++
	}
	if !fileExisted {
		idx.resolveGen++
		idx.pathIndexDirty = true
		idx.fullInLinksDirty = true
		idx.contentGen++
	}
}

// RemoveDiskFile 从磁盘基准层与文件表中移除已删除路径（若无会话覆盖同步移出倒排）。
func (idx *Index) RemoveDiskFile(docPath string) {
	_, hadFile := idx.allFiles[docPath]
	oldDisk, hadDisk := idx.diskDocs[docPath]
	delete(idx.allFiles, docPath)
	delete(idx.diskDocs, docPath)
	if !hadFile && !hadDisk {
		return
	}
	if _, hasOverlay := idx.overlayDocs[docPath]; !hasOverlay {
		idx.removeDocFromInverted(docPath)
	}
	if hadFile || (oldDisk != nil && len(oldDisk.Aliases) > 0) {
		idx.resolveGen++
	}
	idx.pathIndexDirty = true
	idx.fullInLinksDirty = true
	idx.contentGen++
}

// SetOverlayDoc 将已打开文档的内存最新快照写入非持久化会话覆盖层，立即反映于大纲、反链与检索。
// 覆盖层绝不携带磁盘 SHA256，防止重命名改链时将内存偏移与磁盘旧哈希错误配对。
func (idx *Index) SetOverlayDoc(docPath string, doc ext.ExtractedDoc) {
	fe := idx.allFiles[docPath]
	fe.Path = docPath
	fe.SHA256 = [32]byte{}
	rec := makeDocRecord(fe, doc)

	oldEff := idx.effectiveDoc(docPath)
	var oldAliases []string
	if oldEff != nil {
		oldAliases = oldEff.Aliases
	}

	idx.overlayDocs[docPath] = rec
	idx.upsertDocInverted(docPath, rec)
	if !slices.Equal(oldAliases, rec.Aliases) {
		idx.resolveGen++
		idx.pathIndexDirty = true
		idx.fullInLinksDirty = true
	} else {
		idx.dirtyOutDocs[docPath] = struct{}{}
	}
	idx.contentGen++
}

// ClearOverlayDoc 撤销指定文档的内存覆盖层（在保存成功、关闭标签、放弃修改或外部重载时调用），
// 使查询视图回退到磁盘基准层。
func (idx *Index) ClearOverlayDoc(docPath string) {
	oldOverlay, ok := idx.overlayDocs[docPath]
	if !ok {
		return
	}
	delete(idx.overlayDocs, docPath)
	diskRec := idx.diskDocs[docPath]
	var newAliases []string
	if diskRec != nil {
		idx.upsertDocInverted(docPath, diskRec)
		newAliases = diskRec.Aliases
	} else {
		idx.removeDocFromInverted(docPath)
	}
	if !slices.Equal(oldOverlay.Aliases, newAliases) {
		idx.resolveGen++
		idx.pathIndexDirty = true
		idx.fullInLinksDirty = true
	} else {
		idx.dirtyOutDocs[docPath] = struct{}{}
	}
	idx.contentGen++
}

// Doc 返回合并视图（会话覆盖优先于磁盘基准）下的只读文档元数据。
func (idx *Index) Doc(docPath string) (DocMeta, bool) {
	rec, fromOverlay := idx.effectiveDocWithSource(docPath)
	if rec == nil {
		return DocMeta{}, false
	}
	return DocMeta{
		Path:            rec.Path,
		Title:           rec.Title,
		Aliases:         slices.Clone(rec.Aliases),
		Size:            rec.Size,
		ModTimeUnixNano: rec.ModTimeUnixNano,
		SHA256:          rec.SHA256,
		Headings:        slices.Clone(rec.Headings),
		Links:           slices.Clone(rec.Links),
		Properties:      cloneProperties(rec.Properties),
		PlainSegments:   slices.Clone(rec.PlainSegments),
		CJKChars:        rec.CJKChars,
		LatinWords:      rec.LatinWords,
		TotalChars:      rec.TotalChars,
		FromOverlay:     fromOverlay,
	}, true
}

// Headings 返回文档在合并视图下的标题层级列表（供右侧大纲面板与锚点跳转消费）。
func (idx *Index) Headings(docPath string) []ext.ExtractedHeading {
	rec := idx.effectiveDoc(docPath)
	if rec == nil {
		return nil
	}
	return slices.Clone(rec.Headings)
}

// Backlinks 返回所有指向 targetPath 的反向链接（按来源路径与行号升序）。
func (idx *Index) Backlinks(targetPath string) []Backlink {
	idx.ensureGraph()
	return slices.Clone(idx.inLinks[targetPath])
}

// QuickOpen 按文件名、标题、别名与路径执行模糊匹配，驱动 ⌘P 快速打开。
func (idx *Index) QuickOpen(query string, limit int) []QuickOpenHit {
	return idx.matchDocs(query, "", false, limit)
}

// SuggestWikiTargets 为 [[ 双链补全提供候选列表，优先笔记文件并按与 fromDoc 的近邻程度微调排序。
func (idx *Index) SuggestWikiTargets(fromDoc, query string, limit int) []QuickOpenHit {
	return idx.matchDocs(query, fromDoc, true, limit)
}

func (idx *Index) matchDocs(query, fromDoc string, wikiOnly bool, limit int) []QuickOpenHit {
	if limit <= 0 {
		limit = 50
	}
	trimmed := strings.TrimSpace(query)
	hits := make([]QuickOpenHit, 0, min(len(idx.allFiles), limit*2))

	for p, fe := range idx.allFiles {
		if wikiOnly && !isMarkdownPath(p) {
			continue
		}
		rec := idx.effectiveDoc(p)
		title := trimMDExt(path.Base(p))
		var aliases []string
		if rec != nil {
			title = cmp.Or(rec.Title, title)
			aliases = rec.Aliases
		}

		if trimmed == "" {
			hits = append(hits, QuickOpenHit{
				Path:  p,
				Title: title,
				Score: int(fe.ModTimeUnixNano / 1e9),
			})
			continue
		}

		base := trimMDExt(path.Base(p))
		bestScore := -1 << 30
		bestIn := ""
		bestAlias := ""
		var bestBytes [][2]int
		matched := false

		// 1. 文件名主干（最高优先级）。
		if sc, rs, ok := FuzzyMatch(base, trimmed); ok {
			sc += 900
			bestScore, bestIn, bestBytes, matched = sc, "name", rs, true
		}
		// 2. 文档标题（Frontmatter title / H1）。
		if title != "" && title != base {
			if sc, rs, ok := FuzzyMatch(title, trimmed); ok {
				sc += 700
				if !matched || sc > bestScore {
					bestScore, bestIn, bestAlias, bestBytes, matched = sc, "title", "", rs, true
				}
			}
		}
		// 3. 文档别名（Frontmatter aliases）。
		for _, alias := range aliases {
			if sc, rs, ok := FuzzyMatch(alias, trimmed); ok {
				sc += 650
				if !matched || sc > bestScore {
					bestScore, bestIn, bestAlias, bestBytes, matched = sc, "alias", alias, rs, true
				}
			}
		}
		// 4. 完整相对路径（支持目录分段匹配，如 "notes/arch"）。
		if sc, rs, ok := FuzzyMatch(p, trimmed); ok {
			sc += 350
			if !matched || sc > bestScore {
				bestScore, bestIn, bestAlias, bestBytes, matched = sc, "path", "", rs, true
			}
		}

		if !matched {
			continue
		}
		if fromDoc != "" && p == fromDoc {
			// 双链补全时降低自链权重，但仍保留可达。
			bestScore -= 200
		}
		hits = append(hits, QuickOpenHit{
			Path:         p,
			Title:        title,
			MatchedAlias: bestAlias,
			Score:        bestScore,
			MatchedIn:    bestIn,
			MatchBytes:   bestBytes,
		})
	}

	slices.SortFunc(hits, func(a, b QuickOpenHit) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		if trimmed != "" && len(a.Path) != len(b.Path) {
			return cmp.Compare(len(a.Path), len(b.Path))
		}
		return cmp.Compare(a.Path, b.Path)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// SearchFullText 在合并视图上执行中英文增量全文检索：
// 先经 CJK 2-gram / 单字与拉丁前缀倒排召回候选文档，再在每篇文档的 PlainSegments 上做连续子串复核并提取高亮摘要。
func (idx *Index) SearchFullText(query string, limit int) []SearchHit {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = 100
	}

	candidates := idx.recallCandidates(terms)
	if len(candidates) == 0 {
		return nil
	}

	hits := make([]SearchHit, 0, min(len(candidates), limit))
	for docID := range candidates {
		docPath := idx.idToPath[docID]
		rec := idx.effectiveDoc(docPath)
		if rec == nil {
			continue
		}

		// 验证每个查询词均在文档的标题、路径或某段纯文本中真实连续出现（消除 2-gram 假阳性）。
		var (
			bestSeg      ext.PlainSegment
			bestMS       int
			bestME       int
			bestTerm     string
			hasSegMatch  bool
			titleMatched bool
			allMatched   = true
			score        int
		)

		for _, term := range terms {
			termHit := false
			if _, _, ok := findSubstringFold(rec.Title, term); ok {
				termHit = true
				titleMatched = true
				score += 400
			}
			for _, seg := range rec.PlainSegments {
				if ms, me, ok := findSubstringFold(seg.Text, term); ok {
					termHit = true
					score += 100
					if !hasSegMatch {
						bestSeg = seg
						bestMS = ms
						bestME = me
						bestTerm = term
						hasSegMatch = true
					}
					break
				}
			}
			if !termHit {
				allMatched = false
				break
			}
		}
		if !allMatched {
			continue
		}

		// 若多词都落在同一段，优先取覆盖词最多的段落作为最佳摘要。
		if len(terms) > 1 {
			bestSegCount := 0
			for _, seg := range rec.PlainSegments {
				cnt := 0
				firstS, firstE := 0, 0
				firstTerm := ""
				for _, term := range terms {
					if ms, me, ok := findSubstringFold(seg.Text, term); ok {
						if cnt == 0 {
							firstS, firstE = ms, me
							firstTerm = term
						}
						cnt++
					}
				}
				if cnt > bestSegCount {
					bestSegCount = cnt
					bestSeg = seg
					bestMS, bestME = firstS, firstE
					bestTerm = firstTerm
					hasSegMatch = true
				}
			}
			score += bestSegCount * 120
		}

		var (
			snippet    string
			hiS, hiE   int
			blockStart int
		)
		if hasSegMatch {
			snippet, hiS, hiE = buildSnippet(bestSeg.Text, bestMS, bestME, 140)
			blockStart = bestSeg.BlockStart
		} else if titleMatched {
			bestTerm = terms[0]
			ms, me, _ := findSubstringFold(rec.Title, terms[0])
			snippet, hiS, hiE = buildSnippet(rec.Title, ms, me, 140)
			blockStart = 0
		}

		hits = append(hits, SearchHit{
			Path:        docPath,
			Title:       rec.Title,
			BlockStart:  blockStart,
			Snippet:     snippet,
			MatchedTerm: bestTerm,
			MatchStart:  hiS,
			MatchEnd:    hiE,
			Score:       score,
		})
	}

	slices.SortFunc(hits, func(a, b SearchHit) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		return cmp.Compare(a.Path, b.Path)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func (idx *Index) recallCandidates(terms []string) map[uint32]struct{} {
	var current map[uint32]struct{}
	for _, term := range terms {
		termSet := idx.recallForTerm(term)
		if len(termSet) == 0 {
			return nil
		}
		if current == nil {
			current = termSet
			continue
		}
		maps.DeleteFunc(current, func(id uint32, _ struct{}) bool {
			_, ok := termSet[id]
			return !ok
		})
		if len(current) == 0 {
			return nil
		}
	}
	return current
}

func (idx *Index) recallForTerm(term string) map[uint32]struct{} {
	toks := extractTokens(term)
	var sets []map[uint32]struct{}

	// 含连续 2+ CJK 字符时用 2-gram 交集快速收敛候选；单 CJK 字符用单字倒排。
	if len(toks.cjk2) > 0 {
		for _, g := range toks.cjk2 {
			p := idx.cjk2Postings[g]
			if len(p) == 0 {
				return nil
			}
			sets = append(sets, p)
		}
	} else {
		for _, r := range toks.cjk1 {
			p := idx.cjk1Postings[r]
			if len(p) == 0 {
				return nil
			}
			sets = append(sets, p)
		}
	}

	for _, w := range toks.latin {
		p := idx.recallLatinPrefix(w)
		if len(p) == 0 {
			return nil
		}
		sets = append(sets, p)
	}

	// 纯标点或特殊符号查询：退回遍历当前已索引文档再由 findSubstringFold 精确校验。
	if len(sets) == 0 {
		all := make(map[uint32]struct{}, len(idx.idToPath))
		for id := range idx.idToPath {
			all[id] = struct{}{}
		}
		return all
	}

	// 从最小 posting 集合起交集，降低遍历规模。
	slices.SortFunc(sets, func(a, b map[uint32]struct{}) int {
		return cmp.Compare(len(a), len(b))
	})
	res := make(map[uint32]struct{}, len(sets[0]))
	for id := range sets[0] {
		keep := true
		for _, other := range sets[1:] {
			if _, ok := other[id]; !ok {
				keep = false
				break
			}
		}
		if keep {
			res[id] = struct{}{}
		}
	}
	return res
}

func (idx *Index) recallLatinPrefix(prefix string) map[uint32]struct{} {
	if idx.latinKeysDirty {
		idx.latinKeys = idx.latinKeys[:0]
		for k := range idx.latinPostings {
			idx.latinKeys = append(idx.latinKeys, k)
		}
		slices.Sort(idx.latinKeys)
		idx.latinKeysDirty = false
	}
	start, _ := slices.BinarySearch(idx.latinKeys, prefix)
	out := make(map[uint32]struct{})
	for i := start; i < len(idx.latinKeys); i++ {
		key := idx.latinKeys[i]
		if !strings.HasPrefix(key, prefix) {
			break
		}
		for id := range idx.latinPostings[key] {
			out[id] = struct{}{}
		}
	}
	return out
}

func (idx *Index) effectiveDoc(docPath string) *docRecord {
	if rec, ok := idx.overlayDocs[docPath]; ok {
		return rec
	}
	return idx.diskDocs[docPath]
}

func (idx *Index) effectiveDocWithSource(docPath string) (*docRecord, bool) {
	if rec, ok := idx.overlayDocs[docPath]; ok {
		return rec, true
	}
	return idx.diskDocs[docPath], false
}

func (idx *Index) upsertDocInverted(docPath string, rec *docRecord) {
	id, ok := idx.pathToID[docPath]
	if ok {
		idx.removeIDTokens(id)
	} else {
		idx.nextID++
		id = idx.nextID
		idx.pathToID[docPath] = id
		idx.idToPath[id] = docPath
	}

	var combined strings.Builder
	combined.WriteString(rec.Title)
	for _, a := range rec.Aliases {
		combined.WriteByte(' ')
		combined.WriteString(a)
	}
	for _, seg := range rec.PlainSegments {
		combined.WriteByte('\n')
		combined.WriteString(seg.Text)
	}
	toks := extractTokens(combined.String())
	idx.docTokens[id] = toks

	for _, r := range toks.cjk1 {
		m := idx.cjk1Postings[r]
		if m == nil {
			m = make(map[uint32]struct{})
			idx.cjk1Postings[r] = m
		}
		m[id] = struct{}{}
	}
	for _, g := range toks.cjk2 {
		m := idx.cjk2Postings[g]
		if m == nil {
			m = make(map[uint32]struct{})
			idx.cjk2Postings[g] = m
		}
		m[id] = struct{}{}
	}
	for _, w := range toks.latin {
		m := idx.latinPostings[w]
		if m == nil {
			m = make(map[uint32]struct{})
			idx.latinPostings[w] = m
			idx.latinKeysDirty = true
		}
		m[id] = struct{}{}
	}
}

func (idx *Index) removeDocFromInverted(docPath string) {
	id, ok := idx.pathToID[docPath]
	if !ok {
		return
	}
	idx.removeIDTokens(id)
	delete(idx.pathToID, docPath)
	delete(idx.idToPath, id)
}

func (idx *Index) removeIDTokens(id uint32) {
	old, ok := idx.docTokens[id]
	if !ok {
		return
	}
	delete(idx.docTokens, id)
	for _, r := range old.cjk1 {
		if m := idx.cjk1Postings[r]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(idx.cjk1Postings, r)
			}
		}
	}
	for _, g := range old.cjk2 {
		if m := idx.cjk2Postings[g]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(idx.cjk2Postings, g)
			}
		}
	}
	for _, w := range old.latin {
		if m := idx.latinPostings[w]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(idx.latinPostings, w)
				idx.latinKeysDirty = true
			}
		}
	}
}

// ensurePathIndex 仅在文件集或别名集发生变化时重建路径/短名/别名查找表。
func (idx *Index) ensurePathIndex() {
	if !idx.pathIndexDirty {
		return
	}
	idx.lowerPaths = make(map[string]string, len(idx.allFiles))
	idx.baseIndex = make(map[string][]string, len(idx.allFiles))
	idx.aliasIndex = make(map[string][]string)

	sortedPaths := make([]string, 0, len(idx.allFiles))
	for p := range idx.allFiles {
		sortedPaths = append(sortedPaths, p)
	}
	slices.Sort(sortedPaths)

	for _, p := range sortedPaths {
		idx.lowerPaths[strings.ToLower(p)] = p
		base := strings.ToLower(path.Base(p))
		idx.baseIndex[base] = append(idx.baseIndex[base], p)
	}

	docPaths := make(map[string]struct{}, len(idx.diskDocs)+len(idx.overlayDocs))
	for p := range idx.diskDocs {
		docPaths[p] = struct{}{}
	}
	for p := range idx.overlayDocs {
		docPaths[p] = struct{}{}
	}
	sortedDocs := make([]string, 0, len(docPaths))
	for p := range docPaths {
		sortedDocs = append(sortedDocs, p)
	}
	slices.Sort(sortedDocs)

	for _, p := range sortedDocs {
		rec := idx.effectiveDoc(p)
		if rec == nil {
			continue
		}
		for _, alias := range rec.Aliases {
			k := strings.ToLower(alias)
			idx.aliasIndex[k] = append(idx.aliasIndex[k], p)
		}
	}
	idx.pathIndexDirty = false
}

// ensureGraph 维护双向链接邻接表：文件集/别名变更时全量重建，单篇正文编辑仅在 O(出链数) 内增量刷新。
func (idx *Index) ensureGraph() {
	idx.ensurePathIndex()
	if idx.fullInLinksDirty {
		clear(idx.outLinks)
		clear(idx.inLinks)
		clear(idx.dirtyOutDocs)

		docPaths := make(map[string]struct{}, len(idx.diskDocs)+len(idx.overlayDocs))
		for p := range idx.diskDocs {
			docPaths[p] = struct{}{}
		}
		for p := range idx.overlayDocs {
			docPaths[p] = struct{}{}
		}
		sortedDocs := make([]string, 0, len(docPaths))
		for p := range docPaths {
			sortedDocs = append(sortedDocs, p)
		}
		slices.Sort(sortedDocs)

		for _, srcPath := range sortedDocs {
			edges := idx.computeOutEdgesLocked(srcPath)
			if len(edges) == 0 {
				continue
			}
			idx.outLinks[srcPath] = edges
			for _, edge := range edges {
				idx.inLinks[edge.targetPath] = append(idx.inLinks[edge.targetPath], edge.backlink)
			}
		}
		for target, list := range idx.inLinks {
			sortBacklinks(list)
			idx.inLinks[target] = list
		}
		idx.fullInLinksDirty = false
		return
	}

	if len(idx.dirtyOutDocs) == 0 {
		return
	}
	affectedTargets := make(map[string]struct{})
	for srcPath := range idx.dirtyOutDocs {
		for _, oldEdge := range idx.outLinks[srcPath] {
			affectedTargets[oldEdge.targetPath] = struct{}{}
			idx.removeSourceFromInLinks(oldEdge.targetPath, srcPath)
		}
		delete(idx.outLinks, srcPath)

		newEdges := idx.computeOutEdgesLocked(srcPath)
		if len(newEdges) > 0 {
			idx.outLinks[srcPath] = newEdges
			for _, edge := range newEdges {
				idx.inLinks[edge.targetPath] = append(idx.inLinks[edge.targetPath], edge.backlink)
				affectedTargets[edge.targetPath] = struct{}{}
			}
		}
	}
	clear(idx.dirtyOutDocs)
	for target := range affectedTargets {
		if list := idx.inLinks[target]; len(list) > 0 {
			sortBacklinks(list)
			idx.inLinks[target] = list
		} else {
			delete(idx.inLinks, target)
		}
	}
}

func (idx *Index) computeOutEdgesLocked(srcPath string) []resolvedOutEdge {
	rec := idx.effectiveDoc(srcPath)
	if rec == nil || len(rec.Links) == 0 {
		return nil
	}
	edges := make([]resolvedOutEdge, 0, len(rec.Links))
	for _, lk := range rec.Links {
		res := idx.resolveLinkLocked(srcPath, lk)
		if !res.Exists || res.SameDoc || res.TargetPath == "" {
			continue
		}
		edges = append(edges, resolvedOutEdge{
			targetPath: res.TargetPath,
			backlink: Backlink{
				SourcePath:  srcPath,
				SourceTitle: rec.Title,
				Line:        lk.Line,
				Context:     lk.Context,
				Start:       lk.Start,
				End:         lk.End,
				Target:      lk.Target,
				Anchor:      lk.Anchor,
				Embed:       lk.Embed,
				Wiki:        lk.Wiki,
			},
		})
	}
	return edges
}

func (idx *Index) removeSourceFromInLinks(targetPath, srcPath string) {
	list := idx.inLinks[targetPath]
	if len(list) == 0 {
		return
	}
	kept := list[:0]
	for _, bl := range list {
		if bl.SourcePath != srcPath {
			kept = append(kept, bl)
		}
	}
	if len(kept) == 0 {
		delete(idx.inLinks, targetPath)
	} else {
		idx.inLinks[targetPath] = kept
	}
}

func sortBacklinks(list []Backlink) {
	slices.SortFunc(list, func(a, b Backlink) int {
		if a.SourcePath != b.SourcePath {
			return cmp.Compare(a.SourcePath, b.SourcePath)
		}
		return cmp.Compare(a.Start, b.Start)
	})
}

func isMarkdownPath(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")
}
