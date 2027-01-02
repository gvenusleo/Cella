package ui_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cella/internal/app"
	"cella/internal/core/workspace"
	"cella/internal/ext/markdown"
	mdview "cella/internal/ext/markdown/view"
	"cella/internal/ui"
	"cella/internal/ui/theme"
	myui "github.com/egoist/mygo/ui"
)

func setupIndexedShellTester(t *testing.T, w, h float32, files map[string]string) (*app.Controller, *ui.Projection, *testerHost, *myui.Tester, string) {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	host := newTesterHost()
	ctrl := app.NewController(host, app.Options{
		RegistryPath: filepath.Join(t.TempDir(), "vaults.json"),
	})
	if err := ctrl.ExtRegistry().Register(markdown.NewExtension()); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.ExtRegistry().Enable(t.Context(), markdown.ExtensionID); err != nil {
		t.Fatal(err)
	}
	if !ctrl.TryOpenInitialVault(dir) {
		t.Fatal("TryOpenInitialVault failed")
	}

	views := ui.NewViewRegistry()
	views.RegisterDocView(markdown.DocKind, markdown.ExtensionID, mdview.NewRenderer())
	proj := ui.NewProjection(ctrl, views, ui.Actions{})
	tt := myui.NewTester(ui.NewShell(proj), w, h)
	t.Cleanup(func() {
		ctrl.RequestQuit(true)
		ctrl.WaitBackground()
	})

	host.drain(t, tt, func() bool {
		return len(ctrl.Tree()) > 0 && ctrl.Index() != nil && ctrl.Index().DiskReady()
	})
	return ctrl, proj, host, tt, dir
}

func TestUnifiedSearchPaletteFindReplaceAndInspector(t *testing.T) {
	targetMD := `---
title: 目标参考文档
aliases:
  - 别名代号
status: 稳定
---

# 一级标题

主段落介绍核心原理。

## 二级细节

详细说明检索与双链架构。
`
	guideMD := `# 架构指南

这里介绍本地优先索引架构，同时引用了 [[target|目标文档]]。

重复出现的旧词第一处，以及旧词第二处，末尾保留锚点尾部。
`
	ctrl, proj, host, tt, _ := setupIndexedShellTester(t, 1280, 760, map[string]string{
		"notes/target.md": targetMD,
		"notes/guide.md":  guideMD,
	})

	// 1. ⌘P 快速打开按别名命中 notes/target.md。
	tt.Key(myui.Cmd, myui.KeyP)
	if !proj.PickerOpen.Peek() || proj.PickerMode.Peek() != ui.PickerModeQuickOpen {
		t.Fatalf("expected QuickOpen mode, open=%v mode=%v", proj.PickerOpen.Peek(), proj.PickerMode.Peek())
	}
	proj.PickerQuery.Set("别名代号")
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/target.md" && ap != nil && ap.DocReady.Peek()
	})

	// 2. ⌘P 中键入 '>' 切入命令面板并执行「切换右侧检视抽屉」。
	tt.Key(myui.Cmd, myui.KeyP)
	proj.PickerQuery.Set(">切换右侧检视")
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	tt.Advance(250 * time.Millisecond)
	if !proj.InspectorOpen.Peek() {
		t.Fatal("expected '>' command mode to open inspector drawer")
	}

	// 3. 检视抽屉三标签页：大纲点击跳转、反链点击跳转与信息统计/属性展示。
	if !tt.HasText("一级标题") || !tt.HasText("二级细节") {
		t.Fatalf("inspector outline missing headings, texts=%q", tt.Texts())
	}
	if err := tt.Click("二级细节"); err != nil {
		t.Fatalf("click outline heading failed: %v", err)
	}
	tt.Frame()
	wantHeadingOff := strings.Index(targetMD, "## 二级细节")
	if got := proj.ActivePane().CursorByte.Peek(); got != wantHeadingOff {
		t.Fatalf("outline jump cursor = %d, want %d", got, wantHeadingOff)
	}

	// 信息标签展示属性与统计。
	if err := tt.Click("信息"); err != nil {
		t.Fatalf("click info tab failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("稳定") || !tt.HasText("notes/target.md") {
		t.Fatalf("inspector info tab missing metadata/properties, texts=%q", tt.Texts())
	}

	// 反链标签展示来自 guide.md 的引用摘录，点击跳回 guide.md 对应链接偏移。
	if err := tt.Click("反链"); err != nil {
		t.Fatalf("click backlinks tab failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("架构指南") {
		t.Fatalf("inspector backlinks missing guide source card, texts=%q", tt.Texts())
	}
	if err := tt.Click("架构指南 第 3 行"); err != nil {
		t.Fatalf("click backlink snippet failed: %v", err)
	}
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/guide.md" && ap != nil && ap.DocReady.Peek()
	})
	tt.Frame()
	wantLinkOff := strings.Index(guideMD, "[[target|目标文档]]")
	if got := proj.ActivePane().CursorByte.Peek(); got != wantLinkOff {
		t.Fatalf("backlink jump cursor = %d, want %d", got, wantLinkOff)
	}

	// 4. ⇧⌘F 全局全文检索命中中文连续短语并跳转。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/target.md"})
	host.drain(t, tt, func() bool { return ctrl.ActiveDocPath() == "notes/target.md" })
	tt.Key(myui.Cmd|myui.Shift, myui.KeyF)
	if !proj.PickerOpen.Peek() || proj.PickerMode.Peek() != ui.PickerModeSearch {
		t.Fatalf("expected global search mode, open=%v mode=%v", proj.PickerOpen.Peek(), proj.PickerMode.Peek())
	}
	proj.PickerQuery.Set("本地优先索引架构")
	tt.Frame()
	if !tt.HasText("架构指南") {
		t.Fatalf("global search missing guide hit, texts=%q", tt.Texts())
	}
	tt.Key(0, myui.KeyEnter)
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/guide.md" && ap != nil && ap.DocReady.Peek()
	})

	// 5. 窄窗降级：侧栏与检视抽屉同时打开时，缩窄至 760 优先隐藏右侧检视抽屉且不改写持久化偏好 InspectorOpen，拉宽自动恢复。
	tt.Resize(760, 760)
	tt.Advance(250 * time.Millisecond)
	if !proj.InspectorOpen.Peek() {
		t.Fatal("narrow window must not overwrite persisted InspectorOpen preference")
	}
	if _, found := tt.Find("右侧检视抽屉"); found {
		t.Fatal("expected right inspector drawer auto-hidden on narrow window before sidebar")
	}
	if _, found := tt.Find("文件树"); !found {
		t.Fatal("expected left sidebar to remain visible when only inspector needs to yield")
	}
	tt.Resize(1280, 760)
	tt.Advance(250 * time.Millisecond)
	if _, found := tt.Find("右侧检视抽屉"); !found {
		t.Fatal("expected right inspector drawer to restore automatically on wider window")
	}

	// 验证检视抽屉左侧隐形热区拖动调宽与双击复位至默认 260 DIP。
	splitBox, ok := tt.Find("调整检视抽屉宽度")
	if !ok {
		t.Fatal("inspector splitter not found")
	}
	origW := proj.InspectorWidth.Peek()
	tt.Drag(
		myui.Point{X: splitBox.X + splitBox.W/2, Y: splitBox.Y + splitBox.H/2},
		myui.Point{X: splitBox.X + splitBox.W/2 - 50, Y: splitBox.Y + splitBox.H/2},
	)
	tt.Frame()
	if gotW := proj.InspectorWidth.Peek(); gotW <= origW+25 {
		t.Fatalf("dragging inspector splitter left did not widen drawer: before=%.1f after=%.1f", origW, gotW)
	}
	splitBox, _ = tt.Find("调整检视抽屉宽度")
	dblPt := myui.Point{X: splitBox.X + splitBox.W/2, Y: splitBox.Y + splitBox.H/2}
	tt.PressButton(dblPt, 0, 2)
	tt.ReleaseButton(dblPt, 0)
	tt.Frame()
	if gotW := proj.InspectorWidth.Peek(); gotW != theme.InspectorDefault {
		t.Fatalf("double-click inspector splitter width = %.1f, want %.1f", gotW, theme.InspectorDefault)
	}

	// 收起检视抽屉，测试双窗格页内查找替换（含非法正则提示、单步全部替换撤销与远端窗格选区保留）。
	tt.Key(myui.Cmd|myui.Shift, myui.KeyBackslash)
	tt.Advance(250 * time.Millisecond)
	if proj.InspectorOpen.Peek() {
		t.Fatal("expected Cmd+Shift+\\ to close inspector")
	}

	pane1 := ctrl.Workspace().ActivePane
	ctrl.Dispatch(app.SplitPaneCmd{
		AtPane:   pane1,
		Axis:     workspace.AxisHorizontal,
		ContentW: 1000,
		ContentH: 700,
	})
	tt.Frame()
	pane2 := ctrl.Workspace().ActivePane
	if pane2 == pane1 {
		t.Fatal("expected split pane to create distinct pane2")
	}

	// 右窗格选中末尾的 "锚点尾部"。
	sess := ctrl.Session("notes/guide.md")
	anchorByteStart := strings.Index(guideMD, "锚点尾部")
	anchorU16Start := sess.Buf.ByteToUTF16(anchorByteStart)
	anchorU16End := sess.Buf.ByteToUTF16(anchorByteStart + len("锚点尾部"))
	tt.ClickAt(myui.Point{X: 980, Y: 160})
	tt.Frame()
	p2Setter, _ := tt.TextInputState().Client.(myui.TextInputSelectionSetter)
	if p2Setter == nil {
		t.Fatal("missing pane2 TextInputSelectionSetter")
	}
	p2Setter.SetTextSelection(myui.TextInputRange{Start: anchorU16Start, End: anchorU16End})
	tt.Frame()

	// 切回左窗格并打开页内替换（⌥⌘F）。
	ctrl.Dispatch(app.FocusPaneCmd{PaneID: pane1})
	tt.Frame()
	tt.Key(myui.Cmd|myui.Alt, myui.KeyF)
	tt.Frame()
	pp1 := proj.Pane(pane1)
	if !pp1.FindOpen.Peek() || !pp1.FindReplaceOpen.Peek() {
		t.Fatalf("expected find+replace open on pane1: open=%v replace=%v", pp1.FindOpen.Peek(), pp1.FindReplaceOpen.Peek())
	}

	// 开启正则并输入非法表达式，应安全提示而不崩溃。
	pp1.FindRegex.Set(true)
	pp1.FindQuery.Set("[unclosed")
	tt.Frame()
	if pp1.FindRegexErr.Peek() == "" || !tt.HasText("正则无效") {
		t.Fatalf("expected invalid regex status, err=%q", pp1.FindRegexErr.Peek())
	}

	// 关闭正则，检索「旧词」并全部替换为「全新词汇」。
	pp1.FindRegex.Set(false)
	pp1.FindQuery.Set("旧词")
	tt.Frame()
	if got := len(pp1.FindMatches.Peek()); got != 2 {
		t.Fatalf("find matches for 旧词 = %d, want 2", got)
	}
	pp1.FindReplaceText.Set("全新词汇")
	tt.Frame()
	if err := tt.Click("全部替换"); err != nil {
		t.Fatalf("click 全部替换 failed: %v", err)
	}
	tt.Frame()
	if strings.Count(sess.Buf.String(), "全新词汇") != 2 || strings.Contains(sess.Buf.String(), "旧词") {
		t.Fatalf("replace all failed, buf = %q", sess.Buf.String())
	}

	// 切回右窗格确认选区仍精准保留在「锚点尾部」。
	tt.Resize(560, 700)
	tt.Frame()
	if err := tt.Click("切换已暂隐窗格"); err != nil {
		t.Fatalf("switch to pane2 failed: %v", err)
	}
	tt.Frame()
	if err := tt.Focus("Markdown 编辑器"); err != nil {
		t.Fatalf("focus pane2 failed: %v", err)
	}
	tt.Frame()
	p2Live := tt.TextInputState().Client
	if p2Live == nil {
		t.Fatal("missing live pane2 TextInputClient")
	}
	selText, _ := p2Live.TextForRange(p2Live.Selection().Range)
	if selText != "锚点尾部" {
		t.Fatalf("pane2 selection after replace all = %q, want 锚点尾部", selText)
	}

	// 单步 ⌘Z 完整撤销全部替换。
	ctrl.Dispatch(app.UndoDocCmd{DocPath: "notes/guide.md"})
	tt.Frame()
	if sess.Buf.String() != guideMD {
		t.Fatalf("single undo did not restore original guide text:\ngot:  %q\nwant: %q", sess.Buf.String(), guideMD)
	}

	// 6. ⇧⌘P 命令面板执行统一命令 ID「切换源码模式」。
	tt.Resize(1280, 760)
	tt.Frame()
	tt.Key(myui.Cmd|myui.Shift, myui.KeyP)
	if !proj.PickerOpen.Peek() || proj.PickerMode.Peek() != ui.PickerModeCommands {
		t.Fatalf("expected command palette mode, open=%v mode=%v", proj.PickerOpen.Peek(), proj.PickerMode.Peek())
	}
	proj.PickerQuery.Set("切换源码模式")
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if !proj.ActivePane().SourceMode.Peek() {
		t.Fatal("expected command palette to toggle source mode on")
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

func TestFindReplaceEdgesPickerSwitchAndPlaintextInspector(t *testing.T) {
	// 1. H11.3：零宽正则、Unicode 全词正则、完整上下文捕获组展开。
	if ms, errStr := ui.ComputeFindMatches("bab", "a*", false, false, true); errStr != "" || len(ms) != 1 || ms[0].Start != 1 || ms[0].End != 2 {
		t.Fatalf("zero-width regex ComputeFindMatches = (%+v, %q), want single match [1,2)", ms, errStr)
	}
	zhSrc := "关于 知识库 架构与知识库管理"
	if ms, errStr := ui.ComputeFindMatches(zhSrc, "知识.", false, true, true); errStr != "" || len(ms) != 1 || zhSrc[ms[0].Start:ms[0].End] != "知识库" {
		t.Fatalf("Unicode wholeWord regex = (%+v, %q), want only 知识库", ms, errStr)
	}
	capSrc := "foo bar\nfoo baz"
	capMatches, _ := ui.ComputeFindMatches(capSrc, `(?m)^(foo)`, true, false, true)
	capChanges := ui.BuildReplaceChanges(capSrc, capMatches, `(?m)^(foo)`, "[$1]", true, false, true)
	if len(capChanges) != 2 || capChanges[0].Insert != "[foo]" || capChanges[1].Insert != "[foo]" {
		t.Fatalf("anchored regex capture replace = %+v", capChanges)
	}

	// 2. 第 8 项性能回归：1 MiB ASCII 默认大小写不敏感查找保持单趟 O(N)，绝不退化到秒级。
	bigASCII := strings.Repeat("b", (1<<20)-1) + "A"
	t0 := time.Now()
	if ms, errStr := ui.ComputeFindMatches(bigASCII, "a", false, false, false); errStr != "" || len(ms) != 1 || ms[0].Start != (1<<20)-1 {
		t.Fatalf("1 MiB fold search = (%+v, %q)", ms, errStr)
	}
	if ms, errStr := ui.ComputeFindMatches(strings.Repeat("a", 1<<20), "a", false, false, false); errStr != "" || len(ms) != 5000 {
		t.Fatalf("1 MiB repeated fold search = (%d, %q), want 5000", len(ms), errStr)
	}
	if elapsed := time.Since(t0); elapsed > 500*time.Millisecond {
		t.Fatalf("1 MiB case-insensitive search regressed: took %v", elapsed)
	}

	// 3. 单次替换 "foo" -> "foo_v2" 前进；第 6 项 >5000 处全部替换；第 7 项全文跳转不误落前段；纯文本隐藏大纲；检索卡片热切。
	manyMD := strings.Repeat("xx ", 5001)
	jumpMD := "apple\n\napple orange\n"
	ctrl, proj, host, tt, _ := setupIndexedShellTester(t, 1280, 760, map[string]string{
		"notes/doc.md":    "# 标题\n\nfoo one and foo two\n",
		"notes/plain.txt": "纯文本内容 foo\n",
		"notes/many.md":   manyMD,
		"notes/jump.md":   jumpMD,
	})

	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/doc.md"})
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/doc.md" && ap != nil && ap.DocReady.Peek()
	})
	proj.OpenFindInActivePane(true)
	pp := proj.ActivePane()
	pp.FindQuery.Set("foo")
	pp.FindReplaceText.Set("foo_v2")
	tt.Frame()
	proj.ReplaceInPane(pp, false)
	tt.Frame()
	if cur := pp.FindCurrentIdx.Peek(); cur != 1 {
		t.Fatalf("single replace foo -> foo_v2 FindCurrentIdx = %d, want 1 (advance past replacement)", cur)
	}
	proj.ReplaceInPane(pp, false)
	tt.Frame()
	if got := ctrl.Session("notes/doc.md").Buf.String(); strings.Count(got, "foo_v2") != 2 {
		t.Fatalf("second single replace should advance to second foo, buf=%q", got)
	}

	// 第 6 项：5,001 处匹配「全部替换」必须全部替换完成（不受 5,000 条高亮上限截断）且支持单步撤销。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/many.md"})
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/many.md" && ap != nil && ap.DocReady.Peek()
	})
	proj.OpenFindInActivePane(true)
	pp = proj.ActivePane()
	pp.FindQuery.Set("xx")
	pp.FindReplaceText.Set("yy")
	tt.Frame()
	if got := len(pp.FindMatches.Peek()); got != 5000 {
		t.Fatalf("highlight cap expected 5000, got %d", got)
	}
	proj.ReplaceInPane(pp, true)
	tt.Frame()
	manySess := ctrl.Session("notes/many.md")
	if got := manySess.Buf.String(); strings.Contains(got, "xx") || strings.Count(got, "yy") != 5001 {
		t.Fatalf("ReplaceAll truncated at highlight cap: remaining xx=%d yy=%d", strings.Count(got, "xx"), strings.Count(got, "yy"))
	}
	ctrl.Dispatch(app.UndoDocCmd{DocPath: "notes/many.md"})
	tt.Frame()
	if manySess.Buf.String() != manyMD {
		t.Fatal("single undo did not restore all 5001 replaced matches")
	}

	// 第 7 项：全文检索 "apple orange" 跳转必须落在第二段（偏移 7），绝不误落第一段（偏移 0）。
	tt.Key(myui.Cmd|myui.Shift, myui.KeyF)
	proj.PickerQuery.Set("apple orange")
	tt.Frame()
	tt.Key(0, myui.KeyEnter)
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/jump.md" && ap != nil && ap.DocReady.Peek()
	})
	tt.Frame()
	wantJumpOff := strings.Index(jumpMD, "apple orange")
	if got := proj.ActivePane().CursorByte.Peek(); got != wantJumpOff {
		t.Fatalf("global search jump landed on wrong paragraph: cursor=%d, want %d", got, wantJumpOff)
	}

	// M6：检索卡片展开时支持 ⇧⌘P 直接切模式，且 QuickOpen 键入 '>' 展示命令空态。
	tt.Key(myui.Cmd, myui.KeyP)
	proj.PickerQuery.Set(">不可能存在的命令xyz")
	tt.Frame()
	if !tt.HasText("未找到匹配的命令") {
		t.Fatalf("expected command empty state for '>' prefix, texts=%q", tt.Texts())
	}
	tt.Key(myui.Cmd|myui.Shift, myui.KeyF)
	tt.Frame()
	if !proj.PickerOpen.Peek() || proj.PickerMode.Peek() != ui.PickerModeSearch {
		t.Fatalf("expected live mode switch to Search while picker open, open=%v mode=%v", proj.PickerOpen.Peek(), proj.PickerMode.Peek())
	}
	tt.Key(0, myui.KeyEscape)
	tt.Frame()

	// M7：纯文本文件打开时检视抽屉自动隐藏「大纲」标签并展示「信息」，切回 Markdown 自动还原「大纲」。
	ctrl.Dispatch(app.ToggleInspectorCmd{})
	tt.Advance(250 * time.Millisecond)
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/plain.txt"})
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/plain.txt" && ap != nil && ap.DocReady.Peek()
	})
	tt.Frame()
	if _, hasOutline := tt.Find("大纲"); hasOutline {
		t.Fatal("outline tab should be hidden for plain text files")
	}
	if !tt.HasText("notes/plain.txt") {
		t.Fatalf("expected inspector to fall back to info view for plaintext, texts=%q", tt.Texts())
	}
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/doc.md"})
	host.drain(t, tt, func() bool { return ctrl.ActiveDocPath() == "notes/doc.md" })
	tt.Frame()
	if _, hasOutline := tt.Find("大纲"); !hasOutline {
		t.Fatal("outline tab should automatically restore when switching back to markdown")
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
