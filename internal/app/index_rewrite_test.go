package app_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
)

func setupIndexedController(t *testing.T, dir string) (*app.Controller, *testHost) {
	t.Helper()
	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath:      filepath.Join(t.TempDir(), "vaults.json"),
		AutoSaveDelay:     20 * time.Millisecond,
		OverlayIndexDelay: 10 * time.Millisecond,
	})
	if err := ctrl.ExtRegistry().Register(markdown.NewExtension()); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.ExtRegistry().Enable(t.Context(), markdown.ExtensionID); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
	host.drainUntil(t, func() bool {
		return ctrl.Index() != nil && ctrl.Index().DiskReady()
	})
	t.Cleanup(func() {
		ctrl.WaitBackground()
	})
	return ctrl, host
}

func TestRenameRewritePreMoveSnapshotDisambiguationAndUndo(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "notes", "a.md"), "引用同目录 [[b#小节|别名]] 与 [相对](./b.md#小节)。")
	mustWriteFile(t, filepath.Join(dir, "notes", "b.md"), "# B\n\n## 小节\n\n来自 ![图](./pic.png) 与 [共享](../shared.md)。")
	mustWriteFile(t, filepath.Join(dir, "notes", "pic.png"), "PNG")
	mustWriteFile(t, filepath.Join(dir, "archive", "b.md"), "# 归档 B")
	mustWriteFile(t, filepath.Join(dir, "shared.md"), "# 共享")
	mustWriteFile(t, filepath.Join(dir, "closed-ref.md"), "闭卷引用 [B](notes/b.md) 和 [定义][r]\n\n[r]: notes/b.md \"标题\"\n")

	ctrl, host := setupIndexedController(t, dir)

	// 打开 notes/a.md，使其通过内存单步事务更新并验证 ⌘Z 可一键撤销。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/a.md"})
	host.drainUntil(t, func() bool {
		return ctrl.Session("notes/a.md") != nil
	})

	// 将 notes/b.md 跨目录重命名为 deep/sub/b-new.md。
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "notes/b.md", NewPath: "deep/sub/b-new.md"})
	host.drainUntil(t, func() bool {
		if ctrl.RewritingInFlight() {
			return false
		}
		_, err := os.Stat(filepath.Join(dir, "deep", "sub", "b-new.md"))
		if err != nil {
			return false
		}
		raw, err := os.ReadFile(filepath.Join(dir, "closed-ref.md"))
		return err == nil && strings.Contains(string(raw), "deep/sub/b-new.md")
	})

	// 1. 验证移动前快照防止错绑到 archive/b.md：notes/a.md 中 [[b#小节|别名]] 必须改写为 [[b-new#小节|别名]] 且保留锚点与别名。
	openText := ctrl.Session("notes/a.md").Buf.String()
	if !strings.Contains(openText, "[[b-new#小节|别名]]") {
		t.Fatalf("open doc wikilink rewrite failed: %q", openText)
	}
	if !strings.Contains(openText, "[相对](../deep/sub/b-new.md#小节)") {
		t.Fatalf("open doc relative link rewrite failed: %q", openText)
	}

	// 2. 验证已打开文档的单步撤销可一次性还原全部改链。
	ctrl.Dispatch(app.UndoDocCmd{DocPath: "notes/a.md"})
	if undone := ctrl.Session("notes/a.md").Buf.String(); undone != "引用同目录 [[b#小节|别名]] 与 [相对](./b.md#小节)。" {
		t.Fatalf("single-step undo did not restore original links: %q", undone)
	}

	// 3. 验证被跨目录移动的文档自身的相对出链（图片与共享笔记）已同步重写。
	movedRaw, err := os.ReadFile(filepath.Join(dir, "deep", "sub", "b-new.md"))
	if err != nil {
		t.Fatal(err)
	}
	movedText := string(movedRaw)
	if !strings.Contains(movedText, "![图](../../notes/pic.png)") || !strings.Contains(movedText, "[共享](../../shared.md)") {
		t.Fatalf("moved doc outgoing relative links not updated: %q", movedText)
	}

	// 4. 验证未打开文档中的行内链接与引用式链接定义均已原子写回。
	closedRaw, err := os.ReadFile(filepath.Join(dir, "closed-ref.md"))
	if err != nil {
		t.Fatal(err)
	}
	closedText := string(closedRaw)
	if !strings.Contains(closedText, "[B](deep/sub/b-new.md)") || !strings.Contains(closedText, `[r]: deep/sub/b-new.md "标题"`) {
		t.Fatalf("closed doc links not rewritten: %q", closedText)
	}
}

func TestDirectoryMovePreservesInternalRelativeLinksAndSkipsReadOnly(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "folder", "a.md"), "同目录 [B](./b.md) 与唯一短链 [[b]]。")
	mustWriteFile(t, filepath.Join(dir, "folder", "b.md"), "# B")
	roPath := filepath.Join(dir, "ro-ref.md")
	mustWriteFile(t, roPath, "只读引用 [B](folder/b.md)")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(roPath, 0o444); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(roPath, 0o644) }()
	}

	ctrl, host := setupIndexedController(t, dir)

	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "folder", NewPath: "moved"})
	host.drainUntil(t, func() bool {
		if ctrl.RewritingInFlight() {
			return false
		}
		_, err := os.Stat(filepath.Join(dir, "moved", "a.md"))
		return err == nil
	})
	// 等待后台改写汇总回执落到主线程。
	if runtime.GOOS != "windows" {
		host.drainUntil(t, func() bool {
			host.mu.Lock()
			defer host.mu.Unlock()
			for _, msg := range host.toasts {
				if strings.Contains(msg, "ro-ref.md") {
					return true
				}
			}
			return false
		})
	}

	// 目录整体移动后，目录内部相对链接与唯一 Wiki 短链应保持原文不动。
	gotA, err := os.ReadFile(filepath.Join(dir, "moved", "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotA) != "同目录 [B](./b.md) 与唯一短链 [[b]]。" {
		t.Fatalf("directory internal links unexpectedly modified: %q", string(gotA))
	}
}

func TestOverlayIndexDoesNotLeakToDiskAndUpdatesOnSave(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "note.md"), "# 原标题\n\n初始正文")

	ctrl, host := setupIndexedController(t, dir)
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "note.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("note.md") != nil })

	// 禁用自动保存，编辑内存正文后等待防抖覆盖索引生效。
	ctrl.Dispatch(app.SetAutoSaveCmd{Enabled: false})
	s := ctrl.Session("note.md")
	ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   "note.md",
		Changes:   []text.Change{{Start: s.Buf.Len(), End: s.Buf.Len(), Insert: "\n\n内存独有词条"}},
		BeforeSel: text.Caret(s.Buf.Len()),
		AfterSel:  text.Caret(s.Buf.Len() + len("\n\n内存独有词条")),
	})
	host.drainUntil(t, func() bool {
		return len(ctrl.Index().SearchFullText("内存独有词条", 10)) == 1
	})

	// 序列化磁盘快照时绝不包含未保存的「内存独有词条」。
	snapData, err := ctrl.Index().MarshalDiskSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapData), "内存独有词条") {
		t.Fatal("unsaved overlay content leaked into disk snapshot")
	}

	// 手动保存后，覆盖层清空且磁盘快照已包含最新正文。
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "note.md"})
	host.drainUntil(t, func() bool {
		return !ctrl.Session("note.md").Dirty() && !ctrl.Session("note.md").Saving
	})
	meta, ok := ctrl.Index().Doc("note.md")
	if !ok || meta.FromOverlay {
		t.Fatalf("after save doc should come from disk baseline: ok=%v overlay=%v", ok, meta.FromOverlay)
	}
	if len(ctrl.Index().SearchFullText("内存独有词条", 10)) != 1 {
		t.Fatal("saved term missing from disk index")
	}
}

func TestFileOpDeferralOnCloseStaleCheckAndRebuildEpoch(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "notes", "a.md"), "引用 [[b]] 尾部")
	mustWriteFile(t, filepath.Join(dir, "notes", "b.md"), "# B")
	mustWriteFile(t, filepath.Join(dir, "closed.md"), "闭卷引用 [[b]]")

	ctrl, host := setupIndexedController(t, dir)
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/a.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("notes/a.md") != nil })

	// 1. H6：迟到的 ExternalCheckEvent 若携带过期 CheckSeq，不得误报冲突。
	s := ctrl.Session("notes/a.md")
	ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   "notes/a.md",
		Changes:   []text.Change{{Start: s.Buf.Len(), End: s.Buf.Len(), Insert: "!"}},
		BeforeSel: text.Caret(s.Buf.Len()),
		AfterSel:  text.Caret(s.Buf.Len() + 1),
	})
	ctrl.Apply(app.ExternalCheckEvent{
		VaultGen:  ctrl.VaultGen(),
		SessionID: s.ID,
		DocPath:   s.DocPath,
		CheckSeq:  0, // 过期序号
		Text:      "外部旧内容",
	})
	if s.Conflict != app.ConflictNone {
		t.Fatalf("stale ExternalCheckEvent falsely triggered conflict: %v", s.Conflict)
	}
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "notes/a.md"})
	host.drainUntil(t, func() bool { return !s.Dirty() && !s.Saving })

	// 2. H7：RebuildIndexCmd 推进 IndexEpoch，旧代次批量事件必须被丢弃且重建完成后恢复可检索。
	ctrl.Dispatch(app.RebuildIndexCmd{})
	ctrl.Apply(app.IndexBatchEvent{
		VaultGen:   ctrl.VaultGen(),
		IndexEpoch: 0,
		IndexSeq:   999,
		Complete:   true,
	})
	host.drainUntil(t, func() bool {
		return ctrl.Index().DiskReady() && len(ctrl.Index().Backlinks("notes/b.md")) == 2
	})

	// 3. H5：重命名/闭卷改链在途时请求关闭窗口必须延迟至文件操作与改链全部完成后再回调 OnCloseReady。
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "notes/b.md", NewPath: "notes/b2.md"})
	if ctrl.RequestCloseWindow(false) {
		t.Fatal("RequestCloseWindow must defer while RenameMove / link rewrite is in flight")
	}
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return len(host.closeReady) > 0
	})
	rawClosed, err := os.ReadFile(filepath.Join(dir, "closed.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawClosed), "[[b2]]") {
		t.Fatalf("deferred close cut off closed-file rewrite: %q", string(rawClosed))
	}
}

func TestWatchSequentialConsistencyReadOnlyOpenAndPartialSkip(t *testing.T) {
	dir := t.TempDir()
	docFull := filepath.Join(dir, "doc.md")
	closedFull := filepath.Join(dir, "closed.md")
	roOpenFull := filepath.Join(dir, "ro-open.md")
	mixFull := filepath.Join(dir, "mix.md")
	mustWriteFile(t, docFull, "version0")
	mustWriteFile(t, closedFull, "# V0\n")
	mustWriteFile(t, filepath.Join(dir, "target.md"), "# Target\n")
	mustWriteFile(t, roOpenFull, "只读引用 [[target]]")
	mustWriteFile(t, mixFull, "---\nparent: '[[target]]'\n---\n\n正文 [链](target.md)\n")

	if runtime.GOOS != "windows" {
		if err := os.Chmod(roOpenFull, 0o444); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(roOpenFull, 0o644) }()
	}

	ctrl, host := setupIndexedController(t, dir)
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "doc.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "ro-open.md"})
	host.drainUntil(t, func() bool {
		return ctrl.Session("doc.md") != nil && ctrl.Session("ro-open.md") != nil
	})

	// 1. 第 3 项（已打开文档）：连续两次外部写入 + 连续监听事件，单飞合并后必须收敛至 version2。
	mustWriteFile(t, docFull, "version1")
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "doc.md"}},
	})
	mustWriteFile(t, docFull, "version2")
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "doc.md"}},
	})
	host.drainUntil(t, func() bool {
		s := ctrl.Session("doc.md")
		return s != nil && s.Buf.String() == "version2"
	})
	if s := ctrl.Session("doc.md"); s.Dirty() || s.Conflict != app.ConflictNone {
		t.Fatalf("sequential watch reload ended dirty/conflict: dirty=%v conflict=%v", s.Dirty(), s.Conflict)
	}

	// 2. 第 3 项（未打开文档）：同大小同 mtime 连续改写 V1 -> V2，乱序到达的旧 ExtractSeq 回执不得回滚最新索引。
	fixedTime := time.Now().Add(-time.Minute).Truncate(time.Second)
	mustWriteFile(t, closedFull, "# V1\n")
	_ = os.Chtimes(closedFull, fixedTime, fixedTime)
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "closed.md"}},
	})
	mustWriteFile(t, closedFull, "# V2\n")
	_ = os.Chtimes(closedFull, fixedTime, fixedTime)
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "closed.md"}},
	})
	host.drainUntil(t, func() bool {
		m, ok := ctrl.Index().Doc("closed.md")
		return ok && m.Title == "V2"
	})
	// 注入一条更早序号的乱序旧回执（ExtractSeq=1、同 mtime、不同 SHA），必须被丢弃。
	ctrl.Apply(app.IndexDiskDocEvent{
		VaultGen: ctrl.VaultGen(),
		Items: []app.IndexBatchItem{{
			File: index.FileEntry{
				Path:            "closed.md",
				Size:            5,
				ModTimeUnixNano: fixedTime.UnixNano(),
				SHA256:          [32]byte{0xAA},
			},
			Doc:        ext.ExtractedDoc{Title: "V1"},
			ExtractSeq: 1,
		}},
	})
	if m, ok := ctrl.Index().Doc("closed.md"); !ok || m.Title != "V2" {
		t.Fatalf("stale IndexDiskDocEvent rolled back closed doc title: ok=%v title=%q", ok, m.Title)
	}
	// 迟到的旧批量扫描 IndexBatchEvent（ExtractSeq 更早）同样不得覆盖更新的监听索引或误删路径。
	ctrl.Apply(app.IndexBatchEvent{
		VaultGen: ctrl.VaultGen(),
		IndexSeq: 999,
		Items: []app.IndexBatchItem{{
			File: index.FileEntry{
				Path:            "closed.md",
				Size:            5,
				ModTimeUnixNano: fixedTime.UnixNano(),
				SHA256:          [32]byte{0xBB},
			},
			Doc:        ext.ExtractedDoc{Title: "changed"},
			ExtractSeq: 1,
		}},
		Complete: true,
	})
	if m, ok := ctrl.Index().Doc("closed.md"); !ok || m.Title != "V2" {
		t.Fatalf("stale IndexBatchEvent rolled back newer watch index: ok=%v title=%q", ok, m.Title)
	}

	// 3. 第 1/5/9 项：重命名 target.md -> O'Brien.md：
	//    - 已打开只读文档 ro-open.md 跳过不改脏；
	//    - mix.md 正文 Markdown 链成功改写、Frontmatter 单引号 Wiki 链安全跳过且保留合法 YAML，并上报跳过提示。
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "target.md", NewPath: "O'Brien.md"})
	host.drainUntil(t, func() bool {
		if ctrl.RewritingInFlight() {
			return false
		}
		_, err := os.Stat(filepath.Join(dir, "O'Brien.md"))
		if err != nil {
			return false
		}
		raw, err := os.ReadFile(mixFull)
		return err == nil && strings.Contains(string(raw), "O%27Brien.md")
	})

	mixRaw, err := os.ReadFile(mixFull)
	if err != nil {
		t.Fatal(err)
	}
	mixStr := string(mixRaw)
	if !strings.Contains(mixStr, "parent: '[[target]]'") || !strings.Contains(mixStr, "[链](O%27Brien.md)") {
		t.Fatalf("mix.md partial safe rewrite failed: %q", mixStr)
	}
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		for _, msg := range host.toasts {
			if strings.Contains(msg, "mix.md") {
				return true
			}
		}
		return false
	})

	if runtime.GOOS != "windows" {
		roSess := ctrl.Session("ro-open.md")
		if roSess.Buf.String() != "只读引用 [[target]]" || roSess.Dirty() || roSess.History.CanUndo() {
			t.Fatalf("open read-only doc must be skipped without mutation: text=%q dirty=%v canUndo=%v",
				roSess.Buf.String(), roSess.Dirty(), roSess.History.CanUndo())
		}
		host.mu.Lock()
		foundROToast := false
		for _, msg := range host.toasts {
			if strings.Contains(msg, "ro-open.md") {
				foundROToast = true
				break
			}
		}
		host.mu.Unlock()
		if !foundROToast {
			t.Fatal("expected toast reporting skipped open read-only doc ro-open.md")
		}
	}
}

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
