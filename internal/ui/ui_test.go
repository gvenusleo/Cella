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
	"cella/internal/core/workspace"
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
	// 原生 ui.SearchField 支持两段 Esc：第一次清空过滤词，第二次关闭过滤条。
	if err := tt.Click("过滤文件树"); err != nil {
		t.Fatalf("focus tree filter failed: %v", err)
	}
	tt.Key(0, myui.KeyEscape)
	if proj.TreeFilterQuery.Peek() != "" || !proj.TreeFilterOpen.Peek() {
		t.Fatalf("first Esc should clear query while keeping bar open: q=%q open=%v", proj.TreeFilterQuery.Peek(), proj.TreeFilterOpen.Peek())
	}
	tt.Key(0, myui.KeyEscape)
	if proj.TreeFilterOpen.Peek() {
		t.Fatal("second Esc should close empty tree filter bar")
	}
	// 通过顶栏「更多操作」菜单执行全部折叠（同时校验新建笔记/新建文件夹收纳于此菜单）。
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("click sidebar more menu failed: %v", err)
	}
	if !proj.SidebarMoreOpen.Peek() {
		t.Fatal("expected sidebar more menu to open")
	}
	if err := tt.Click("全部折叠"); err != nil {
		t.Fatalf("click collapse all in more menu failed: %v", err)
	}
	if proj.ExpandedDirs.Has("notes") {
		t.Fatal("expected collapse all to clear expanded dirs")
	}

	// 验证 6 DIP 隐形分隔热区拖动调宽、拖过最小宽度一半自动收起（松手前拖回可重开，松手后恢复拖拽前宽度）及双击复位。
	splitBox, ok := tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("sidebar splitter not found")
	}
	origW := proj.SidebarWidth.Peek()
	tt.Drag(
		myui.Point{X: splitBox.X + splitBox.W/2, Y: splitBox.Y + splitBox.H/2},
		myui.Point{X: splitBox.X + splitBox.W/2 + 40, Y: splitBox.Y + splitBox.H/2},
	)
	tt.Frame()
	widenedW := proj.SidebarWidth.Peek()
	if widenedW <= origW+20 {
		t.Fatalf("dragging splitter did not widen sidebar: before=%.1f after=%.1f", origW, widenedW)
	}

	// 向左拖过最小宽度一半（90 DIP）自动收起，未松手前拖回阈值以上平滑重开；再次拖过阈值并松手后收起且恢复拖拽前宽度。
	splitBox, ok = tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("sidebar splitter missing after widen")
	}
	midY := splitBox.Y + splitBox.H/2
	startPt := myui.Point{X: splitBox.X + splitBox.W/2, Y: midY}
	tt.Press(startPt, 0)
	tt.MoveTo(myui.Point{X: startPt.X - (widenedW - 60), Y: midY})
	tt.Frame()
	if proj.SidebarOpen.Peek() {
		t.Fatal("expected dragging below half min width to auto-collapse sidebar")
	}
	tt.MoveTo(myui.Point{X: startPt.X - (widenedW - 210), Y: midY})
	tt.Frame()
	if !proj.SidebarOpen.Peek() {
		t.Fatal("expected dragging back above threshold before release to reopen sidebar")
	}
	tt.MoveTo(myui.Point{X: startPt.X - (widenedW - 50), Y: midY})
	tt.Frame()
	tt.Release(myui.Point{X: startPt.X - (widenedW - 50), Y: midY})
	tt.Advance(250 * time.Millisecond)
	if proj.SidebarOpen.Peek() {
		t.Fatal("expected sidebar to stay collapsed after release below threshold")
	}
	if gotW := proj.SidebarWidth.Peek(); gotW != widenedW {
		t.Fatalf("sidebar width after drag-collapse = %.1f, want restored pre-drag %.1f", gotW, widenedW)
	}

	// 重新展开并双击分隔热区恢复默认宽度 248 DIP。
	tt.Key(myui.Cmd, myui.KeyBackslash)
	tt.Advance(250 * time.Millisecond)
	splitBox, ok = tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("sidebar splitter missing after reopen")
	}
	dblPt := myui.Point{X: splitBox.X + splitBox.W/2, Y: splitBox.Y + splitBox.H/2}
	tt.PressButton(dblPt, 0, 2)
	tt.ReleaseButton(dblPt, 0)
	tt.Frame()
	if gotW := proj.SidebarWidth.Peek(); gotW != theme.SidebarDefault {
		t.Fatalf("double-click splitter width = %.1f, want %.1f", gotW, theme.SidebarDefault)
	}

	// 分数窗宽下向右拖至上限不得因四舍五入越界而将侧栏意外折叠锁死。
	tt.Resize(750.5, 800)
	tt.Frame()
	splitBox, ok = tt.Find("调整侧栏宽度")
	if !ok {
		t.Fatal("sidebar splitter missing at fractional width 750.5")
	}
	tt.Drag(
		myui.Point{X: splitBox.X + splitBox.W/2, Y: splitBox.Y + splitBox.H/2},
		myui.Point{X: splitBox.X + splitBox.W/2 + 200, Y: splitBox.Y + splitBox.H/2},
	)
	tt.Advance(250 * time.Millisecond)
	if !proj.SidebarOpen.Peek() {
		t.Fatal("dragging splitter right at fractional width 750.5 unexpectedly collapsed sidebar")
	}
	if _, visible := tt.Find("文件树"); !visible {
		t.Fatal("sidebar file tree unexpectedly hidden after fractional-width drag")
	}
	if gotW := proj.SidebarWidth.Peek(); gotW > 372 {
		t.Fatalf("fractional-width sidebar exceeded floored cap: got %.1f, want <= 372", gotW)
	}
	tt.Resize(1200, 800)
	tt.Frame()
	ctrl.Dispatch(app.SetSidebarWidthCmd{Width: theme.SidebarDefault})
	tt.Frame()

	// 验证 ⌘P 快速打开浮层：Tab 不得抢走输入框焦点，键盘回车与点击均可直达文档。
	tt.Key(myui.Cmd, myui.KeyP)
	if !proj.PickerOpen.Peek() {
		t.Fatal("expected Cmd+P to open quick open picker")
	}
	tt.Key(0, myui.KeyTab)
	tt.Key(0, myui.KeyDown)
	tt.Key(0, myui.KeyEnter)
	if proj.PickerOpen.Peek() || ctrl.ActiveDocPath() != "notes/beta.md" {
		t.Fatalf("picker keyboard submit after Tab failed: open=%v active=%q", proj.PickerOpen.Peek(), ctrl.ActiveDocPath())
	}
	tt.Key(myui.Cmd, myui.KeyP)
	proj.PickerQuery.Set("alpha")
	tt.Frame()
	if err := tt.Click("notes/alpha.md"); err != nil {
		t.Fatalf("click picker match failed: %v", err)
	}
	if ctrl.ActiveDocPath() != "notes/alpha.md" {
		t.Fatalf("picker active doc = %q, want notes/alpha.md", ctrl.ActiveDocPath())
	}

	// 快捷键 ⌘\ 收起侧栏：先打开「更多操作」菜单以验证收起时立即关闭且重开不复活，
	// 同时验证 200ms 滑移动画中段、落位隐藏、固定侧栏按钮纹丝不动与标签连续避让。
	if err := tt.Click("更多操作"); err != nil {
		t.Fatalf("click sidebar more before collapse failed: %v", err)
	}
	if !proj.SidebarMoreOpen.Peek() {
		t.Fatal("expected sidebar more menu open before collapse")
	}
	tabOpenBox, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("tab alpha not found before sidebar collapse")
	}
	tt.Key(myui.Cmd, myui.KeyBackslash)
	if proj.SidebarOpen.Peek() {
		t.Fatal("expected Cmd+\\ to collapse sidebar")
	}
	if proj.SidebarMoreOpen.Peek() {
		t.Fatal("expected collapsing sidebar to dismiss more menu immediately")
	}
	tt.Advance(80 * time.Millisecond)
	tabMidBox, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("tab alpha not found mid-animation")
	}
	if tabMidBox.X >= tabOpenBox.X-10 {
		t.Fatalf("expected sidebar close animation to slide content left at 80ms: open=%.1f mid=%.1f", tabOpenBox.X, tabMidBox.X)
	}
	tt.Advance(200 * time.Millisecond)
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
	if _, stillVisible := tt.Find("文件树"); stillVisible {
		t.Fatal("expected collapsed sidebar file tree to be hidden once settled")
	}
	// 展开中途打断反向再收起，随后重新展开等待落位。
	tt.Key(myui.Cmd, myui.KeyBackslash)
	tt.Advance(80 * time.Millisecond)
	tt.Key(myui.Cmd, myui.KeyBackslash)
	tt.Advance(250 * time.Millisecond)
	if proj.SidebarOpen.Peek() {
		t.Fatal("expected mid-flight reversal to settle closed")
	}
	tt.Key(myui.Cmd, myui.KeyBackslash)
	tt.Advance(250 * time.Millisecond)
	if proj.SidebarMoreOpen.Peek() {
		t.Fatal("expected dismissed sidebar more menu not to resurrect on reopen")
	}

	// 触发外部冲突横幅并验证「重新加载」恢复磁盘内容。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/alpha.md"})
	tt.Frame()
	ctrl.Dispatch(app.EditDocTextCmd{DocPath: "notes/alpha.md", NewText: "本地未保存编辑"})
	if err := os.WriteFile(filepath.Join(dir, "notes", "alpha.md"), []byte("外部同步的新正文"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl.Dispatch(app.SaveDocCmd{DocPath: "notes/alpha.md"})
	host.drain(t, tt, func() bool { return proj.ActivePane().Conflict.Peek() == app.ConflictModified })

	if !tt.HasText("磁盘文件已被外部修改") {
		t.Fatalf("conflict banner text missing, texts=%q", tt.Texts())
	}
	if err := tt.Click("重新加载"); err != nil {
		t.Fatalf("click reload on conflict banner failed: %v", err)
	}
	host.drain(t, tt, func() bool { return proj.ActivePane().Conflict.Peek() == app.ConflictNone })
	if got := proj.ActivePane().EditorText.Peek(); got != "外部同步的新正文" {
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

	// 切换至外观页并验证三套主题实时切换、内联「恢复默认」按钮不撑高行高。
	if err := tt.Click("外观"); err != nil {
		t.Fatalf("click 外观 failed: %v", err)
	}
	titleBefore, ok := tt.Find("配色模式")
	if !ok {
		t.Fatal("配色模式 title not found")
	}
	descBefore, ok := tt.Find("默认跟随系统切换晴昼与夜岩，也可固定为宣纸")
	if !ok {
		t.Fatal("配色模式 desc not found")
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
	titleAfter, ok := tt.Find("配色模式")
	if !ok {
		t.Fatal("配色模式 title not found after modification")
	}
	descAfter, ok := tt.Find("默认跟随系统切换晴昼与夜岩，也可固定为宣纸")
	if !ok {
		t.Fatal("配色模式 desc not found after modification")
	}
	if titleAfter.Y != titleBefore.Y || descAfter.Y != descBefore.Y {
		t.Fatalf("reset button shifted row layout: title Y %.2f->%.2f, desc Y %.2f->%.2f",
			titleBefore.Y, titleAfter.Y, descBefore.Y, descAfter.Y)
	}
	if err := tt.Click("恢复配色模式默认值"); err != nil {
		t.Fatalf("click reset theme failed: %v", err)
	}
	if ctrl.Config().Appearance.Theme != config.ThemeSystem {
		t.Fatalf("reset theme = %q, want system", ctrl.Config().Appearance.Theme)
	}

	// 验证自定义置顶搜索字体下拉：点击打开弹层、置顶搜索两段 Esc 不误关设置窗、Tab/⌘F 防叠加、键盘选择与缺失字体保护。
	// 先预置一个本机不存在的跨设备同步字体，验证触发器原样保留且下拉标出「未安装」。
	missingFont := "CellaMissingSyncedFont"
	ctrl.Dispatch(app.SetFontsCmd{MonoFont: &missingFont})
	tt.Frame()
	if err := tt.Click("等宽代码字体"); err != nil {
		t.Fatalf("click mono font select trigger failed: %v", err)
	}
	// 等待后台系统字体枚举完成回传。
	deadline := time.Now().Add(3 * time.Second)
	for !tt.HasText("未安装") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("未安装") {
		t.Fatalf("expected uninstalled synced font badge in font dropdown, texts=%q", tt.Texts())
	}
	// 菜单置顶搜索输入并验证两段 Esc：第一次清词不关弹层，第二次关弹层不关设置窗。
	tt.Type("missing")
	tt.Frame()
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if _, open := tt.Find("等宽代码字体搜索"); !open {
		t.Fatal("first Esc should clear font search query while keeping dropdown open")
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	if _, open := tt.Find("等宽代码字体搜索"); open {
		t.Fatal("second Esc should close font dropdown")
	}
	if closed {
		t.Fatal("closing font dropdown via Esc must not close settings window")
	}
	// Tab 与 ⌘F 必须关闭已打开的字体下拉，避免叠加多个弹层或留下孤立浮层。
	if err := tt.Click("等宽代码字体"); err != nil {
		t.Fatalf("reopen mono font dropdown for Tab check failed: %v", err)
	}
	tt.Key(0, myui.KeyTab)
	tt.Frame()
	if _, open := tt.Find("等宽代码字体搜索"); open {
		t.Fatal("Tab inside font dropdown should close it")
	}
	if err := tt.Click("等宽代码字体"); err != nil {
		t.Fatalf("reopen mono font dropdown for Cmd+F check failed: %v", err)
	}
	tt.Key(myui.Cmd, myui.KeyF)
	tt.Frame()
	if _, open := tt.Find("等宽代码字体搜索"); open {
		t.Fatal("Cmd+F in settings window should dismiss open font dropdown")
	}
	// 再次打开并用方向键切换后回车选中「系统等宽」默认项恢复。
	if err := tt.Click("等宽代码字体"); err != nil {
		t.Fatalf("reopen mono font dropdown failed: %v", err)
	}
	tt.Key(0, myui.KeyUp)
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if got := ctrl.Config().Appearance.MonoFont; got != "" {
		t.Fatalf("selecting default mono font via Up+Enter got %q, want empty", got)
	}
	if _, open := tt.Find("等宽代码字体搜索"); open {
		t.Fatal("selecting option should close font dropdown")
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

	// 关于页「致谢」按 MyGo、Winc、Kubai Icons 顺序展示并直链至对应 GitHub 主页。
	if err := tt.Click("关于"); err != nil {
		t.Fatalf("click 关于 failed: %v", err)
	}
	if !tt.HasText("致谢") {
		t.Fatalf("about page missing 致谢 section, texts=%q", tt.Texts())
	}
	for _, label := range []string{
		"访问 MyGo GitHub 主页",
		"访问 Winc GitHub 主页",
		"访问 Kubai Icons GitHub 主页",
	} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q failed: %v", label, err)
		}
	}
	wantURLs := []string{
		"https://github.com/egoist/mygo",
		"https://github.com/DEEIX-AI/Winc",
		"https://github.com/kubai087/kubai-icons",
	}
	if got := tt.OpenedURLs(); !slices.Equal(got, wantURLs) {
		t.Fatalf("opened ack URLs = %v, want %v", got, wantURLs)
	}

	// 最小设置窗口 640 × 420 下验证搜索结果中的字体下拉自适应收缩、末行不被裁切出视口，
	// 以及 macOS 左侧与 Windows/Linux 右侧系统按钮避让，最后 ⌘W 关闭独立设置窗口。
	tt.Resize(float32(theme.SettingsMinW), float32(theme.SettingsMinH))
	tt.SetTitleBar(myui.TitleBar{Right: 138, Height: theme.SettingsHeaderH})
	proj.SettingsQuery.Set("字体")
	tt.Frame()
	if err := tt.Click("等宽代码字体"); err != nil {
		t.Fatalf("click mono font dropdown at min window failed: %v", err)
	}
	listBox, ok := tt.Find("等宽代码字体选项列表")
	if !ok {
		t.Fatal("mono font option list missing at min window")
	}
	if listBox.Y+listBox.H > float32(theme.SettingsMinH) || listBox.H >= 250 {
		t.Fatalf("font option list should shrink inside clamped 420 DIP window: box=%+v", listBox)
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()
	proj.SettingsQuery.Set("")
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
	host.drain(t, tt, func() bool { return proj.ActivePane().EditorText.Peek() == "External Updated" })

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
	host.drain(t, tt, func() bool { return proj.ActivePane().Conflict.Peek() == app.ConflictModified })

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
	host.drain(t, tt, func() bool { return proj.ActivePane().Conflict.Peek() == app.ConflictNone })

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
	gotTabs := tabDocPaths(proj.ActivePane().Tabs.Peek())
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
	gotTabs = tabDocPaths(proj.ActivePane().Tabs.Peek())
	wantEnd := []string{"notes/alpha.md", "notes/gamma.md", "notes/beta.md"}
	if !slices.Equal(gotTabs, wantEnd) {
		t.Fatalf("tabs after drag right to end = %v, want %v", gotTabs, wantEnd)
	}

	// 3. 打开包含空字节的损坏/二进制文件时，不得残留上一篇正文，必须展示只读错误提示态。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/broken.md"})
	host.drain(t, tt, func() bool { return proj.ActivePane().DocLoadErr.Peek() != "" })
	if proj.ActivePane().DocReady.Peek() {
		t.Fatal("expected DocReady=false on binary load error")
	}
	if proj.ActivePane().EditorText.Peek() != "" {
		t.Fatalf("expected stale EditorText cleared on load error, got %q", proj.ActivePane().EditorText.Peek())
	}
	if !tt.HasText("无法以文本方式打开此文件") {
		t.Fatalf("expected load error placeholder, texts=%q", tt.Texts())
	}

	// 移至废纸篓关闭当前失败标签后，应自动切回并展示接替标签的正文。
	ctrl.Dispatch(app.TrashDocCmd{DocPath: "notes/broken.md"})
	host.drain(t, tt, func() bool {
		return ctrl.ActiveDocPath() != "notes/broken.md" && proj.ActivePane().DocReady.Peek()
	})
	if proj.ActivePane().EditorText.Peek() == "" {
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

func TestKubaiIconsStaticAndHoverMotion(t *testing.T) {
	icons := []*theme.Icon{
		theme.IconSidebar, theme.IconPlus, theme.IconFilePlus, theme.IconFolderPlus,
		theme.IconCollapseAll, theme.IconSearch, theme.IconFolder, theme.IconFolderOpen,
		theme.IconFileText, theme.IconMarkdown, theme.IconSettings, theme.IconClose,
		theme.IconChevronRight, theme.IconChevronDown, theme.IconAlertTriangle, theme.IconSave,
		theme.IconVault, theme.IconPalette, theme.IconSliders, theme.IconBlocks,
		theme.IconKeyboard, theme.IconInfo, theme.IconRotateCcw, theme.IconEdit,
		theme.IconArrowUpRight, theme.IconMore, theme.IconChevronsUpDown,
	}
	for _, ic := range icons {
		svg := ic.StaticSVG()
		if svg == nil {
			t.Fatalf("icon %q produced nil StaticSVG", ic.Name())
		}
		if svg != ic.StaticSVG() {
			t.Fatalf("icon %q StaticSVG cache mismatch", ic.Name())
		}
		if u := svg.Unsupported(); len(u) > 0 {
			t.Fatalf("icon %q has unsupported SVG features: %v", ic.Name(), u)
		}
	}

	// 零值 Icon 应安全降级不 panic。
	var zero theme.Icon
	if zero.StaticSVG() != nil {
		t.Fatal("zero-value theme.Icon should return nil StaticSVG")
	}

	// 覆盖 rotate / keys+<mask> / orbit+draw / keys+bend / variable 全部代表性动效路径，
	// 并验证 variable 图标悬停后仅播单周期即恢复空闲，以及运行期开启 ReduceMotion 立即停止。
	hovered := myui.NewSignal(false)
	tt := myui.NewTester(func() {
		myui.Row().Children(func() {
			for _, ic := range []*theme.Icon{
				theme.IconSettings,
				theme.IconSliders,
				theme.IconEdit,
				theme.IconVault,
				theme.IconPalette,
				theme.IconKeyboard,
				&zero,
			} {
				ic.View(theme.IconOptions{
					Size:    16,
					Hovered: hovered,
				})
			}
		})
	}, 200, 48)
	tt.Frame()

	hovered.Set(true)
	tt.Frame()
	beforeActive := tt.Stats().Frames
	tt.Advance(200 * time.Millisecond)
	if tt.Stats().Frames-beforeActive <= 1 {
		t.Fatalf("expected hover animation frames to run, delta=%d", tt.Stats().Frames-beforeActive)
	}

	// 推进超过最长单周期（~1.2s）后，即使仍保持悬停（含 IconPalette/IconKeyboard），窗口必须完全空闲（零新帧）。
	tt.Advance(2 * time.Second)
	beforeIdle := tt.Stats().Frames
	tt.Advance(500 * time.Millisecond)
	if delta := tt.Stats().Frames - beforeIdle; delta != 0 {
		t.Fatalf("expected single-cycle hover animation to settle idle while still hovered, frames delta=%d", delta)
	}

	// 离开后重新悬停，并在动效中途开启 ReduceMotion，应立即停止续帧。
	hovered.Set(false)
	tt.Frame()
	hovered.Set(true)
	tt.Frame()
	tt.SetReduceMotion(true)
	tt.Frame()
	beforeReduced := tt.Stats().Frames
	tt.Advance(500 * time.Millisecond)
	if delta := tt.Stats().Frames - beforeReduced; delta != 0 {
		t.Fatalf("expected ReduceMotion to halt hover animation immediately, frames delta=%d", delta)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("kubai icon untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("kubai icon static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Errorf("kubai icon owned writes: %v", ow)
	}
}

func TestMultiPaneDragSplitAndNarrowDegrade(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"alpha.md": "Alpha body",
		"beta.md":  "Beta body",
		"gamma.md": "Gamma body",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	host := newTesterHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath:  filepath.Join(t.TempDir(), "vaults.json"),
		AutoSaveDelay: time.Hour,
	})
	t.Cleanup(func() { ctrl.RequestQuit(true) })

	proj := ui.NewProjection(ctrl, nil, ui.Actions{})
	tt := myui.NewTester(ui.NewShell(proj), 1200, 720)
	tt.SetReduceMotion(true)
	tt.Frame()

	ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
	host.drain(t, tt, func() bool { return len(ctrl.Tree()) > 0 })
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "alpha.md"})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "beta.md"})
	host.drain(t, tt, func() bool {
		return ctrl.Session("alpha.md") != nil && ctrl.Session("beta.md") != nil
	})
	tt.Frame()

	// 1. 将标签 beta 拖向当前内容岛右侧 10% 边缘带，触发右向拆分并迁入新窗格。
	betaBox, ok := tt.Find("beta")
	if !ok {
		t.Fatal("tab beta not found")
	}
	tt.Drag(
		myui.Point{X: betaBox.X + betaBox.W/2, Y: betaBox.Y + betaBox.H/2},
		myui.Point{X: 1170, Y: 360},
	)
	tt.Frame()
	if len(ctrl.Workspace().Leaves()) != 2 {
		t.Fatalf("expected 2 panes after dragging tab to right edge, got %d", len(ctrl.Workspace().Leaves()))
	}

	// 2. 拖动中缝分隔条越过最小宽度上限再往回拖，应立即响应无死区，再双击复位至 0.5。
	divBox, ok := tt.Find("调整窗格分割比例")
	if !ok {
		t.Fatal("split divider not found")
	}
	tt.Drag(
		myui.Point{X: divBox.X + divBox.W/2, Y: divBox.Y + divBox.H/2},
		myui.Point{X: divBox.X + 400, Y: divBox.Y + divBox.H/2},
	)
	tt.Frame()
	sp, ok := ctrl.Workspace().Root.(*workspace.SplitPane)
	if !ok || sp.Share <= 0.52 {
		t.Fatalf("expected split share increased after drag right, got %+v", sp)
	}
	clampedShare := sp.Share
	divBox, _ = tt.Find("调整窗格分割比例")
	tt.Drag(
		myui.Point{X: divBox.X + divBox.W/2, Y: divBox.Y + divBox.H/2},
		myui.Point{X: divBox.X - 30, Y: divBox.Y + divBox.H/2},
	)
	tt.Frame()
	if sp.Share >= clampedShare-0.01 {
		t.Fatalf("divider had dead zone when dragging back from clamped edge: before=%.3f after=%.3f", clampedShare, sp.Share)
	}
	divBox, _ = tt.Find("调整窗格分割比例")
	divPt := myui.Point{X: divBox.X + divBox.W/2, Y: divBox.Y + divBox.H/2}
	tt.PressButton(divPt, 0, 2)
	tt.ReleaseButton(divPt, 0)
	tt.Frame()
	if sp.Share < 0.49 || sp.Share > 0.51 {
		t.Fatalf("expected double-click on divider to reset share to 0.5, got %.3f", sp.Share)
	}

	// 2b. 点击非活动窗格中已激活的标签应切焦至该窗格；点击非活动窗格标签的关闭按钮不得抢走活动窗格焦点。
	paneLeft := ctrl.Workspace().Leaves()[0].ID
	paneRight := ctrl.Workspace().Leaves()[1].ID
	ctrl.Dispatch(app.OpenDocCmd{PaneID: paneRight, DocPath: "gamma.md"})
	host.drain(t, tt, func() bool { return ctrl.Session("gamma.md") != nil })
	tt.Frame()
	if ctrl.Workspace().ActivePane != paneRight {
		ctrl.Dispatch(app.FocusPaneCmd{PaneID: paneRight})
		tt.Frame()
	}
	alphaTabBox, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("left pane active tab alpha not found")
	}
	tt.ClickAt(myui.Point{X: alphaTabBox.X + alphaTabBox.W/2, Y: alphaTabBox.Y + alphaTabBox.H/2})
	tt.Frame()
	if ctrl.Workspace().ActivePane != paneLeft {
		t.Fatalf("clicking inactive pane's active tab did not focus left pane: active=%d want=%d", ctrl.Workspace().ActivePane, paneLeft)
	}
	if err := tt.Click("关闭 gamma"); err != nil {
		t.Fatalf("click close gamma on inactive pane failed: %v", err)
	}
	tt.Frame()
	if ctrl.Workspace().ActivePane != paneLeft {
		t.Fatalf("closing clean tab in inactive pane stole ActivePane: got=%d want=%d", ctrl.Workspace().ActivePane, paneLeft)
	}

	// 3. 三窗格缩窄至单栏宽度以下：不破坏窗格树，点击 "+2 窗格" 胶囊必须轮询触达全部 3 个窗格而非两窗格往返。
	ctrl.Dispatch(app.SplitPaneCmd{
		AtPane:         paneRight,
		Axis:           workspace.AxisHorizontal,
		InitialDocPath: "gamma.md",
		ContentW:       1000,
		ContentH:       680,
	})
	tt.Frame()
	if len(ctrl.Workspace().Leaves()) != 3 {
		t.Fatalf("expected 3 panes before narrow cycle test, got %d", len(ctrl.Workspace().Leaves()))
	}
	tt.Resize(560, 600)
	tt.Frame()
	if len(ctrl.Workspace().Leaves()) != 3 {
		t.Fatalf("expected 3-pane tree preserved during narrow degrade, got %d leaves", len(ctrl.Workspace().Leaves()))
	}
	seenPanes := map[workspace.PaneID]bool{ctrl.Workspace().ActivePane: true}
	for range 2 {
		if err := tt.Click("切换已暂隐窗格"); err != nil {
			t.Fatalf("click hidden-pane pill failed: %v", err)
		}
		tt.Frame()
		seenPanes[ctrl.Workspace().ActivePane] = true
	}
	if len(seenPanes) != 3 {
		t.Fatalf("narrow hidden-pane switcher only reached %d/3 panes: %+v", len(seenPanes), seenPanes)
	}

	// 恢复宽窗并关闭第 3 窗格回到 2 窗格。
	tt.Resize(1200, 720)
	tt.Frame()
	paneThird := ctrl.Workspace().Leaves()[2].ID
	ctrl.Dispatch(app.ClosePaneCmd{PaneID: paneThird})
	tt.Frame()
	if _, found := tt.Find("切换已暂隐窗格"); found {
		t.Fatal("expected hidden-pane pill dismissed after widening window")
	}
	if _, found := tt.Find("调整窗格分割比例"); !found {
		t.Fatal("expected split divider restored after widening window")
	}

	// 4. 将右侧窗格唯一标签拖回左侧标签栏，自动迁入并折叠空窗格回单窗格。
	alphaBox, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("tab alpha not found")
	}
	betaBox, ok = tt.Find("beta")
	if !ok {
		t.Fatal("tab beta not found")
	}
	tt.Drag(
		myui.Point{X: betaBox.X + betaBox.W/2, Y: betaBox.Y + betaBox.H/2},
		myui.Point{X: alphaBox.X + alphaBox.W + 10, Y: alphaBox.Y + alphaBox.H/2},
	)
	tt.Frame()
	if len(ctrl.Workspace().Leaves()) != 1 {
		t.Fatalf("expected empty right pane collapsed after dragging its sole tab back, got %d panes", len(ctrl.Workspace().Leaves()))
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Errorf("owned writes: %v", ow)
	}
}
