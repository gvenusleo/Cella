package index

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"cella/internal/core/ext"
)

// DocRewriteJob 描述单篇文档在一次应用内重命名/移动后需要执行的精确出链改写任务。
type DocRewriteJob struct {
	OldSourcePath  string
	NewSourcePath  string
	ExpectedSHA256 [32]byte
	HasSHA256      bool
	FromOverlay    bool
	Targets        []ext.LinkRewriteTarget
}

// RenameRewritePlan 是在磁盘移动前基于冻结索引快照算出的完整双向改链计划（入链 + 跨目录出链 + 同名遮蔽消歧）。
type RenameRewritePlan struct {
	OldPrefix       string
	NewPrefix       string
	IndexIncomplete bool
	Jobs            []DocRewriteJob
}

// PlanRenameRewrite 严格在磁盘移动前冻结旧路径映射与所有受影响引用的目标解析结果，
// 结合移动后文件表预演消歧状态，生成最小必要改动计划：
//   - 目录整体移动时，通过预演校验原相对链接是否仍落回新目标，仅在失效时改写；
//   - 移动后仍能唯一无歧义解析到新目标的 Wiki 短链保持原文；
//   - 第三文件移入更近目录/字典序更前路径造成既有短双链被遮蔽劫持时，一并升格受影响文档为最短无歧义路径。
func (idx *Index) PlanRenameRewrite(oldPrefix, newPrefix string) RenameRewritePlan {
	plan := RenameRewritePlan{
		OldPrefix: oldPrefix,
		NewPrefix: newPrefix,
	}
	if !idx.diskReady {
		plan.IndexIncomplete = true
		return plan
	}
	idx.ensureGraph()

	pathMap := make(map[string]string)
	dirPrefix := oldPrefix + "/"
	for p := range idx.allFiles {
		if p == oldPrefix {
			pathMap[p] = newPrefix
		} else if rest, ok := strings.CutPrefix(p, dirPrefix); ok {
			pathMap[p] = newPrefix + "/" + rest
		}
	}
	if len(pathMap) == 0 {
		return plan
	}

	sim := idx.cloneAfterMove(pathMap)

	// 收集候选受影响源文档：
	// 1) 被移动的文档自身（跨目录出链）；
	// 2) 指向被移动文档的所有反链源文档（入链）；
	// 3) 指向与新路径同名/同别名既有文档的入链源文档（第三文件移入造成短链遮蔽）。
	candidateSet := make(map[string]struct{}, len(pathMap)*2)
	for oldP, newP := range pathMap {
		candidateSet[oldP] = struct{}{}
		for _, bl := range idx.inLinks[oldP] {
			candidateSet[bl.SourcePath] = struct{}{}
		}
		// 检查所有与新文件名同名（含 .md <-> .markdown 跨扩展名冲突）的既有文件，其反链可能被新移入文件劫持。
		newBase := strings.ToLower(path.Base(newP))
		newStem := strings.ToLower(trimMDExt(path.Base(newP)))
		baseKeys := []string{newBase}
		if newStem != newBase {
			baseKeys = append(baseKeys, newStem+".md", newStem+".markdown")
		}
		for _, bk := range baseKeys {
			for _, sibling := range idx.baseIndex[bk] {
				if _, moved := pathMap[sibling]; moved {
					continue
				}
				for _, bl := range idx.inLinks[sibling] {
					candidateSet[bl.SourcePath] = struct{}{}
				}
			}
		}
		// 检查新路径及其各级路径后缀（含去扩展名形态）是否遮蔽其他文档的既有别名（如 notes/Nice.md 遮蔽 alias: notes/Nice 或 Nice）。
		for _, ak := range wikiAliasShadowKeys(newP) {
			for _, sibling := range idx.aliasIndex[ak] {
				if _, moved := pathMap[sibling]; moved {
					continue
				}
				for _, bl := range idx.inLinks[sibling] {
					candidateSet[bl.SourcePath] = struct{}{}
				}
			}
		}
		if rec := idx.effectiveDoc(oldP); rec != nil {
			for _, alias := range rec.Aliases {
				for _, sibling := range idx.aliasIndex[strings.ToLower(alias)] {
					if _, moved := pathMap[sibling]; moved {
						continue
					}
					for _, bl := range idx.inLinks[sibling] {
						candidateSet[bl.SourcePath] = struct{}{}
					}
				}
			}
		}
	}

	sortedDocs := make([]string, 0, len(candidateSet))
	for p := range candidateSet {
		sortedDocs = append(sortedDocs, p)
	}
	slices.Sort(sortedDocs)

	for _, srcOld := range sortedDocs {
		rec, fromOverlay := idx.effectiveDocWithSource(srcOld)
		if rec == nil || len(rec.Links) == 0 {
			continue
		}
		srcNew := srcOld
		if mapped, ok := pathMap[srcOld]; ok {
			srcNew = mapped
		}
		srcMoved := srcNew != srcOld

		var targets []ext.LinkRewriteTarget
		for _, lk := range rec.Links {
			if lk.TargetEnd <= lk.TargetStart {
				continue
			}
			res := idx.resolveLinkLocked(srcOld, lk)
			if !res.Exists || res.IsExternal || res.SameDoc || res.TargetPath == "" {
				continue
			}
			tgtOld := res.TargetPath
			tgtNew := tgtOld
			if mapped, ok := pathMap[tgtOld]; ok {
				tgtNew = mapped
			}
			tgtMoved := tgtNew != tgtOld
			if !srcMoved && !tgtMoved && !lk.Wiki {
				continue
			}

			newDest := computeRewrittenDest(sim, srcNew, tgtNew, lk)
			if newDest == "" {
				continue
			}
			targets = append(targets, ext.LinkRewriteTarget{
				Link:    lk,
				NewDest: newDest,
			})
		}

		if len(targets) > 0 {
			var zeroSHA [32]byte
			plan.Jobs = append(plan.Jobs, DocRewriteJob{
				OldSourcePath:  srcOld,
				NewSourcePath:  srcNew,
				ExpectedSHA256: rec.SHA256,
				HasSHA256:      !fromOverlay && rec.SHA256 != zeroSHA,
				FromOverlay:    fromOverlay,
				Targets:        targets,
			})
		}
	}

	slices.SortFunc(plan.Jobs, func(a, b DocRewriteJob) int {
		return cmp.Compare(a.NewSourcePath, b.NewSourcePath)
	})
	return plan
}

// PlanSingleDocRewrite 在重命名后若某已打开文档在移动期间发生过编辑，基于其最新提取出的出链重新规划改写目标。
func (idx *Index) PlanSingleDocRewrite(srcOld, srcNew, oldPrefix, newPrefix string, freshLinks []ext.ExtractedLink, preMoveResolve func(ext.ExtractedLink) ResolveResult) []ext.LinkRewriteTarget {
	idx.ensurePathIndex()
	dirPrefix := oldPrefix + "/"
	remap := func(p string) string {
		if p == oldPrefix {
			return newPrefix
		}
		if rest, ok := strings.CutPrefix(p, dirPrefix); ok {
			return newPrefix + "/" + rest
		}
		return p
	}
	var targets []ext.LinkRewriteTarget
	for _, lk := range freshLinks {
		if lk.TargetEnd <= lk.TargetStart {
			continue
		}
		res := preMoveResolve(lk)
		if !res.Exists || res.IsExternal || res.SameDoc || res.TargetPath == "" {
			continue
		}
		tgtNew := remap(res.TargetPath)
		if newDest := computeRewrittenDest(idx, srcNew, tgtNew, lk); newDest != "" {
			targets = append(targets, ext.LinkRewriteTarget{
				Link:    lk,
				NewDest: newDest,
			})
		}
	}
	return targets
}

func computeRewrittenDest(sim *Index, srcNew, tgtNew string, lk ext.ExtractedLink) string {
	if lk.Wiki {
		// 若原 Wiki 目标在移动后的文件表中仍唯一无歧义解析回新目标，保留原文零改动。
		if resolved, ok := sim.resolveWikiTargetLocked(srcNew, lk.Target); ok && resolved == tgtNew {
			return ""
		}
		dest := sim.shortestWikiTargetLocked(srcNew, tgtNew)
		// 原写法显式带 .md/.markdown 且目标扩展名一致时保留扩展名风格，并复核最终仍解析回目标。
		lowerOrig := strings.ToLower(lk.Target)
		lowerTgt := strings.ToLower(tgtNew)
		if strings.HasSuffix(lowerOrig, ".md") && strings.HasSuffix(lowerTgt, ".md") && !strings.HasSuffix(strings.ToLower(dest), ".md") {
			withExt := dest + ".md"
			if resolved, ok := sim.resolveWikiTargetLocked(srcNew, withExt); ok && resolved == tgtNew {
				dest = withExt
			}
		} else if strings.HasSuffix(lowerOrig, ".markdown") && strings.HasSuffix(lowerTgt, ".markdown") && !strings.HasSuffix(strings.ToLower(dest), ".markdown") {
			withExt := dest + ".markdown"
			if resolved, ok := sim.resolveWikiTargetLocked(srcNew, withExt); ok && resolved == tgtNew {
				dest = withExt
			}
		}
		if resolved, ok := sim.resolveWikiTargetLocked(srcNew, dest); !ok || resolved != tgtNew {
			return ""
		}
		if dest == lk.Target {
			return ""
		}
		return dest
	}

	// 普通 Markdown 相对路径或以 '/' 开头的 Vault 根路径链接：
	// 直接在移动后文件表中校验原写法是否仍解析到目标，兼顾目录整移保活与非规范相对路径（如 `../folder/b.md`）修正。
	if resolved, ok := sim.resolveRelativeTargetLocked(srcNew, lk.Target); ok && resolved == tgtNew {
		return ""
	}
	if strings.HasPrefix(lk.Target, "/") {
		dest := "/" + tgtNew
		if dest == lk.Target {
			return ""
		}
		return dest
	}

	newRel := relativeSlashPath(srcNew, tgtNew)
	if strings.HasPrefix(lk.Target, "./") && !strings.HasPrefix(newRel, "../") && !strings.HasPrefix(newRel, "./") {
		newRel = "./" + newRel
	}
	if newRel == lk.Target {
		return ""
	}
	return newRel
}

// ApplyPathMove 在磁盘重命名/移动成功后同步迁移索引内部的 allFiles、diskDocs、overlayDocs 与倒排键：
//   - 若标题来源于旧文件名则同步更新为新文件名；
//   - 若扩展名发生变化（如 .txt <-> .md）则清除旧 diskDocs，由随后的扫盘按新类型重新提取。
func (idx *Index) ApplyPathMove(oldPrefix, newPrefix string) {
	if oldPrefix == "" || newPrefix == "" || oldPrefix == newPrefix {
		return
	}
	dirPrefix := oldPrefix + "/"
	remap := func(p string) (string, bool) {
		if p == oldPrefix {
			return newPrefix, true
		}
		if rest, ok := strings.CutPrefix(p, dirPrefix); ok {
			return newPrefix + "/" + rest, true
		}
		return p, false
	}

	moved := false
	newFiles := make(map[string]FileEntry, len(idx.allFiles))
	for p, fe := range idx.allFiles {
		if np, ok := remap(p); ok {
			fe.Path = np
			newFiles[np] = fe
			moved = true
		} else {
			newFiles[p] = fe
		}
	}
	if !moved {
		return
	}
	idx.allFiles = newFiles

	remapDocs := func(src map[string]*docRecord, dropOnExtChange bool) map[string]*docRecord {
		out := make(map[string]*docRecord, len(src))
		for p, rec := range src {
			if np, ok := remap(p); ok {
				if dropOnExtChange && !strings.EqualFold(path.Ext(p), path.Ext(np)) {
					continue
				}
				cp := *rec
				cp.Path = np
				if cp.Title == trimMDExt(path.Base(p)) || cp.Title == path.Base(p) {
					cp.Title = trimMDExt(path.Base(np))
				}
				out[np] = &cp
			} else {
				out[p] = rec
			}
		}
		return out
	}

	var movedOldPaths, movedNewPaths []string
	for p := range idx.pathToID {
		if np, ok := remap(p); ok {
			movedOldPaths = append(movedOldPaths, p)
			movedNewPaths = append(movedNewPaths, np)
		}
	}
	for _, oldP := range movedOldPaths {
		idx.removeDocFromInverted(oldP)
	}
	idx.diskDocs = remapDocs(idx.diskDocs, true)
	idx.overlayDocs = remapDocs(idx.overlayDocs, false)
	for _, newP := range movedNewPaths {
		if rec := idx.effectiveDoc(newP); rec != nil {
			idx.upsertDocInverted(newP, rec)
		}
	}

	idx.resolveGen++
	idx.contentGen++
	idx.pathIndexDirty = true
	idx.fullInLinksDirty = true
}

func relativeSlashPath(fromDoc, toDoc string) string {
	fromDir := path.Dir(fromDoc)
	if fromDir == "." || fromDir == "" {
		return toDoc
	}
	fromSegs := strings.Split(fromDir, "/")
	toSegs := strings.Split(toDoc, "/")
	common := 0
	for common < len(fromSegs) && common < len(toSegs)-1 && fromSegs[common] == toSegs[common] {
		common++
	}
	parts := make([]string, 0, len(fromSegs)-common+len(toSegs)-common)
	for range len(fromSegs) - common {
		parts = append(parts, "..")
	}
	parts = append(parts, toSegs[common:]...)
	return strings.Join(parts, "/")
}

// wikiAliasShadowKeys 返回新路径在 Wiki 解析中可能遮蔽的全部小写别名键（完整路径、各级后缀及去扩展名后缀）。
func wikiAliasShadowKeys(newPath string) []string {
	lowerFull := strings.ToLower(newPath)
	lowerTrim := strings.ToLower(trimMDExt(newPath))
	var keys []string
	addSuffixes := func(p string) {
		parts := strings.Split(p, "/")
		for i := range parts {
			k := strings.Join(parts[i:], "/")
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	addSuffixes(lowerFull)
	if lowerTrim != lowerFull {
		addSuffixes(lowerTrim)
	}
	return keys
}
