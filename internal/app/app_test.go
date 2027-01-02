package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cella/internal/app"
	"cella/internal/core/config"
	"cella/internal/core/text"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
	"cella/internal/ext/markdown"
)

type testHost struct {
	posts      chan func()
	mu         sync.Mutex
	closeReady []bool
	toasts     []string
	trashed    []string
	watchBatch func(changes []app.WatchChange, rootRemoved bool)
}

func newTestHost() *testHost {
	return &testHost{posts: make(chan func(), 128)}
}

func (h *testHost) Post(fn func()) {
	h.posts <- fn
}

func (h *testHost) TrashItem(absPath string) error {
	h.mu.Lock()
	h.trashed = append(h.trashed, absPath)
	h.mu.Unlock()
	return os.RemoveAll(absPath)
}

func (h *testHost) RevealItem(string) error { return nil }

func (h *testHost) WatchVault(ctx context.Context, _ string, onBatch func([]app.WatchChange, bool)) error {
	h.mu.Lock()
	h.watchBatch = onBatch
	h.mu.Unlock()
	<-ctx.Done()
	return nil
}

func (h *testHost) OnCloseReady(quit bool) {
	h.mu.Lock()
	h.closeReady = append(h.closeReady, quit)
	h.mu.Unlock()
}

func (h *testHost) OnToast(msg string) {
	h.mu.Lock()
	h.toasts = append(h.toasts, msg)
	h.mu.Unlock()
}

func (h *testHost) drainUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !cond() {
		select {
		case fn := <-h.posts:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for controller condition")
		}
	}
}

func TestSingleFlightSerialSaveAndNewEditDuringSave(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("v0"), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		inFlight      atomic.Int32
		maxConcurrent atomic.Int32
		saveCount     atomic.Int32
		firstStarted  = make(chan struct{})
		releaseFirst  = make(chan struct{})
	)

	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
		SaveFunc: func(v *vault.Vault, docPath string, data []byte, expected *vault.FileStamp) (vault.FileStamp, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)

			n := saveCount.Add(1)
			if n == 1 {
				close(firstStarted)
				<-releaseFirst
			}
			return v.SaveText(docPath, data, expected)
		},
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "note.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("note.md") != nil })

	// 第一次编辑并手动保存，使其卡在写盘中。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "note.md", NewText: "v1"})
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "note.md"})
	<-firstStarted

	// 写盘期间再次编辑并尝试再次保存：严禁启动第二个并发写盘，且状态保持脏态。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "note.md", NewText: "v2"})
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "note.md"})
	if saveCount.Load() != 1 {
		t.Fatalf("expected single-flight save count 1 while in flight, got %d", saveCount.Load())
	}

	// 放行第一次写盘：成功回执不得因内存已前进到 v2 而丢弃，必须更新基准并立刻串联第二轮保存 v2。
	close(releaseFirst)
	host.drainUntil(t, func() bool {
		s := ctrl.Session("note.md")
		return s != nil && !s.Saving && !s.Dirty()
	})

	if maxConcurrent.Load() != 1 || saveCount.Load() != 2 {
		t.Fatalf("maxConcurrent=%d saveCount=%d, want 1 and 2", maxConcurrent.Load(), saveCount.Load())
	}
	disk, err := os.ReadFile(filepath.Join(dir, "note.md"))
	if err != nil || string(disk) != "v2" {
		t.Fatalf("disk content = %q (err=%v), want v2", disk, err)
	}
}

func TestSaveFailurePreservesDirtyAndNonBlockingCloseInterception(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "doc.md"), []byte("init"), 0o644); err != nil {
		t.Fatal(err)
	}

	var failSave atomic.Bool
	failSave.Store(true)

	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
		SaveFunc: func(v *vault.Vault, docPath string, data []byte, expected *vault.FileStamp) (vault.FileStamp, error) {
			if failSave.Load() {
				return vault.FileStamp{}, errors.New("disk full")
			}
			return v.SaveText(docPath, data, expected)
		},
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "doc.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("doc.md") != nil })
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "doc.md", NewText: "unsaved"})

	// 正常关闭窗口应先拦截（返回 false），待保存失败后弹出非阻塞确认而非卡死或丢失脏态。
	if allow := ctrl.RequestCloseWindow(false); allow {
		t.Fatal("expected normal close with dirty doc to defer")
	}
	host.drainUntil(t, func() bool { return ctrl.ActivePrompt() != nil })
	s := ctrl.Session("doc.md")
	if !s.Dirty() || s.Saving {
		t.Fatalf("failed save must keep dirty and release queue: dirty=%v saving=%v", s.Dirty(), s.Saving)
	}

	// 取消关闭，恢复磁盘可写后再发起退出：异步保存成功后自动触发 OnCloseReady(true)。
	ctrl.Dispatch(app.CancelPendingActionCmd{})
	failSave.Store(false)
	if allow := ctrl.RequestQuit(false); allow {
		t.Fatal("expected quit with dirty doc to defer")
	}
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return len(host.closeReady) == 1 && host.closeReady[0]
	})
	disk, _ := os.ReadFile(filepath.Join(dir, "doc.md"))
	if string(disk) != "unsaved" {
		t.Fatalf("expected flushed content 'unsaved', got %q", disk)
	}
}

func TestSessionEndingReturnsImmediatelyAndWatcherSuppressesSelfSave(t *testing.T) {
	dir := t.TempDir()
	notePath := filepath.Join(dir, "watch.md")
	if err := os.WriteFile(notePath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "watch.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("watch.md") != nil })

	// 自身保存后收到相同内容的文件监听事件：必须抑制，绝不误报冲突。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "watch.md", NewText: "saved-by-self"})
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "watch.md"})
	host.drainUntil(t, func() bool { return !ctrl.Session("watch.md").Dirty() })

	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: 1,
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "watch.md"}},
	})
	ctrl.WaitBackground()
	for len(host.posts) > 0 {
		(<-host.posts)()
	}
	if ctrl.Session("watch.md").Conflict != app.ConflictNone {
		t.Fatalf("self-save watch event falsely triggered conflict: %v", ctrl.Session("watch.md").Conflict)
	}

	// 本地有未保存修改且磁盘被外部改写：文件监听对账必须转入冲突态。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "watch.md", NewText: "local-dirty"})
	if err := os.WriteFile(notePath, []byte("external-change"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: 1,
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "watch.md"}},
	})
	host.drainUntil(t, func() bool { return ctrl.Session("watch.md").Conflict == app.ConflictModified })

	// 系统结束会话（SessionEnding=true）不可取消：绝不弹窗阻塞，直接返回 true。
	if allow := ctrl.RequestQuit(true); !allow || ctrl.ActivePrompt() != nil {
		t.Fatalf("SessionEnding quit must return immediately without prompt: allow=%v prompt=%v", allow, ctrl.ActivePrompt())
	}
}

func TestPendingQuitFlushesNewEditDuringSave(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("a0"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte("b0"), 0o644); err != nil {
		t.Fatal(err)
	}

	firstA := make(chan struct{})
	releaseA := make(chan struct{})
	var aStarted atomic.Bool

	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
		SaveFunc: func(v *vault.Vault, docPath string, data []byte, expected *vault.FileStamp) (vault.FileStamp, error) {
			if docPath == "a.md" && aStarted.CompareAndSwap(false, true) {
				close(firstA)
				<-releaseA
			}
			return v.SaveText(docPath, data, expected)
		},
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "a.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "b.md"})
	host.drainUntil(t, func() bool {
		return ctrl.Session("a.md") != nil && ctrl.Session("b.md") != nil
	})

	// A 开始写盘并卡住，B 此时干净；发起退出后在等待期间修改 B。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "a.md", NewText: "a1"})
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "a.md"})
	<-firstA

	if allow := ctrl.RequestQuit(false); allow {
		t.Fatal("expected quit to wait for in-flight save of a.md")
	}
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "b.md", NewText: "b1-during-quit"})

	// 放行 A：退出前必须复核并把 B 的新编辑也落盘后再通知 OnCloseReady；
	// 同时确认等待期间再次触发关闭标签不会覆写 c.pending。
	ctrl.Dispatch(app.CloseTabCmd{PaneID: 1, TabID: 2})
	close(releaseA)
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return len(host.closeReady) == 1 && host.closeReady[0]
	})

	diskB, err := os.ReadFile(filepath.Join(dir, "b.md"))
	if err != nil || string(diskB) != "b1-during-quit" {
		t.Fatalf("b.md on disk = %q (err=%v), want b1-during-quit", diskB, err)
	}
}

func TestConflictReloadStaleRecreateExclusiveAndRenameCollision(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.md")
	pathB := filepath.Join(dir, "b.md")
	if err := os.WriteFile(pathA, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}

	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}
	t.Cleanup(func() { ctrl.RequestQuit(true) })

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "a.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "b.md"})
	host.drainUntil(t, func() bool {
		return ctrl.Session("a.md") != nil && ctrl.Session("b.md") != nil
	})

	// 1. 冲突重载过期回执：若重载读盘期间又有新输入，过期回执不得覆盖新输入。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "a.md", NewText: "local-v1"})
	oldRev := ctrl.Session("a.md").Buf.Revision()
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "a.md", NewText: "local-v2"})
	ctrl.Apply(app.DocLoadedEvent{
		VaultGen:    1,
		DocPath:     "a.md",
		Text:        "stale-disk",
		IsReload:    true,
		SessionID:   ctrl.Session("a.md").ID,
		ExpectedRev: oldRev,
	})
	if got := ctrl.Session("a.md").Buf.String(); got != "local-v2" {
		t.Fatalf("stale reload overwrote fresh edit: got %q, want local-v2", got)
	}

	// 2. 重命名目标碰撞保护：B 磁盘已被外部删除但内存有未保存修改时，禁止把 A 重命名为 B。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "b.md", NewText: "b-unsaved"})
	if err := os.Remove(pathB); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "a.md", NewPath: "b.md"})
	if got := ctrl.Session("b.md"); got == nil || got.Buf.String() != "b-unsaved" {
		t.Fatalf("rename clobbered target unsaved session: %+v", got)
	}

	// 3. 「重新创建」独占保护：B 先因外部删除进入 ConflictDeleted，随后同步工具恢复了 b.md；
	// 点击「重新创建」必须走独占创建并转入冲突，绝不能静默覆盖已恢复的文件。
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "b.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("b.md").Conflict == app.ConflictDeleted })

	if err := os.WriteFile(pathB, []byte("restored-by-sync"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.ResolveConflictCmd{DocPath: "b.md", Action: app.ConflictRecreate})
	host.drainUntil(t, func() bool { return ctrl.Session("b.md").Conflict == app.ConflictModified })

	diskB, err := os.ReadFile(pathB)
	if err != nil || string(diskB) != "restored-by-sync" {
		t.Fatalf("ConflictRecreate overwrote restored file: got %q (err=%v)", diskB, err)
	}

	// 4. 高频调整侧栏宽度：单飞串行写状态后磁盘最终宽度必须为最后一次设置值 299。
	for _, w := range []float32{220, 240, 260, 280, 299} {
		ctrl.Dispatch(app.SetSidebarWidthCmd{Width: w})
	}
	ctrl.WaitBackground()
	for len(host.posts) > 0 {
		(<-host.posts)()
	}
	ctrl.WaitBackground()
	for len(host.posts) > 0 {
		(<-host.posts)()
	}
	v, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	st, err := config.LoadVaultState(v)
	if err != nil || st.SidebarWidth != 299 {
		t.Fatalf("persisted SidebarWidth = %v (err=%v), want 299", st.SidebarWidth, err)
	}
}

func TestRootReplacementBlocksTrashAndWatchDuringSaveReconciles(t *testing.T) {
	parent := t.TempDir()
	vaultDir := filepath.Join(parent, "vault")
	movedDir := filepath.Join(parent, "vault-moved")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "doc.md"), []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}

	saveStarted := make(chan struct{})
	releaseSave := make(chan struct{})
	var hooked atomic.Bool

	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
		SaveFunc: func(v *vault.Vault, docPath string, data []byte, expected *vault.FileStamp) (vault.FileStamp, error) {
			stamp, err := v.SaveText(docPath, data, expected)
			if hooked.CompareAndSwap(false, true) {
				close(saveStarted)
				<-releaseSave
			}
			return stamp, err
		},
	})
	if !ctrl.TryOpenInitialVault(vaultDir) {
		t.Fatal("TryOpenInitialVault failed")
	}
	t.Cleanup(func() { ctrl.RequestQuit(true) })

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "doc.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("doc.md") != nil })

	// 1. 保存写盘完成但回执尚未回主线程的窗口内，磁盘被外部改写且监听到达：
	// 保存收口后必须补做对账并刷新出外部新正文。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "doc.md", NewText: "saved-v1"})
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "doc.md"})
	<-saveStarted
	if err := os.WriteFile(filepath.Join(vaultDir, "doc.md"), []byte("external-after-write"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: 1,
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "doc.md"}},
	})
	close(releaseSave)
	host.drainUntil(t, func() bool {
		s := ctrl.Session("doc.md")
		return s != nil && !s.Saving && s.Buf.String() == "external-after-write"
	})

	// 2. 外部移动原 Vault 并在原路径放一个新目录：废纸篓操作必须被 ValidateRoot 拦截，绝不误删新目录文件。
	if err := os.Rename(vaultDir, movedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	innocent := filepath.Join(vaultDir, "doc.md")
	if err := os.WriteFile(innocent, []byte("other-vault-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.TrashDocCmd{DocPath: "doc.md"})
	if !ctrl.RootMoved() {
		t.Fatal("expected RootMoved to be true after vault directory replacement")
	}
	if _, err := os.Stat(innocent); err != nil {
		t.Fatalf("innocent file in replaced directory was touched: %v", err)
	}
}

func TestFineGrainedChangesUndoRedoAndComposingPausesAutoSave(t *testing.T) {
	vaultDir := t.TempDir()
	docFile := filepath.Join(vaultDir, "note.md")
	if err := os.WriteFile(docFile, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		mu            sync.Mutex
		pendingTimers []func()
		blockNextSave atomic.Bool
		saveWritten   = make(chan struct{}, 1)
		releaseSave   = make(chan struct{})
	)
	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath:  filepath.Join(t.TempDir(), "vaults.json"),
		AutoSaveDelay: 10 * time.Millisecond,
		SaveFunc: func(v *vault.Vault, docPath string, data []byte, expected *vault.FileStamp) (vault.FileStamp, error) {
			st, err := v.SaveText(docPath, data, expected)
			if err == nil && blockNextSave.CompareAndSwap(true, false) {
				// 模拟写盘刚落盘即被外部进程覆写，同时阻塞回执以复现 S01 并发窗口。
				_ = os.WriteFile(docFile, []byte("external tail"), 0o600)
				saveWritten <- struct{}{}
				<-releaseSave
			}
			return st, err
		},
		AfterFunc: func(_ time.Duration, fn func()) func() {
			mu.Lock()
			idx := len(pendingTimers)
			pendingTimers = append(pendingTimers, fn)
			mu.Unlock()
			return func() {
				mu.Lock()
				pendingTimers[idx] = nil
				mu.Unlock()
			}
		},
	})
	if !ctrl.TryOpenInitialVault(vaultDir) {
		t.Fatal("TryOpenInitialVault failed")
	}
	t.Cleanup(func() { ctrl.RequestQuit(true) })

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "note.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("note.md") != nil })
	sess := ctrl.Session("note.md")

	// 1. 进入 IME 组字态后提交中间改动：自动保存必须暂停，触发全部挂起定时器也不应落盘。
	ctrl.Dispatch(app.SetDocComposingCmd{DocPath: "note.md", Composing: true})
	ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   "note.md",
		Changes:   []text.Change{{Start: 6, End: 11, Insert: "zhong"}},
		BeforeSel: text.Selection{Anchor: 6, Head: 11},
		AfterSel:  text.Caret(11),
		Merge:     text.MergeNone,
	})
	mu.Lock()
	for _, fn := range pendingTimers {
		if fn != nil {
			fn()
		}
	}
	mu.Unlock()
	if sess.Saving {
		t.Fatal("auto-save should stay paused while Composing == true")
	}

	// 2. 模拟 GTK/IMM32 紧随其后的 ReplaceText 合并为单个撤销单元，并结束组字恢复自动保存。
	ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:          "note.md",
		Changes:          []text.Change{{Start: 6, End: 11, Insert: "中文"}},
		BeforeSel:        text.Caret(11),
		AfterSel:         text.Caret(6 + len("中文")),
		Merge:            text.MergeNone,
		CoalescePrevUndo: true,
	})
	ctrl.Dispatch(app.SetDocComposingCmd{DocPath: "note.md", Composing: false})

	mu.Lock()
	timers := append([]func(){}, pendingTimers...)
	mu.Unlock()
	for _, fn := range timers {
		if fn != nil {
			fn()
		}
	}
	host.drainUntil(t, func() bool { return !sess.Dirty() && !sess.Saving })
	data, err := os.ReadFile(docFile)
	if err != nil || string(data) != "hello 中文" {
		t.Fatalf("persisted disk = %q (err=%v), want %q", string(data), err, "hello 中文")
	}

	// 3. 单次撤销直接还原至原始 "hello world"，重做再回到 "hello 中文"。
	ctrl.Dispatch(app.UndoDocCmd{DocPath: "note.md"})
	if sess.Buf.String() != "hello world" {
		t.Fatalf("after single Undo, buf = %q, want %q", sess.Buf.String(), "hello world")
	}
	ctrl.Dispatch(app.RedoDocCmd{DocPath: "note.md"})
	if sess.Buf.String() != "hello 中文" {
		t.Fatalf("after Redo, buf = %q, want %q", sess.Buf.String(), "hello 中文")
	}

	// 4. 回归 S01：保存进行中叠加 IME 组字并收到外部监听变更，若组字先于保存回执结束，
	//    watchDirty 必须保留至保存完成后触发对账，绝不静默丢弃保存收尾阶段的外部修改。
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		ok := host.watchBatch != nil
		host.mu.Unlock()
		return ok
	})
	emitWatch := func(path string) {
		host.mu.Lock()
		fn := host.watchBatch
		host.mu.Unlock()
		fn([]app.WatchChange{{Op: app.WatchWrite, Path: path}}, false)
	}

	blockNextSave.Store(true)
	ctrl.Dispatch(app.ApplyDocChangesCmd{
		DocPath:   "note.md",
		Changes:   []text.Change{{Start: sess.Buf.Len(), End: sess.Buf.Len(), Insert: "!"}},
		BeforeSel: text.Caret(sess.Buf.Len()),
		AfterSel:  text.Caret(sess.Buf.Len() + 1),
		Merge:     text.MergeNone,
	})
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "note.md"})
	<-saveWritten
	if !sess.Saving {
		t.Fatal("expected sess.Saving == true while save receipt is blocked")
	}
	ctrl.Dispatch(app.SetDocComposingCmd{DocPath: "note.md", Composing: true})
	emitWatch("note.md")
	// 同步消化监听事件投递到主线程的队列项（此时 Saving && Composing 同时为真）。
	host.drainUntil(t, func() bool { return len(host.posts) == 0 })
	// 组字先于保存回执结束：不得提前清空 watchDirty。
	ctrl.Dispatch(app.SetDocComposingCmd{DocPath: "note.md", Composing: false})
	close(releaseSave)
	// 保存回执到达后必须触发延迟对账，识别到外部修改并静默重载 "external tail"。
	host.drainUntil(t, func() bool { return !sess.Saving && sess.Buf.String() == "external tail" })
}

func TestPasteImageAndMultiPaneLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "notes", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes", "sub", "guide.md"), []byte("# 指南\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.md"), []byte("# 另一篇\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host := newTestHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath:  filepath.Join(t.TempDir(), "vaults.json"),
		AutoSaveDelay: time.Hour,
	})
	if err := ctrl.ExtRegistry().Register(markdown.NewExtension()); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.ExtRegistry().Enable(t.Context(), markdown.ExtensionID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ctrl.RequestQuit(true) })
	ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
	host.drainUntil(t, func() bool { return len(ctrl.Tree()) > 0 })

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/sub/guide.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("notes/sub/guide.md") != nil })
	sess := ctrl.Session("notes/sub/guide.md")

	// 1. 粘贴图片：独占落盘至 assets/，子目录文档生成 ../../assets/... 相对路径，且支持单步撤销。
	endPos := sess.Buf.Len()
	ctrl.Dispatch(app.PasteImageCmd{
		PaneID:            ctrl.Workspace().ActivePane,
		DocPath:           "notes/sub/guide.md",
		SessionID:         sess.ID,
		ExpectedRev:       sess.Buf.Revision(),
		HasExpectedRev:    true,
		ExpectedReloadGen: sess.ReloadGen,
		Sel:               text.Caret(endPos),
		Ext:               "png",
		Data:              []byte("\x89PNG\r\n\x1a\nfake-image"),
		FormatLink: func(docPath, savedPath string) string {
			return markdown.FormatImageLink(docPath, savedPath, "架构图")
		},
	})
	host.drainUntil(t, func() bool { return strings.Contains(sess.Buf.String(), "![架构图](../../assets/") })
	pastedText := sess.Buf.String()
	// 单步撤销应完整移除插入的 Markdown 图片语法。
	ctrl.Dispatch(app.UndoDocCmd{OriginPaneID: ctrl.Workspace().ActivePane, DocPath: "notes/sub/guide.md"})
	if sess.Buf.String() != "# 指南\n\n" {
		t.Fatalf("undo after PasteImageCmd = %q, want original", sess.Buf.String())
	}
	ctrl.Dispatch(app.RedoDocCmd{OriginPaneID: ctrl.Workspace().ActivePane, DocPath: "notes/sub/guide.md"})
	if sess.Buf.String() != pastedText {
		t.Fatalf("redo after PasteImageCmd = %q, want %q", sess.Buf.String(), pastedText)
	}

	// 2. 过期的 ExpectedRev 不得把图片语法错插到已变动正文中，且已保存的附件保留并给 Toast。
	staleRev := sess.Buf.Revision()
	ctrl.Dispatch(app.ApplyDocChangesCmd{
		OriginPaneID: ctrl.Workspace().ActivePane,
		DocPath:      "notes/sub/guide.md",
		Changes:      []text.Change{{Start: sess.Buf.Len(), End: sess.Buf.Len(), Insert: "\n新输入"}},
		BeforeSel:    text.Caret(sess.Buf.Len()),
		AfterSel:     text.Caret(sess.Buf.Len() + len("\n新输入")),
		Merge:        text.MergeNone,
	})
	beforeStale := sess.Buf.String()
	ctrl.Dispatch(app.PasteImageCmd{
		PaneID:            ctrl.Workspace().ActivePane,
		DocPath:           "notes/sub/guide.md",
		SessionID:         sess.ID,
		ExpectedRev:       staleRev,
		HasExpectedRev:    true,
		ExpectedReloadGen: sess.ReloadGen,
		Sel:               text.Caret(0),
		Ext:               "png",
		Data:              []byte("\x89PNG\r\n\x1a\nstale"),
		FormatLink: func(docPath, savedPath string) string {
			return markdown.FormatImageLink(docPath, savedPath, "stale")
		},
	})
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return len(host.toasts) > 0
	})
	if sess.Buf.String() != beforeStale {
		t.Fatalf("stale PasteImageCmd mutated buffer: %q", sess.Buf.String())
	}

	// 2b. 显式 ExpectedRev=0（HasExpectedRev=true）不得在文档已修改（rev>0）时被静默覆盖，
	//     且外部重载后新 Buffer 修订归零时，旧 ReloadGen 的粘贴回执必须被拒绝。
	host.mu.Lock()
	toastCountBefore := len(host.toasts)
	host.mu.Unlock()
	ctrl.Dispatch(app.PasteImageCmd{
		PaneID:            ctrl.Workspace().ActivePane,
		DocPath:           "notes/sub/guide.md",
		SessionID:         sess.ID,
		ExpectedRev:       0,
		HasExpectedRev:    true,
		ExpectedReloadGen: sess.ReloadGen,
		Sel:               text.Caret(0),
		Ext:               "png",
		Data:              []byte("\x89PNG\r\n\x1a\nrev0-stale"),
		FormatLink: func(docPath, savedPath string) string {
			return markdown.FormatImageLink(docPath, savedPath, "rev0")
		},
	})
	host.drainUntil(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return len(host.toasts) > toastCountBefore
	})
	if sess.Buf.String() != beforeStale {
		t.Fatalf("ExpectedRev=0 stale paste mutated buffer: %q", sess.Buf.String())
	}
	// 同会话连续两次快速 PasteImageCmd 单飞门禁：第二次在途被忽略，只多落盘 1 个附件。
	assetsBefore, _ := filepath.Glob(filepath.Join(dir, "assets", "*.png"))
	ctrl.Dispatch(app.PasteImageCmd{
		PaneID:            ctrl.Workspace().ActivePane,
		DocPath:           "notes/sub/guide.md",
		SessionID:         sess.ID,
		ExpectedRev:       sess.Buf.Revision(),
		HasExpectedRev:    true,
		ExpectedReloadGen: sess.ReloadGen,
		Sel:               text.Caret(sess.Buf.Len()),
		Ext:               "png",
		Data:              []byte("\x89PNG\r\n\x1a\nsingle1"),
		FormatLink: func(docPath, savedPath string) string {
			return markdown.FormatImageLink(docPath, savedPath, "single1")
		},
	})
	ctrl.Dispatch(app.PasteImageCmd{
		PaneID:            ctrl.Workspace().ActivePane,
		DocPath:           "notes/sub/guide.md",
		SessionID:         sess.ID,
		ExpectedRev:       sess.Buf.Revision(),
		HasExpectedRev:    true,
		ExpectedReloadGen: sess.ReloadGen,
		Sel:               text.Caret(sess.Buf.Len()),
		Ext:               "png",
		Data:              []byte("\x89PNG\r\n\x1a\nsingle2"),
		FormatLink: func(docPath, savedPath string) string {
			return markdown.FormatImageLink(docPath, savedPath, "single2")
		},
	})
	host.drainUntil(t, func() bool { return strings.Contains(sess.Buf.String(), "![single1]") })
	ctrl.WaitBackground()
	assetsAfter, _ := filepath.Glob(filepath.Join(dir, "assets", "*.png"))
	if len(assetsAfter) != len(assetsBefore)+1 {
		t.Fatalf("single-flight paste created %d files, want +1", len(assetsAfter)-len(assetsBefore))
	}
	// 外部静默重载使 Revision 归零但 ReloadGen 递增：旧 ReloadGen 回执必须拒绝插入。
	oldReloadGen := sess.ReloadGen
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "notes/sub/guide.md"})
	host.drainUntil(t, func() bool { return !sess.Dirty() })
	if err := os.WriteFile(filepath.Join(dir, "notes", "sub", "guide.md"), []byte("# 重载正文\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "notes/sub/guide.md"}},
	})
	host.drainUntil(t, func() bool { return sess.ReloadGen > oldReloadGen })
	ctrl.Apply(app.ImagePastedEvent{
		VaultGen:          ctrl.VaultGen(),
		PaneID:            ctrl.Workspace().ActivePane,
		DocPath:           "notes/sub/guide.md",
		SessionID:         sess.ID,
		ExpectedRev:       0,
		ExpectedReloadGen: oldReloadGen,
		Sel:               text.Caret(0),
		SavedPath:         "assets/aba.png",
		FormatLink: func(docPath, savedPath string) string {
			return markdown.FormatImageLink(docPath, savedPath, "aba")
		},
	})
	if sess.Buf.String() != "# 重载正文\n" {
		t.Fatalf("stale ReloadGen ImagePastedEvent mutated reloaded doc: %q", sess.Buf.String())
	}

	// 3. 多窗格拆分：空间不足拒绝并提示；空间充足拆出右窗格并支持同文档独立 WYSIWYG/Source 视图态。
	pane1 := ctrl.Workspace().ActivePane
	ctrl.Dispatch(app.SplitPaneCmd{
		AtPane:   pane1,
		Axis:     workspace.AxisHorizontal,
		ContentW: 500, // < 300*2 + 6
		ContentH: 600,
	})
	if len(ctrl.Workspace().Leaves()) != 1 {
		t.Fatalf("expected narrow split rejected, got %d panes", len(ctrl.Workspace().Leaves()))
	}

	ctrl.Dispatch(app.SplitPaneCmd{
		AtPane:   pane1,
		Axis:     workspace.AxisHorizontal,
		ContentW: 900,
		ContentH: 600,
	})
	if len(ctrl.Workspace().Leaves()) != 2 {
		t.Fatalf("expected 2 panes after split, got %d", len(ctrl.Workspace().Leaves()))
	}
	pane2 := ctrl.Workspace().ActivePane
	if pane2 == pane1 {
		t.Fatal("expected split to focus new pane")
	}

	// 仅在 pane2 切换源码模式，pane1 保持所见即所得，两者共享同一 DocSession。
	ctrl.Dispatch(app.ToggleViewModeCmd{PaneID: pane2})
	if got := ctrl.Workspace().FindPane(pane1).ActiveTab().ViewMode; got == "source" {
		t.Fatalf("pane1 viewMode leaked source: %q", got)
	}
	if got := ctrl.Workspace().FindPane(pane2).ActiveTab().ViewMode; got != "source" {
		t.Fatalf("pane2 viewMode = %q, want source", got)
	}

	// 4. 关闭双窗格中其中一个窗格的脏文档标签：因另一窗格仍持有该文档，不触发落盘确认弹窗且保留会话，
	//    同时空窗格自动折叠回单窗格。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "notes/sub/guide.md", NewText: "# 重载正文\n本地未保存修改"})
	p2Tab := ctrl.Workspace().FindPane(pane2).ActiveTab().ID
	ctrl.Dispatch(app.CloseTabCmd{PaneID: pane2, TabID: p2Tab})
	if ctrl.ActivePrompt() != nil || len(ctrl.Workspace().Leaves()) != 1 {
		t.Fatalf("expected non-last tab of dirty doc to close silently and collapse pane: prompt=%v panes=%d",
			ctrl.ActivePrompt(), len(ctrl.Workspace().Leaves()))
	}
	if ctrl.Session("notes/sub/guide.md") == nil || !ctrl.Session("notes/sub/guide.md").Dirty() {
		t.Fatal("expected shared dirty session to stay alive while remaining pane holds it")
	}

	// 5. 窄窗 `[A | B]` 拖走单标签窗格重组为 `[B | A]`（SplitMoveTabCmd 折叠源窗格后验证空间）。
	ctrl.Dispatch(app.OpenDocCmd{PaneID: pane1, DocPath: "other.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("other.md") != nil })
	ctrl.Dispatch(app.SplitPaneCmd{
		AtPane:         pane1,
		Axis:           workspace.AxisHorizontal,
		InitialDocPath: "other.md",
		ContentW:       700,
		ContentH:       600,
	})
	paneB := ctrl.Workspace().ActivePane
	tabB := ctrl.Workspace().FindPane(paneB).ActiveTab().ID
	ctrl.Dispatch(app.SplitMoveTabCmd{
		FromPane: paneB,
		TabID:    tabB,
		AtPane:   pane1,
		Axis:     workspace.AxisHorizontal,
		Before:   true,
		ContentW: 700, // 仅够两栏，若未在候选验证前折叠 paneB 会误判为三栏过窄
		ContentH: 600,
	})
	leaves := ctrl.Workspace().Leaves()
	if len(leaves) != 2 || leaves[0].ActiveTab().DocPath != "other.md" {
		t.Fatalf("expected SplitMoveTabCmd to reorder single-tab pane to left in 700 DIP width, leaves=%d first=%v",
			len(leaves), leaves[0].ActiveTab())
	}

	// 6. 脏文档重命名期间并发收到旧路径删除监听事件，不得陷入 ConflictDeleted。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "other.md", NewText: "dirty-before-rename"})
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "other.md", NewPath: "renamed.md"})
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchRemove, Path: "other.md"}},
	})
	host.drainUntil(t, func() bool { return ctrl.Session("renamed.md") != nil })
	ctrl.WaitBackground()
	for {
		select {
		case fn := <-host.posts:
			fn()
		default:
			goto drainedRename
		}
	}
drainedRename:
	if rs := ctrl.Session("renamed.md"); rs == nil || rs.Conflict != app.ConflictNone {
		t.Fatalf("dirty rename + concurrent watch event left unexpected conflict: %+v", rs)
	}

	// 6b. 干净文档重命名锁定期间收到真实外部改写通知，重命名完成后必须按新路径补核并刷新内存正文。
	if err := os.WriteFile(filepath.Join(dir, "ext-rename.md"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "ext-rename.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("ext-rename.md") != nil })
	if err := os.WriteFile(filepath.Join(dir, "ext-rename.md"), []byte("external"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "ext-rename.md", NewPath: "ext-moved.md"})
	// 锁定期间模拟监听通知到达原路径。
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "ext-rename.md"}},
	})
	host.drainUntil(t, func() bool {
		ms := ctrl.Session("ext-moved.md")
		return ms != nil && ms.Buf != nil && ms.Buf.String() == "external"
	})
	if ms := ctrl.Session("ext-moved.md"); ms.Conflict != app.ConflictNone || ms.Dirty() {
		t.Fatalf("post-rename watch reconciliation left dirty=%v conflict=%v", ms.Dirty(), ms.Conflict)
	}

	// 6c. 目录重命名期间仅收到目录级事件与新路径写入事件（未命中旧路径会话），迁移完成后仍必须对子文档补核并刷新内存正文。
	if err := os.MkdirAll(filepath.Join(dir, "dirmove"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dirmove", "child.md"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "dirmove/child.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("dirmove/child.md") != nil })
	if err := os.WriteFile(filepath.Join(dir, "dirmove", "child.md"), []byte("external-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "dirmove", NewPath: "dirmoved"})
	// 仅上报目录重命名与新路径写入，模拟系统先落盘后回执前事件按新路径到达。
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: ctrl.VaultGen(),
		Changes: []app.WatchChange{
			{Op: app.WatchRename, Path: "dirmoved", OldPath: "dirmove", IsDir: true},
			{Op: app.WatchWrite, Path: "dirmoved/child.md"},
		},
	})
	host.drainUntil(t, func() bool {
		cs := ctrl.Session("dirmoved/child.md")
		return cs != nil && cs.Buf != nil && cs.Buf.String() == "external-dir"
	})
	if cs := ctrl.Session("dirmoved/child.md"); cs.Conflict != app.ConflictNone || cs.Dirty() {
		t.Fatalf("post-dir-rename reconciliation left dirty=%v conflict=%v", cs.Dirty(), cs.Conflict)
	}

	// 7. 废纸篓删除非活动窗格中正在显示的文档后，该窗格的接替标签必须自动加载会话。
	if err := os.WriteFile(filepath.Join(dir, "backup.md"), []byte("backup body"), 0o644); err != nil {
		t.Fatal(err)
	}
	inactivePane := ctrl.Workspace().Leaves()[1].ID
	if inactivePane == ctrl.Workspace().ActivePane {
		inactivePane = ctrl.Workspace().Leaves()[0].ID
	}
	ctrl.Dispatch(app.OpenDocCmd{PaneID: inactivePane, DocPath: "backup.md"})
	ctrl.Dispatch(app.OpenDocCmd{PaneID: inactivePane, DocPath: "renamed.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("backup.md") != nil })
	// 切回另一窗格作为活动窗格，再直接删掉 inactivePane 的活动文档 renamed.md。
	otherPane := ctrl.Workspace().Leaves()[0].ID
	if otherPane == inactivePane {
		otherPane = ctrl.Workspace().Leaves()[1].ID
	}
	ctrl.Dispatch(app.FocusPaneCmd{PaneID: otherPane})
	ctrl.Dispatch(app.TrashDocCmd{DocPath: "renamed.md"})
	host.drainUntil(t, func() bool { return ctrl.Session("renamed.md") == nil })
	if p := ctrl.Workspace().FindPane(inactivePane); p != nil && p.ActiveTab() != nil {
		succPath := p.ActiveTab().DocPath
		host.drainUntil(t, func() bool { return ctrl.Session(succPath) != nil })
	}
}
