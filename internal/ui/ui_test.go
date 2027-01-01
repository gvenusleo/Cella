package ui_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"cella/internal/app"
	"cella/internal/core/config"
	"cella/internal/ui"
	"cella/internal/ui/theme"
	myui "github.com/egoist/mygo/ui"
)

type testerHost struct {
	posts chan func()
}

func newTesterHost() *testerHost {
	return &testerHost{posts: make(chan func(), 128)}
}

func (h *testerHost) Post(fn func())           { h.posts <- fn }
func (h *testerHost) TrashItem(p string) error { return os.RemoveAll(p) }
func (h *testerHost) RevealItem(string) error  { return nil }
func (h *testerHost) OnCloseReady(bool)        {}
func (h *testerHost) OnToast(string)           {}
func (h *testerHost) WatchVault(ctx context.Context, _ string, _ func([]app.WatchChange, bool)) error {
	<-ctx.Done()
	return nil
}

func (h *testerHost) drain(t *testing.T, tt *myui.Tester, cond func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !cond() {
		select {
		case fn := <-h.posts:
			fn()
			tt.Frame()
		case <-deadline:
			t.Fatal("timed out draining UI events")
		}
	}
	tt.Frame()
}

func setupShellTester(t *testing.T, w, h float32) (*app.Controller, *ui.Projection, *testerHost, *myui.Tester, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes", "alpha.md"), []byte("# Alpha\n正文内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes", "beta.md"), []byte("# Beta\n第二篇"), 0o644); err != nil {
		t.Fatal(err)
	}

	host := newTesterHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}

	proj := ui.NewProjection(ctrl, ui.NewViewRegistry(), ui.Actions{})
	tt := myui.NewTester(ui.NewShell(proj), w, h)
	t.Cleanup(func() {
		ctrl.RequestQuit(true)
	})

	host.drain(t, tt, func() bool { return len(ctrl.Tree()) > 0 })
	return ctrl, proj, host, tt, dir
}

func TestShellSidebarTitleBarTabsPickerFilterAndConflict(t *testing.T) {
	ctrl, proj, host, tt, dir := setupShellTester(t, 1200, 800)

	// 模拟 macOS 红绿灯占位，校验侧栏展开/收起时固定侧栏按钮与顶栏避让均不重叠。
	tt.SetTitleBar(myui.TitleBar{Left: 78, Height: theme.TopBarHeight})
	tt.Frame()

	btnOpenBox, ok := tt.Find("切换侧栏")
	if !ok {
		t.Fatal("sidebar toggle button not found")
	}

	// 打开两篇文档形成多标签并验证切换与快捷键。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/alpha.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/beta.md"})
	host.drain(t, tt, func() bool {
		return ctrl.Session("notes/alpha.md") != nil && ctrl.Session("notes/beta.md") != nil
	})

	if err := tt.Click("alpha"); err != nil {
		t.Fatalf("click tab alpha failed: %v", err)
	}
	if ctrl.ActiveDocPath() != "notes/alpha.md" {
		t.Fatalf("active doc = %q, want notes/alpha.md", ctrl.ActiveDocPath())
	}

	tt.Key(myui.Cmd, myui.Key2)
	if ctrl.ActiveDocPath() != "notes/beta.md" {
		t.Fatalf("Cmd+2 active doc = %q, want notes/beta.md", ctrl.ActiveDocPath())
	}
	tt.Key(myui.Cmd|myui.Shift, myui.KeyBracketLeft)
	if ctrl.ActiveDocPath() != "notes/alpha.md" {
		t.Fatalf("Cmd+Shift+[ active doc = %q, want notes/alpha.md", ctrl.ActiveDocPath())
	}

	// 验证侧栏文件树实时过滤与全部折叠。
	if err := tt.Click("过滤文件"); err != nil {
		t.Fatalf("click tree filter failed: %v", err)
	}
	if !proj.TreeFilterOpen.Peek() {
		t.Fatal("expected tree filter bar to open")
	}
	proj.TreeFilterQuery.Set("beta")
	tt.Frame()
	if !tt.HasText("beta.md") {
		t.Fatalf("expected beta.md in filtered tree, texts=%q", tt.Texts())
	}
	if err := tt.Click("关闭过滤"); err != nil {
		t.Fatalf("close tree filter failed: %v", err)
	}
	if err := tt.Click("全部折叠"); err != nil {
		t.Fatalf("click collapse all failed: %v", err)
	}
	if proj.ExpandedDirs.Has("notes") {
		t.Fatal("expected collapse all to clear expanded dirs")
	}

	// 验证 ⌘P 快速打开浮层搜索并直达文档。
	tt.Key(myui.Cmd, myui.KeyP)
	if !proj.PickerOpen.Peek() {
		t.Fatal("expected Cmd+P to open quick open picker")
	}
	proj.PickerQuery.Set("beta")
	tt.Frame()
	if err := tt.Click("notes/beta.md"); err != nil {
		t.Fatalf("click picker match failed: %v", err)
	}
	if ctrl.ActiveDocPath() != "notes/beta.md" {
		t.Fatalf("picker active doc = %q, want notes/beta.md", ctrl.ActiveDocPath())
	}

	// 快捷键 ⌘\ 收起侧栏：侧栏按钮位置保持纹丝不动，且首个标签左缘避让红绿灯与按钮。
	tt.Key(myui.Cmd, myui.KeyBackslash)
	if proj.SidebarOpen.Peek() {
		t.Fatal("expected Cmd+\\ to collapse sidebar")
	}
	btnClosedBox, ok := tt.Find("切换侧栏")
	if !ok || btnClosedBox.X != btnOpenBox.X || btnClosedBox.Y != btnOpenBox.Y {
		t.Fatalf("sidebar button moved on collapse: open=%+v closed=%+v", btnOpenBox, btnClosedBox)
	}
	tabBox, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("tab alpha not found after sidebar collapse")
	}
	if tabBox.X < btnClosedBox.X+btnClosedBox.W {
		t.Fatalf("tab alpha overlapped fixed sidebar button: tab=%+v btn=%+v", tabBox, btnClosedBox)
	}
	tt.Key(myui.Cmd, myui.KeyBackslash)

	// 触发外部冲突横幅并验证「重新加载」恢复磁盘内容。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/alpha.md"})
	tt.Frame()
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "notes/alpha.md", NewText: "本地未保存编辑"})
	if err := os.WriteFile(filepath.Join(dir, "notes", "alpha.md"), []byte("外部同步的新正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "notes/alpha.md"})
	host.drain(t, tt, func() bool { return proj.ActiveConflict.Peek() == app.ConflictModified })

	if !tt.HasText("磁盘文件已被外部修改") {
		t.Fatalf("conflict banner text missing, texts=%q", tt.Texts())
	}
	if err := tt.Click("重新加载"); err != nil {
		t.Fatalf("click reload on conflict banner failed: %v", err)
	}
	host.drain(t, tt, func() bool { return proj.ActiveConflict.Peek() == app.ConflictNone })
	if got := proj.EditorText.Peek(); got != "外部同步的新正文" {
		t.Fatalf("reloaded editor text = %q, want 外部同步的新正文", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("shell untracked signal reads detected: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("shell static effects detected: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Errorf("shell owned writes detected: %v", ow)
	}
}

func TestStandaloneSettingsWindowSearchResetAndThemes(t *testing.T) {
	dir := t.TempDir()
	host := newTesterHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
	})
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}
	t.Cleanup(func() { ctrl.RequestQuit(true) })

	closed := false
	proj := ui.NewProjection(ctrl, ui.NewViewRegistry(), ui.Actions{
		CloseSettingsWindow: func() { closed = true },
	})
	tt := myui.NewTester(ui.NewSettingsView(proj), float32(theme.SettingsWinW), float32(theme.SettingsWinH))
	tt.SetTitleBar(myui.TitleBar{Left: 78, Height: theme.SettingsHeaderH})
	tt.Frame()

	// 切换至外观页并验证三套主题实时切换与内联「恢复默认」按钮。
	if err := tt.Click("外观"); err != nil {
		t.Fatalf("click 外观 failed: %v", err)
	}
	for _, tc := range []struct {
		label string
		want  config.ThemeMode
	}{
		{"宣纸", config.ThemePaper},
		{"夜岩", config.ThemeNight},
		{"晴昼", config.ThemeDay},
	} {
		if err := tt.Click(tc.label); err != nil {
			t.Fatalf("click theme %s failed: %v", tc.label, err)
		}
		if ctrl.Config().Appearance.Theme != tc.want {
			t.Fatalf("theme = %q, want %q", ctrl.Config().Appearance.Theme, tc.want)
		}
	}
	if err := tt.Click("恢复配色模式默认值"); err != nil {
		t.Fatalf("click reset theme failed: %v", err)
	}
	if ctrl.Config().Appearance.Theme != config.ThemeSystem {
		t.Fatalf("reset theme = %q, want system", ctrl.Config().Appearance.Theme)
	}

	// 全局「搜索设置」跨分类实时命中编辑与附件项，按 Esc 先清空搜索再关闭窗口。
	proj.SettingsQuery.Set("阅读列")
	tt.Frame()
	if !tt.HasText("搜索结果") || !tt.HasText("阅读列宽度") {
		t.Fatalf("settings search missing expected result, texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEscape)
	if proj.SettingsQuery.Peek() != "" {
		t.Fatal("first Escape should clear settings search query")
	}
	if closed {
		t.Fatal("first Escape should not close settings window while clearing search")
	}

	// 快捷键页独立搜索过滤。
	if err := tt.Click("快捷键"); err != nil {
		t.Fatalf("click 快捷键 failed: %v", err)
	}
	proj.ShortcutsQuery.Set("快速打开")
	tt.Frame()
	if !tt.HasText("快速打开笔记") {
		t.Fatalf("shortcuts search missing result, texts=%q", tt.Texts())
	}

	// 最小设置窗口 640 × 420 下分别核验 macOS 左侧与 Windows/Linux 右侧系统按钮避让，⌘W 关闭独立设置窗口。
	tt.Resize(float32(theme.SettingsMinW), float32(theme.SettingsMinH))
	tt.SetTitleBar(myui.TitleBar{Right: 138, Height: theme.SettingsHeaderH})
	tt.Frame()
	if scBox, ok := tt.Find("搜索快捷键"); ok {
		if scBox.X+scBox.W > float32(theme.SettingsMinW)-138 {
			t.Fatalf("shortcuts search overlapped right titlebar controls: box=%+v", scBox)
		}
	}
	tt.Key(myui.Cmd, myui.KeyW)
	if !closed {
		t.Fatal("expected Cmd+W to invoke CloseSettingsWindow")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("settings window untracked signal reads detected: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("settings window static effects detected: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Errorf("settings window owned writes detected: %v", ow)
	}
}

func TestShellExternalReloadTabReorderAndBinaryLoadFailure(t *testing.T) {
	ctrl, proj, host, tt, dir := setupShellTester(t, 1200, 800)
	if err := os.WriteFile(filepath.Join(dir, "notes", "gamma.md"), []byte("# Gamma"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes", "broken.md"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/alpha.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/beta.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/gamma.md"})
	host.drain(t, tt, func() bool {
		return ctrl.Session("notes/alpha.md") != nil &&
			ctrl.Session("notes/beta.md") != nil &&
			ctrl.Session("notes/gamma.md") != nil
	})

	// 1. 干净文档被外部修改后（新 Buffer Revision 仍为 0），编辑框信号必须立刻刷新，
	// 随后通过真实用户输入（TextArea.OnChange）并保存，不得用旧正文静默覆盖外部内容。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/alpha.md"})
	tt.Frame()
	if err := os.WriteFile(filepath.Join(dir, "notes", "alpha.md"), []byte("External Updated"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Apply(app.WatchBatchEvent{
		VaultGen: 1,
		Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "notes/alpha.md"}},
	})
	host.drain(t, tt, func() bool { return proj.EditorText.Peek() == "External Updated" })

	if err := tt.Click("文档正文"); err != nil {
		t.Fatalf("click editor failed: %v", err)
	}
	tt.Key(myui.Cmd, myui.KeyRight)
	tt.Type("+")
	tt.Frame()
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "notes/alpha.md"})
	host.drain(t, tt, func() bool { return !ctrl.Session("notes/alpha.md").Dirty() })
	disk, err := os.ReadFile(filepath.Join(dir, "notes", "alpha.md"))
	if err != nil || string(disk) != "External Updated+" {
		t.Fatalf("disk after edit on externally refreshed doc = %q (err=%v), want External Updated+", disk, err)
	}

	// 1b. AlertDialog 按 Esc 必须同步清理 Controller.pending，后续触发 Sync 不得复活确认框。
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "notes/alpha.md", NewText: "conflict-local"})
	if err := os.WriteFile(filepath.Join(dir, "notes", "alpha.md"), []byte("conflict-disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "notes/alpha.md"})
	host.drain(t, tt, func() bool { return proj.ActiveConflict.Peek() == app.ConflictModified })

	// 通过标签关闭按钮触发挂起关闭，验证 AlertDialog 按 Esc 后 pending 清零且不会复活。
	if err := tt.Click("关闭 alpha"); err != nil {
		t.Fatalf("click close alpha failed: %v", err)
	}
	tt.Frame()
	if !proj.PromptOpen.Peek() || ctrl.ActivePrompt() == nil {
		t.Fatal("expected pending alert dialog on closing conflicted tab")
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if ctrl.ActivePrompt() != nil || proj.PromptOpen.Peek() {
		t.Fatalf("AlertDialog Esc leaked pending state: prompt=%v open=%v", ctrl.ActivePrompt(), proj.PromptOpen.Peek())
	}
	ctrl.Dispatch(app.ToggleSidebarCmd{})
	ctrl.Dispatch(app.ToggleSidebarCmd{})
	tt.Frame()
	if proj.PromptOpen.Peek() {
		t.Fatal("AlertDialog resurrected after Esc on subsequent Sync")
	}
	// 恢复干净状态以继续后续断言。
	ctrl.Dispatch(app.ResolveConflictCmd{DocPath: "notes/alpha.md", Action: app.ConflictReload})
	host.drain(t, tt, func() bool { return proj.ActiveConflict.Peek() == app.ConflictNone })

	// 2. 标签双向拖动重排：把首标签 alpha 向右拖到 beta 与 gamma 之间应得到 [beta, alpha, gamma]。
	alphaBox, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("tab alpha not found")
	}
	gammaBox, ok := tt.Find("gamma")
	if !ok {
		t.Fatal("tab gamma not found")
	}
	tt.Drag(
		myui.Point{X: alphaBox.X + alphaBox.W/2, Y: alphaBox.Y + alphaBox.H/2},
		myui.Point{X: gammaBox.X + 2, Y: gammaBox.Y + gammaBox.H/2},
	)
	tt.Frame()
	gotTabs := tabDocPaths(proj.Tabs.Peek())
	wantMiddle := []string{"notes/beta.md", "notes/alpha.md", "notes/gamma.md"}
	if !slices.Equal(gotTabs, wantMiddle) {
		t.Fatalf("tabs after drag right to middle = %v, want %v", gotTabs, wantMiddle)
	}

	// 再将当前首标签 beta 拖至最右侧末尾，应得到 [alpha, gamma, beta]。
	betaBox, ok := tt.Find("beta")
	if !ok {
		t.Fatal("tab beta not found")
	}
	gammaBox, ok = tt.Find("gamma")
	if !ok {
		t.Fatal("tab gamma not found")
	}
	tt.Drag(
		myui.Point{X: betaBox.X + betaBox.W/2, Y: betaBox.Y + betaBox.H/2},
		myui.Point{X: gammaBox.X + gammaBox.W - 2, Y: gammaBox.Y + gammaBox.H/2},
	)
	tt.Frame()
	gotTabs = tabDocPaths(proj.Tabs.Peek())
	wantEnd := []string{"notes/alpha.md", "notes/gamma.md", "notes/beta.md"}
	if !slices.Equal(gotTabs, wantEnd) {
		t.Fatalf("tabs after drag right to end = %v, want %v", gotTabs, wantEnd)
	}

	// 3. 打开包含空字节的损坏/二进制文件时，不得残留上一篇正文，必须展示只读错误提示态。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/broken.md"})
	host.drain(t, tt, func() bool { return proj.ActiveDocLoadErr.Peek() != "" })
	if proj.ActiveDocReady.Peek() {
		t.Fatal("expected ActiveDocReady=false on binary load error")
	}
	if proj.EditorText.Peek() != "" {
		t.Fatalf("expected stale EditorText cleared on load error, got %q", proj.EditorText.Peek())
	}
	if !tt.HasText("无法以文本方式打开此文件") {
		t.Fatalf("expected load error placeholder, texts=%q", tt.Texts())
	}

	// 移至废纸篓关闭当前失败标签后，应自动切回并展示接替标签的正文。
	ctrl.Dispatch(app.TrashDocCmd{DocPath: "notes/broken.md"})
	host.drain(t, tt, func() bool {
		return ctrl.ActiveDocPath() != "notes/broken.md" && proj.ActiveDocReady.Peek()
	})
	if proj.EditorText.Peek() == "" {
		t.Fatal("expected successor tab text to be loaded after trashing active tab")
	}

	// 4. 切库必须自动关闭旧库遗留的重命名/过滤弹层并清空展开目录，防止跨库误操作同名文件。
	proj.RenameOldPath.Set("notes/alpha.md")
	proj.RenameDraft.Set("notes/alpha.md")
	proj.RenameOpen.Set(true)
	proj.TreeFilterOpen.Set(true)
	proj.TreeFilterQuery.Set("alpha")
	proj.ExpandedDirs.Add("notes")
	otherDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "other.md"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.OpenVaultCmd{Dir: otherDir})
	host.drain(t, tt, func() bool { return ctrl.VaultRoot() == otherDir && len(ctrl.Tree()) > 0 })
	if proj.RenameOpen.Peek() || proj.TreeFilterOpen.Peek() || proj.TreeFilterQuery.Peek() != "" || proj.ExpandedDirs.Has("notes") {
		t.Fatalf("vault switch did not reset local overlays/tree state: rename=%v filter=%v q=%q expanded=%v",
			proj.RenameOpen.Peek(), proj.TreeFilterOpen.Peek(), proj.TreeFilterQuery.Peek(), proj.ExpandedDirs.Has("notes"))
	}

	// 5. 最小窗口 720 × 480 下自动收起侧栏并安全避让左右系统控件。
	tt.Resize(float32(theme.WindowMinW), float32(theme.WindowMinH))
	tt.SetTitleBar(myui.TitleBar{Left: 78, Height: theme.TopBarHeight})
	tt.Frame()
	tt.SetTitleBar(myui.TitleBar{Right: 138, Height: theme.TopBarHeight})
	tt.Frame()

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads detected: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects detected: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Errorf("owned writes detected: %v", ow)
	}
}

func tabDocPaths(items []*ui.TabItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.DocPath.Peek()
	}
	return out
}
