package index_test

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/vault"
	"cella/internal/ext/markdown"
)

func TestDualLayerIndexIsolationAndSnapshotRecovery(t *testing.T) {
	dir := t.TempDir()
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()

	origText := "---\ntitle: 架构设计\naliases: [Arch, 总览]\n---\n\n# 架构设计\n\n参见 [[目标笔记]] 与 [参考](./sub/ref.md#原理)。\n"
	stamp, err := v.CreateFile("notes/arch.md", []byte(origText))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.CreateFile("notes/目标笔记.md", []byte("# 目标笔记\n\n知识库核心机制说明。")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.CreateFile("notes/noise.md", []byte("# 杂项\n\n知识管理与数据库架构文档。")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.CreateFile("notes/sub/ref.md", []byte("# 参考\n\n## 原理\n\nMarkdown parser benchmark.")); err != nil {
		t.Fatal(err)
	}

	idx := index.New()
	addDisk := func(rel, txt string, st vault.FileStamp) {
		doc := markdown.ExtractMarkdown(txt, rel)
		idx.UpsertDiskDoc(index.FileEntry{
			Path:            rel,
			Size:            st.Size,
			ModTimeUnixNano: st.ModTime.UnixNano(),
			SHA256:          st.SHA256,
		}, doc)
	}
	addDisk("notes/arch.md", origText, stamp)
	for _, rel := range []string{"notes/目标笔记.md", "notes/noise.md", "notes/sub/ref.md"} {
		txt, st, err := v.ReadText(rel)
		if err != nil {
			t.Fatal(err)
		}
		addDisk(rel, txt, st)
	}
	idx.MarkDiskReady()

	// 1. CJK 2-gram 连续性复核：查「知识库」必须只命中 目标笔记，绝不误中「知识管理与数据库」。
	hits := idx.SearchFullText("知识库", 20)
	if len(hits) != 1 || hits[0].Path != "notes/目标笔记.md" {
		t.Fatalf("SearchFullText(知识库) = %+v, want only notes/目标笔记.md", hits)
	}
	// 单字中文检索与英文前缀检索。
	singleHits := idx.SearchFullText("库", 20)
	if len(singleHits) < 2 {
		t.Fatalf("SearchFullText(库) = %+v, want >= 2 hits", singleHits)
	}
	prefixHits := idx.SearchFullText("bench", 20)
	if len(prefixHits) != 1 || prefixHits[0].Path != "notes/sub/ref.md" {
		t.Fatalf("SearchFullText(bench) = %+v, want notes/sub/ref.md", prefixHits)
	}

	// 2. QuickOpen 按文件名、标题、别名、路径命中。
	aliasHits := idx.QuickOpen("总览", 10)
	if len(aliasHits) == 0 || aliasHits[0].Path != "notes/arch.md" {
		t.Fatalf("QuickOpen(总览) = %+v, want notes/arch.md", aliasHits)
	}

	// 3. 反链邻接表校验。
	bl := idx.Backlinks("notes/目标笔记.md")
	if len(bl) != 1 || bl[0].SourcePath != "notes/arch.md" || !strings.Contains(bl[0].Context, "目标笔记") {
		t.Fatalf("Backlinks(目标笔记) = %+v", bl)
	}

	// 4. 双层隔离：设置未保存覆盖层后检索与反链实时可见，但序列化 index.bin 绝不持久化覆盖内容。
	overlayText := "# 架构设计\n\n未保存独有关键词：量子草稿 [[noise]]"
	idx.SetOverlayDoc("notes/arch.md", markdown.ExtractMarkdown(overlayText, "notes/arch.md"))
	if oh := idx.SearchFullText("量子草稿", 10); len(oh) != 1 || oh[0].Path != "notes/arch.md" {
		t.Fatalf("overlay search failed: %+v", oh)
	}
	if blNoise := idx.Backlinks("notes/noise.md"); len(blNoise) != 1 || blNoise[0].SourcePath != "notes/arch.md" {
		t.Fatalf("overlay backlink failed: %+v", blNoise)
	}

	snapBytes, err := idx.MarshalDiskSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := index.SaveSnapshotBytes(v, snapBytes); err != nil {
		t.Fatal(err)
	}

	// 从磁盘快照恢复的新索引绝不能包含未保存的「量子草稿」。
	restored := index.New()
	loaded, err := restored.LoadSnapshot(v)
	if err != nil || !loaded {
		t.Fatalf("LoadSnapshot = (%v, %v), want (true, nil)", loaded, err)
	}
	if leaked := restored.SearchFullText("量子草稿", 10); len(leaked) != 0 {
		t.Fatalf("unsaved overlay leaked into persisted snapshot: %+v", leaked)
	}
	if okHits := restored.SearchFullText("知识库", 10); len(okHits) != 1 || okHits[0].Path != "notes/目标笔记.md" {
		t.Fatalf("restored snapshot search failed: %+v", okHits)
	}

	// 撤销覆盖层后原索引立即恢复磁盘基准。
	idx.ClearOverlayDoc("notes/arch.md")
	if afterClear := idx.SearchFullText("量子草稿", 10); len(afterClear) != 0 {
		t.Fatalf("cleared overlay still searchable: %+v", afterClear)
	}

	// 5. 快照损坏自动清理并返回 ErrSnapshotCorrupt。
	corrupt := append([]byte(nil), snapBytes...)
	corrupt[len(corrupt)-1] ^= 0xFF
	if err := v.WriteMetaFile(index.SnapshotFileName, corrupt); err != nil {
		t.Fatal(err)
	}
	brokenIdx := index.New()
	loaded, err = brokenIdx.LoadSnapshot(v)
	if loaded || !errors.Is(err, index.ErrSnapshotCorrupt) {
		t.Fatalf("corrupt LoadSnapshot = (%v, %v), want (false, ErrSnapshotCorrupt)", loaded, err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, vault.MetaDirName, index.SnapshotFileName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("corrupt index.bin should be auto-removed, stat err = %v", statErr)
	}
}

func TestWikiLinkDisambiguationAndResolveGenStability(t *testing.T) {
	idx := index.New()
	files := []string{
		"notes/a.md",
		"notes/b.md",
		"archive/b.md",
		"deep/sub/c.md",
	}
	for _, p := range files {
		idx.UpsertDiskDoc(index.FileEntry{Path: p}, ext.ExtractedDoc{Title: p})
	}
	gen0 := idx.ResolveGen()

	// 同名消歧：notes/a.md 中的 [[b]] 优先解析到同目录的 notes/b.md，而非 archive/b.md。
	got, ok := idx.ResolveWikiTarget("notes/a.md", "b")
	if !ok || got != "notes/b.md" {
		t.Fatalf("ResolveWikiTarget(notes/a.md, b) = (%q, %v), want notes/b.md", got, ok)
	}
	// deep/sub/c.md 与 notes/b.md、archive/b.md 共同祖先均为 0 且深度相同，按字典序稳定选 archive/b.md。
	got2, ok := idx.ResolveWikiTarget("deep/sub/c.md", "b")
	if !ok || got2 != "archive/b.md" {
		t.Fatalf("ResolveWikiTarget(deep/sub/c.md, b) = (%q, %v), want archive/b.md", got2, ok)
	}
	// ShortestWikiTarget 为存在歧义的目标补最短父目录前缀。
	if short := idx.ShortestWikiTarget("deep/sub/c.md", "notes/b.md"); short != "notes/b" {
		t.Fatalf("ShortestWikiTarget = %q, want notes/b", short)
	}
	if short := idx.ShortestWikiTarget("notes/a.md", "deep/sub/c.md"); short != "c" {
		t.Fatalf("ShortestWikiTarget unique = %q, want c", short)
	}

	// 普通正文编辑（未改动文件集合与别名）绝不递增 ResolveGen。
	idx.SetOverlayDoc("notes/a.md", ext.ExtractedDoc{
		Title:     "A",
		PlainText: "正文修改了但没有改别名",
	})
	if idx.ResolveGen() != gen0 {
		t.Fatalf("ResolveGen bumped on ordinary prose edit: %d -> %d", gen0, idx.ResolveGen())
	}
	// 改动别名后 ResolveGen 必须递增。
	idx.SetOverlayDoc("notes/a.md", ext.ExtractedDoc{
		Title:   "A",
		Aliases: []string{"Alpha"},
	})
	if idx.ResolveGen() == gen0 {
		t.Fatalf("ResolveGen did not bump when aliases changed")
	}
}

func TestIndexSecuritySnapshotBoundsTableLinksAndRewriteEdges(t *testing.T) {
	// 1. C1/C2/M1：表格第 2/3 列链接偏移精确且改链不破坏首列；长行前导空白与海量未闭合反引号不崩溃不卡顿。
	tableSrc := "| 列1 | 列2 | 列3 |\n| --- | --- | --- |\n| 文本 | [[target]] | [文](./target.md) |\n"
	doc := markdown.ExtractMarkdown(tableSrc, "notes/t.md")
	if len(doc.Links) != 2 {
		t.Fatalf("table links = %+v, want 2", doc.Links)
	}
	for _, lk := range doc.Links {
		if lk.TargetStart < 0 || lk.TargetEnd > len(tableSrc) || lk.TargetStart >= lk.TargetEnd {
			t.Fatalf("invalid table link target range: %+v", lk)
		}
		if got := tableSrc[lk.TargetStart:lk.TargetEnd]; !strings.Contains(got, "target") {
			t.Fatalf("table link target slice = %q (link=%+v)", got, lk)
		}
	}
	changes, skippedTbl := markdown.RewriteMarkdownLinks(tableSrc, []ext.LinkRewriteTarget{
		{Link: doc.Links[0], NewDest: "renamed"},
		{Link: doc.Links[1], NewDest: "./renamed.md"},
	})
	if len(changes) != 2 || skippedTbl != 0 {
		t.Fatalf("table rewrite = (%d changes, %d skipped), want (2, 0)", len(changes), skippedTbl)
	}

	// 前导空白 + 链接（C2）与未闭合反引号（M1）。
	longIndent := strings.Repeat(" ", 40) + "前文 [[target]] 后文\n" + strings.Repeat("`", 4096) + " [x](a.md)\n"
	_ = markdown.ExtractMarkdown(longIndent, "notes/long.md")

	// 2. H1：协议白名单仅放行 http/https/mailto，拒绝 file:// / ftp:// / tel:。
	for _, bad := range []string{"file:///etc/passwd", "ftp://example.com/a", "tel:12345", "javascript:alert(1)"} {
		if ext.IsExternalURL(bad) {
			t.Fatalf("IsExternalURL(%q) = true, want false", bad)
		}
	}
	for _, good := range []string{"https://example.com/a#b", "http://127.0.0.1", "mailto:hi@example.com"} {
		if !ext.IsExternalURL(good) {
			t.Fatalf("IsExternalURL(%q) = false, want true", good)
		}
	}

	// 3. H2：恶意超大计数快照（带合法 CRC32）绝不触发 OOM 或 panic，返回 ErrSnapshotCorrupt。
	dir := t.TempDir()
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := v.EnsureMetaDir(); err != nil {
		t.Fatal(err)
	}
	goodIdx := index.New()
	goodIdx.UpsertDiskDoc(index.FileEntry{Path: "a.md", SHA256: [32]byte{1}}, ext.ExtractedDoc{Title: "A"})
	goodIdx.MarkDiskReady()
	validSnap, err := goodIdx.MarshalDiskSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	// 篡改文件计数为 0x7FFFFFFF 并重算合法尾部 CRC32，验证绝不触发 OOM 且返回 ErrSnapshotCorrupt。
	oomSnap := append([]byte(nil), validSnap...)
	binary.LittleEndian.PutUint32(oomSnap[8:12], 0x7FFFFFFF)
	sum := crc32.ChecksumIEEE(oomSnap[:len(oomSnap)-4])
	binary.LittleEndian.PutUint32(oomSnap[len(oomSnap)-4:], sum)
	if err := v.WriteMetaFile(index.SnapshotFileName, oomSnap); err != nil {
		t.Fatal(err)
	}
	if loaded, err := index.New().LoadSnapshot(v); loaded || !errors.Is(err, index.ErrSnapshotCorrupt) {
		t.Fatalf("crafted OOM snapshot = (%v, %v), want (false, ErrSnapshotCorrupt)", loaded, err)
	}
	if err := v.WriteMetaFile(index.SnapshotFileName, validSnap[:12]); err != nil {
		t.Fatal(err)
	}
	if loaded, err := index.New().LoadSnapshot(v); loaded || !errors.Is(err, index.ErrSnapshotCorrupt) {
		t.Fatalf("truncated snapshot = (%v, %v), want (false, ErrSnapshotCorrupt)", loaded, err)
	}

	// 4. H2/Unicode 大小写折叠（İ 2B->1B、K 3B->1B 与前导空白 snippet）线性匹配并保留精确原文字节偏移。
	uSrc := "xx İstanbul Kelvin foo yy"
	if pos, end, ok := index.FindSubstringFold(uSrc, "istanbul"); !ok || uSrc[pos:end] != "İstanbul" {
		t.Fatalf("FindSubstringFold Turkish dotted I = (%d, %d, %v), slice=%q", pos, end, ok, uSrc[pos:end])
	}
	if pos, end, ok := index.FindSubstringFold(uSrc, "kelvin"); !ok || uSrc[pos:end] != "Kelvin" {
		t.Fatalf("FindSubstringFold Kelvin sign = (%d, %d, %v), slice=%q", pos, end, ok, uSrc[pos:end])
	}
	if pos, end, ok := index.FindSubstringFold(uSrc, "foo"); !ok || uSrc[pos:end] != "foo" {
		t.Fatalf("FindSubstringFold after multi-byte fold = (%d, %d, %v), slice=%q", pos, end, ok, uSrc[pos:end])
	}
	uIdx := index.New()
	uIdx.UpsertDiskDoc(index.FileEntry{Path: "u.md", SHA256: [32]byte{2}}, markdown.ExtractMarkdown(
		strings.Repeat(" ", 40)+"İstanbul Kelvin K 知识库架构",
		"u.md",
	))
	uIdx.MarkDiskReady()
	if hits := uIdx.SearchFullText("知识库", 10); len(hits) != 1 {
		t.Fatalf("SearchFullText with leading spaces = %+v", hits)
	}

	// 5. H7/H8：MarkDiskReady 递增代际；改扩展名清理旧磁盘元数据；第三文件遮蔽触发改链。
	shIdx := index.New()
	resBefore := shIdx.ResolveGen()
	cntBefore := shIdx.ContentGen()
	shIdx.MarkDiskReady()
	if shIdx.ResolveGen() <= resBefore || shIdx.ContentGen() <= cntBefore {
		t.Fatalf("MarkDiskReady must bump both ResolveGen and ContentGen")
	}

	shIdx.UpsertDiskDoc(index.FileEntry{Path: "notes/a.md", SHA256: [32]byte{1}}, markdown.ExtractMarkdown("引用 [[b]]", "notes/a.md"))
	shIdx.UpsertDiskDoc(index.FileEntry{Path: "archive/b.md", SHA256: [32]byte{2}}, ext.ExtractedDoc{Title: "Archive B"})
	shIdx.UpsertDiskDoc(index.FileEntry{Path: "other/x.md", SHA256: [32]byte{3}}, ext.ExtractedDoc{Title: "Other X"})
	plan := shIdx.PlanRenameRewrite("other/x.md", "notes/b.md")
	foundShadowFix := false
	for _, job := range plan.Jobs {
		if job.NewSourcePath == "notes/a.md" && len(job.Targets) == 1 && job.Targets[0].NewDest == "archive/b" {
			foundShadowFix = true
		}
	}
	if !foundShadowFix {
		t.Fatalf("expected third-file shadowing rewrite notes/a.md [[b]] -> archive/b, got jobs=%+v", plan.Jobs)
	}

	shIdx.ApplyPathMove("other/x.md", "other/x.png")
	if _, ok := shIdx.Doc("other/x.png"); ok {
		t.Fatal("ApplyPathMove changing extension to non-markdown must drop stale DocMeta")
	}

	// 6. H11.4：含 # / % / | 字符的新目标编码与安全拒写。
	mdDoc := markdown.ExtractMarkdown("[link](./old.md#sec)", "notes/src.md")
	encChanges, encSkipped := markdown.RewriteMarkdownLinks("[link](./old.md#sec)", []ext.LinkRewriteTarget{
		{Link: mdDoc.Links[0], NewDest: "./new#1%2.md"},
	})
	if len(encChanges) != 1 || encSkipped != 0 || encChanges[0].Insert != "./new%231%252.md" {
		t.Fatalf("encoded markdown target = (%+v, skipped=%d), want ./new%%231%%252.md", encChanges, encSkipped)
	}
	wikiDoc := markdown.ExtractMarkdown("[[old]]", "notes/src.md")
	if badWiki, badSkipped := markdown.RewriteMarkdownLinks("[[old]]", []ext.LinkRewriteTarget{
		{Link: wikiDoc.Links[0], NewDest: "bad|name"},
	}); len(badWiki) != 0 || badSkipped != 1 {
		t.Fatalf("wiki target containing '|' must be rejected, got (%+v, skipped=%d)", badWiki, badSkipped)
	}
	if hashWiki, hashSkipped := markdown.RewriteMarkdownLinks("[[old]]", []ext.LinkRewriteTarget{
		{Link: wikiDoc.Links[0], NewDest: "new#tag"},
	}); len(hashWiki) != 0 || hashSkipped != 1 {
		t.Fatalf("wiki target containing '#' must be rejected, got (%+v, skipped=%d)", hashWiki, hashSkipped)
	}

	// 7. Frontmatter 引号冲突跳过与同文档部分跳过计数（第 1、9 项）。
	fmSrc := "---\nparent: '[[old]]'\n---\n\n正文 [链接](old.md)\n"
	fmDoc := markdown.ExtractMarkdown(fmSrc, "notes/fm.md")
	if len(fmDoc.Links) != 2 {
		t.Fatalf("expected 2 links in fmSrc, got %+v", fmDoc.Links)
	}
	var fmTargets []ext.LinkRewriteTarget
	for _, lk := range fmDoc.Links {
		if lk.Wiki {
			fmTargets = append(fmTargets, ext.LinkRewriteTarget{Link: lk, NewDest: "O'Brien"})
		} else {
			fmTargets = append(fmTargets, ext.LinkRewriteTarget{Link: lk, NewDest: "O'Brien.md"})
		}
	}
	fmChanges, fmSkipped := markdown.RewriteMarkdownLinks(fmSrc, fmTargets)
	if len(fmChanges) != 1 || fmSkipped != 1 || fmChanges[0].Insert != "O%27Brien.md" {
		t.Fatalf("frontmatter quote conflict partial rewrite = (%+v, skipped=%d), want 1 change + 1 skipped", fmChanges, fmSkipped)
	}
	// 跨行 YAML 单引号中的双链改写为含单引号目标时同样必须跳过，避免写出非法 YAML。
	multiLineFM := "---\nparent: 'notes\n  [[old]]'\n---\n"
	mlDoc := markdown.ExtractMarkdown(multiLineFM, "notes/ml.md")
	if len(mlDoc.Links) != 1 {
		t.Fatalf("expected 1 link in multiLineFM, got %+v", mlDoc.Links)
	}
	if mlChanges, mlSkipped := markdown.RewriteMarkdownLinks(multiLineFM, []ext.LinkRewriteTarget{
		{Link: mlDoc.Links[0], NewDest: "O'Brien"},
	}); len(mlChanges) != 0 || mlSkipped != 1 {
		t.Fatalf("multiline YAML quote conflict must skip, got (%+v, skipped=%d)", mlChanges, mlSkipped)
	}

	// 8. 根目录同名最近邻消歧、./ 相对路径与显式 / 根路径（第 4 项）。
	nearIdx := index.New()
	for _, p := range []string{"b.md", "notes/b.md", "notes/src.md"} {
		nearIdx.UpsertDiskDoc(index.FileEntry{Path: p, SHA256: [32]byte{9}}, ext.ExtractedDoc{Title: p})
	}
	nearIdx.MarkDiskReady()
	if got, ok := nearIdx.ResolveWikiTarget("notes/src.md", "b"); !ok || got != "notes/b.md" {
		t.Fatalf("ResolveWikiTarget(notes/src.md, b) = (%q, %v), want notes/b.md", got, ok)
	}
	if got, ok := nearIdx.ResolveWikiTarget("notes/src.md", "./b"); !ok || got != "notes/b.md" {
		t.Fatalf("ResolveWikiTarget(notes/src.md, ./b) = (%q, %v), want notes/b.md", got, ok)
	}
	if got, ok := nearIdx.ResolveWikiTarget("notes/src.md", "/b"); !ok || got != "b.md" {
		t.Fatalf("ResolveWikiTarget(notes/src.md, /b) = (%q, %v), want b.md", got, ok)
	}
	if short := nearIdx.ShortestWikiTarget("notes/src.md", "b.md"); short != "/b" {
		t.Fatalf("ShortestWikiTarget(notes/src.md, b.md) = %q, want /b", short)
	}

	// 9. .md/.markdown 扩展名消歧与新文件名遮蔽既有别名（第 2 项）。
	extIdx := index.New()
	extIdx.UpsertDiskDoc(index.FileEntry{Path: "new.md", SHA256: [32]byte{1}}, ext.ExtractedDoc{Title: "New MD"})
	extIdx.UpsertDiskDoc(index.FileEntry{Path: "old.md", SHA256: [32]byte{2}}, ext.ExtractedDoc{Title: "Old"})
	extIdx.UpsertDiskDoc(index.FileEntry{Path: "a.md", SHA256: [32]byte{3}}, ext.ExtractedDoc{Title: "A", Aliases: []string{"Nice"}})
	extIdx.UpsertDiskDoc(index.FileEntry{Path: "ref.md", SHA256: [32]byte{4}}, markdown.ExtractMarkdown("[[old]] 与 [[Nice]]", "ref.md"))
	extIdx.MarkDiskReady()

	extPlan := extIdx.PlanRenameRewrite("old.md", "new.markdown")
	if len(extPlan.Jobs) != 1 || len(extPlan.Jobs[0].Targets) != 1 || extPlan.Jobs[0].Targets[0].NewDest != "new.markdown" {
		t.Fatalf(".md/.markdown disambiguation plan = %+v, want NewDest=new.markdown", extPlan.Jobs)
	}

	aliasPlan := extIdx.PlanRenameRewrite("old.md", "Nice.md")
	foundAliasFix := false
	for _, job := range aliasPlan.Jobs {
		if job.NewSourcePath != "ref.md" {
			continue
		}
		for _, tgt := range job.Targets {
			if tgt.Link.Target == "Nice" && tgt.NewDest == "a" {
				foundAliasFix = true
			}
		}
	}
	if !foundAliasFix {
		t.Fatalf("filename shadowing existing alias was not rewritten: %+v", aliasPlan.Jobs)
	}

	// 含路径分隔符的既有别名（aliases: [notes/Nice]）被 notes/old.md -> notes/Nice.md 遮蔽时也必须改写。
	slashAliasIdx := index.New()
	slashAliasIdx.UpsertDiskDoc(index.FileEntry{Path: "a.md", SHA256: [32]byte{1}}, ext.ExtractedDoc{Title: "A", Aliases: []string{"notes/Nice"}})
	slashAliasIdx.UpsertDiskDoc(index.FileEntry{Path: "notes/old.md", SHA256: [32]byte{2}}, ext.ExtractedDoc{Title: "Old"})
	slashAliasIdx.UpsertDiskDoc(index.FileEntry{Path: "src.md", SHA256: [32]byte{3}}, markdown.ExtractMarkdown("引用 [[notes/Nice]]", "src.md"))
	slashAliasIdx.MarkDiskReady()
	slashPlan := slashAliasIdx.PlanRenameRewrite("notes/old.md", "notes/Nice.md")
	foundSlashAliasFix := false
	for _, job := range slashPlan.Jobs {
		if job.NewSourcePath == "src.md" && len(job.Targets) == 1 && job.Targets[0].NewDest == "a" {
			foundSlashAliasFix = true
		}
	}
	if !foundSlashAliasFix {
		t.Fatalf("path-delimited alias shadowing was not rewritten: %+v", slashPlan.Jobs)
	}
}
