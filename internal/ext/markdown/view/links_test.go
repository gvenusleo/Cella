package view_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cella/internal/app"
	"cella/internal/ext/markdown"
	mdview "cella/internal/ext/markdown/view"
	"cella/internal/ui"
	myui "github.com/egoist/mygo/ui"
)

func setupMultiDocMarkdownTester(t *testing.T, files map[string]string, openPath string) (*app.Controller, *ui.Projection, *testerHost, *myui.Tester, string, myui.Rect) {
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
	tt := myui.NewTester(ui.NewShell(proj), 1160, 760)
	t.Cleanup(func() {
		ctrl.RequestQuit(true)
		ctrl.WaitBackground()
	})

	host.drain(t, tt, func() bool {
		return len(ctrl.Tree()) > 0 && ctrl.Index() != nil && ctrl.Index().DiskReady()
	})
	ctrl.Dispatch(app.OpenDocCmd{DocPath: openPath})
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.Session(openPath) != nil && ap != nil && ap.DocReady.Peek()
	})
	tt.Frame()

	edBox, ok := tt.Find("Markdown 编辑器")
	if !ok {
		t.Fatal("Markdown 编辑器 canvas not found")
	}
	return ctrl, proj, host, tt, dir, edBox
}

func TestMarkdownWikiAutocompleteLinkJumpCreateAndSelectiveResolveGen(t *testing.T) {
	targetMD := "# 目标主页\n\n## 二级锚点\n\n正文详情。\n"
	hubMD := "# 汇总页\n\n引用 [[target#二级锚点]]，未建档 [[新建想法]]，断链 [缺失文件](missing-file.md)。\n\n补全草稿："

	ctrl, proj, host, tt, dir, edBox := setupMultiDocMarkdownTester(t, map[string]string{
		"notes/target.md": targetMD,
		"notes/hub.md":    hubMD,
	}, "notes/hub.md")

	sess := ctrl.Session("notes/hub.md")
	colX := edBox.X + max(float32(32), (edBox.W-720)/2)
	tt.ClickAt(myui.Point{X: colX + 80, Y: edBox.Y + 60})
	tt.Frame()

	client := tt.TextInputState().Client
	setter, _ := client.(myui.TextInputSelectionSetter)
	if client == nil || setter == nil {
		t.Fatal("expected active Markdown TextInputClient")
	}

	// 1. 普通正文编辑后等待防抖索引落地，不得递增 ResolveGen（避免误伤全库链接块排版缓存）。
	resGenBeforeProse := ctrl.IndexResolveGen()
	contentGenBeforeProse := ctrl.IndexContentGen()
	endU16 := myui.UTF16Len(sess.Buf.String())
	setter.SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
	tt.Frame()
	tt.Type("普通编辑 ")
	host.drain(t, tt, func() bool { return ctrl.IndexContentGen() > contentGenBeforeProse })
	if got := ctrl.IndexResolveGen(); got != resGenBeforeProse {
		t.Fatalf("ordinary prose edit bumped ResolveGen: before=%d after=%d", resGenBeforeProse, got)
	}

	// 2. 输入 `[[` 弹出双链补全建议，模糊过滤 `tar` 后按 Enter 补全并闭合 `]]`。
	tt.Type("[[tar")
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); !ok {
		t.Fatalf("expected wiki suggest popup after typing [[tar, buf=%q", sess.Buf.String())
	}
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if !strings.HasSuffix(sess.Buf.String(), "[[target]]") {
		t.Fatalf("expected [[target]] completion, buf=%q", sess.Buf.String())
	}
	if _, ok := tt.Find("双链补全建议"); ok {
		t.Fatal("expected wiki suggest popup closed after Enter")
	}

	// 3. 输入 `[[target#` 切换至标题锚点补全，按 Enter 补全标题。
	tt.Type(" [[target#二级")
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); !ok {
		t.Fatal("expected heading anchor suggest popup after [[target#二级")
	}
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if !strings.HasSuffix(sess.Buf.String(), "[[target#二级锚点]]") {
		t.Fatalf("expected heading anchor completion, buf=%q", sess.Buf.String())
	}

	// 4. IME 组字期间自动让位：触发 `[[` 后进入 SetMarkedText，补全浮层必须自动收起。
	tt.Type(" [[")
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); !ok {
		t.Fatal("expected wiki suggest popup after [[")
	}
	client.SetMarkedText(nil, "pinyin", myui.TextInputRange{Start: 6, End: 6})
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); ok {
		t.Fatal("wiki suggest popup must hide during IME composing")
	}
	client.UnmarkText()
	tt.Frame()

	// 5. ⌘↩ 在损坏的普通本地链接 `[缺失文件](missing-file.md)` 上绝不自动创建文件。
	brokenOff := strings.Index(sess.Buf.String(), "缺失文件")
	brokenU16 := sess.Buf.ByteToUTF16(brokenOff + 2)
	setter.SetTextSelection(myui.TextInputRange{Start: brokenU16, End: brokenU16})
	tt.Frame()
	tt.Key(myui.Cmd, myui.KeyEnter)
	host.flush(tt)
	if _, err := os.Stat(filepath.Join(dir, "notes", "missing-file.md")); !os.IsNotExist(err) {
		t.Fatalf("broken local file link must not auto-create file, stat err=%v", err)
	}

	// 6. ⌘↩ 在 `[[target#二级锚点]]` 上跳转到 notes/target.md 并定位到 `## 二级锚点`。
	linkOff := strings.Index(sess.Buf.String(), "[[target#二级锚点]]")
	linkU16 := sess.Buf.ByteToUTF16(linkOff + 4)
	setter.SetTextSelection(myui.TextInputRange{Start: linkU16, End: linkU16})
	tt.Frame()
	tt.Key(myui.Cmd, myui.KeyEnter)
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.ActiveDocPath() == "notes/target.md" && ap != nil && ap.DocReady.Peek()
	})
	tt.Frame()
	wantAnchorOff := strings.Index(targetMD, "## 二级锚点")
	if got := proj.ActivePane().CursorByte.Peek(); got != wantAnchorOff {
		t.Fatalf("Cmd+Enter wiki heading jump cursor = %d, want %d", got, wantAnchorOff)
	}

	// 7. 切回 notes/hub.md，⌘↩ 在未解析双链 `[[新建想法]]` 上独占创建 `notes/新建想法.md`，并递增 ResolveGen。
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "notes/hub.md"})
	host.drain(t, tt, func() bool { return ctrl.ActiveDocPath() == "notes/hub.md" })
	tt.Frame()
	tt.ClickAt(myui.Point{X: colX + 80, Y: edBox.Y + 60})
	tt.Frame()
	client = tt.TextInputState().Client
	setter, _ = client.(myui.TextInputSelectionSetter)
	resGenBeforeCreate := ctrl.IndexResolveGen()
	unresOff := strings.Index(sess.Buf.String(), "[[新建想法]]")
	unresU16 := sess.Buf.ByteToUTF16(unresOff + 3)
	setter.SetTextSelection(myui.TextInputRange{Start: unresU16, End: unresU16})
	tt.Frame()
	tt.Key(myui.Cmd, myui.KeyEnter)
	host.drain(t, tt, func() bool {
		return ctrl.ActiveDocPath() == "notes/新建想法.md" && ctrl.IndexResolveGen() > resGenBeforeCreate
	})
	if _, err := os.Stat(filepath.Join(dir, "notes", "新建想法.md")); err != nil {
		t.Fatalf("expected unresolved wiki link to create notes/新建想法.md: %v", err)
	}
	if res, ok := ctrl.Index().ResolveWikiTarget("notes/hub.md", "新建想法"); !ok || res != "notes/新建想法.md" {
		t.Fatalf("expected newly created wiki target to resolve immediately, got (%q, %v)", res, ok)
	}

	assertNoMyGoViolations(t, tt)
}

func TestMarkdownWikiSuggestContextGuardsAliasReplaceAndFindSeq(t *testing.T) {
	docMD := "# 文档\n\n`[[` 行内代码\n\n```go\n// [[\n```\n\n已有别名 [[tar|显示名]] 尾部\n\nalpha 与 beta\n"
	ctrl, proj, host, tt, _, edBox := setupMultiDocMarkdownTester(t, map[string]string{
		"notes/target.md": "# Target\n",
		"notes/doc.md":    docMD,
	}, "notes/doc.md")

	sess := ctrl.Session("notes/doc.md")
	colX := edBox.X + max(float32(32), (edBox.W-720)/2)
	tt.ClickAt(myui.Point{X: colX + 40, Y: edBox.Y + 40})
	tt.Frame()
	client := tt.TextInputState().Client
	setter, _ := client.(myui.TextInputSelectionSetter)

	// 1. H10：行内代码与围栏代码块中的 `[[` 绝不弹出双链补全。
	inlineOff := strings.Index(docMD, "`[[`") + 3
	u16Inline := sess.Buf.ByteToUTF16(inlineOff)
	setter.SetTextSelection(myui.TextInputRange{Start: u16Inline, End: u16Inline})
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); ok {
		t.Fatal("wiki suggest must not open inside inline code backticks")
	}

	codeOff := strings.Index(docMD, "// [[") + 5
	u16Code := sess.Buf.ByteToUTF16(codeOff)
	setter.SetTextSelection(myui.TextInputRange{Start: u16Code, End: u16Code})
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); ok {
		t.Fatal("wiki suggest must not open inside fenced code block")
	}

	// 2. H10：在已闭合带别名的 `[[tar|显示名]]` 目标段内确认补全，只替换目标不生成重复 `]]`。
	aliasOff := strings.Index(docMD, "[[tar|显示名]]") + len("[[tar")
	u16Alias := sess.Buf.ByteToUTF16(aliasOff)
	setter.SetTextSelection(myui.TextInputRange{Start: u16Alias, End: u16Alias})
	tt.Frame()
	if _, ok := tt.Find("双链补全建议"); !ok {
		t.Fatal("expected wiki suggest popup inside [[tar|显示名]]")
	}
	tt.Key(0, myui.KeyEnter)
	tt.Frame()
	if !strings.Contains(sess.Buf.String(), "[[target|显示名]]") || strings.Contains(sess.Buf.String(), "]]|") {
		t.Fatalf("wiki completion corrupted aliased link: %q", sess.Buf.String())
	}

	// 3. H3：查找词从 "alpha" 切换为同样仅 1 处命中的 "beta"，FindMatchesSeq 必须递增驱动重绘。
	proj.OpenFindInActivePane(false)
	pp := proj.ActivePane()
	pp.FindQuery.Set("alpha")
	tt.Frame()
	seq1 := pp.FindMatchesSeq.Peek()
	if len(pp.FindMatches.Peek()) != 1 {
		t.Fatalf("expected 1 match for alpha, got %d", len(pp.FindMatches.Peek()))
	}
	pp.FindQuery.Set("beta")
	tt.Frame()
	if seq2 := pp.FindMatchesSeq.Peek(); seq2 <= seq1 {
		t.Fatalf("FindMatchesSeq did not advance on equal-count query change: %d -> %d", seq1, seq2)
	}
	host.flush(tt)
	assertNoMyGoViolations(t, tt)
}
