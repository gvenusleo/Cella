package view_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cella/internal/app"
	"cella/internal/core/text"
	"cella/internal/core/workspace"
	"cella/internal/ext/markdown"
	mdview "cella/internal/ext/markdown/view"
	"cella/internal/ui"
	"github.com/egoist/mygo/transfer"
	myui "github.com/egoist/mygo/ui"
)

type testerHost struct {
	posts      chan func()
	mu         sync.Mutex
	onWatch    func([]app.WatchChange, bool)
	closeReady bool
}

func newTesterHost() *testerHost {
	return &testerHost{posts: make(chan func(), 128)}
}

func (h *testerHost) Post(fn func())           { h.posts <- fn }
func (h *testerHost) TrashItem(p string) error { return os.RemoveAll(p) }
func (h *testerHost) RevealItem(string) error  { return nil }
func (h *testerHost) OnCloseReady(bool) {
	h.mu.Lock()
	h.closeReady = true
	h.mu.Unlock()
}
func (h *testerHost) OnToast(string) {}
func (h *testerHost) WatchVault(ctx context.Context, _ string, onBatch func([]app.WatchChange, bool)) error {
	h.mu.Lock()
	h.onWatch = onBatch
	h.mu.Unlock()
	<-ctx.Done()
	return nil
}

func (h *testerHost) emitWatch(docPath string) {
	h.mu.Lock()
	fn := h.onWatch
	h.mu.Unlock()
	if fn != nil {
		fn([]app.WatchChange{{Path: docPath}}, false)
	}
}

func (h *testerHost) isCloseReady() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closeReady
}

func (h *testerHost) flush(tt *myui.Tester) {
	for {
		select {
		case fn := <-h.posts:
			fn()
			tt.Frame()
		default:
			tt.Frame()
			return
		}
	}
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

func setupMarkdownEditorTester(t *testing.T, initialMD string) (*app.Controller, *ui.Projection, *testerHost, *myui.Tester, myui.Rect) {
	t.Helper()
	dir := t.TempDir()
	notePath := filepath.Join(dir, "doc.md")
	if err := os.WriteFile(notePath, []byte(initialMD), 0o644); err != nil {
		t.Fatal(err)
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
	tt := myui.NewTester(ui.NewShell(proj), 1100, 760)
	t.Cleanup(func() {
		ctrl.RequestQuit(true)
	})

	host.drain(t, tt, func() bool { return len(ctrl.Tree()) > 0 })
	ctrl.Dispatch(app.OpenDocCmd{DocPath: "doc.md"})
	host.drain(t, tt, func() bool {
		ap := proj.ActivePane()
		return ctrl.Session("doc.md") != nil && ap != nil && ap.DocReady.Peek()
	})
	tt.Frame()

	edBox, ok := tt.Find("Markdown 编辑器")
	if !ok {
		t.Fatal("Markdown 编辑器 canvas not found")
	}
	return ctrl, proj, host, tt, edBox
}

func assertNoMyGoViolations(t *testing.T, tt *myui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", ow)
	}
}

func TestMarkdownEditorBasicEditSelectionCommandsAndCheckbox(t *testing.T) {
	initial := "- [ ] 待办任务\n\n# 标题一\n\n测试 **粗体** 与 [链接](https://example.com)\n"
	ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, initial)
	sess := ctrl.Session("doc.md")

	// 0. 休眠态下直接点击首行任务复选框：应直接改写为 [x] 且可撤销，验证复选框命中热区生效。
	//    首块位于阅读列左缘 colX = (edBox.W - 720)/2，Winc 复选框位于 contentX - 14 - 7.2 = colX + 10.8。
	colX := edBox.X + max(float32(32), (edBox.W-720)/2)
	tt.ClickAt(myui.Point{X: colX + 17, Y: edBox.Y + 28 + 14})
	if !strings.HasPrefix(sess.Buf.String(), "- [x] 待办任务") {
		t.Fatalf("clicking task checkbox did not toggle [ ] -> [x], buf = %q", sess.Buf.String())
	}
	// 撤销复选框切换恢复原稿，继续验证其余编辑命令。
	ctrl.Dispatch(app.UndoDocCmd{DocPath: "doc.md"})
	tt.Frame()
	if sess.Buf.String() != initial {
		t.Fatalf("undo after checkbox toggle = %q, want %q", sess.Buf.String(), initial)
	}

	// 1. 点击画布激活编辑器，验证 TextInputClient 已注册并响应全选/复制/粘贴/撤销/重做命令。
	tt.ClickAt(myui.Point{X: colX + 80, Y: edBox.Y + 110})
	client := tt.TextInputState().Client
	if client == nil {
		t.Fatal("expected focused Markdown editor to register TextInputClient")
	}

	// 全选并复制，验证 Command("selectAll") 与 Command("copy")。
	if !tt.Command("selectAll") {
		t.Fatal("Command(selectAll) returned false")
	}
	if !tt.Command("copy") {
		t.Fatal("Command(copy) returned false")
	}
	if tt.Clipboard() != initial {
		t.Fatalf("copied clipboard = %q, want %q", tt.Clipboard(), initial)
	}

	// 定位到文档末尾并输入字符，验证细粒度写入共享 Buffer 且可经 Command("undo") / Command("redo") 还原。
	endU16 := myui.UTF16Len(initial)
	if setter, ok := client.(myui.TextInputSelectionSetter); ok {
		setter.SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
		tt.Frame()
	}
	tt.Type("新增尾巴")
	if got := sess.Buf.String(); !strings.HasSuffix(got, "新增尾巴") {
		t.Fatalf("after Type, buf = %q", got)
	}
	// 选区替换粘贴含 CRLF 的多行剪贴板后继续输入：光标必须按归一化后 LF 长度精准落位（回归 N07）。
	tailStart := sess.Buf.ByteToUTF16(strings.LastIndex(sess.Buf.String(), "新增尾巴"))
	tailEnd := myui.UTF16Len(sess.Buf.String())
	if setter, ok := client.(myui.TextInputSelectionSetter); ok {
		setter.SetTextSelection(myui.TextInputRange{Start: tailStart, End: tailEnd})
		tt.Frame()
	}
	tt.SetClipboard("x\r\ny")
	if !tt.Command("paste") {
		t.Fatal("Command(paste) failed for CRLF clipboard")
	}
	tt.Type("!")
	if got := sess.Buf.String(); !strings.HasSuffix(got, "x\ny!") {
		t.Fatalf("CRLF paste shifted caret: buf = %q, want suffix %q", got, "x\ny!")
	}
	// 撤销 ! 与粘贴，恢复到 "新增尾巴" 以继续验证后续撤销断言。
	if !tt.Command("undo") || !tt.Command("undo") {
		t.Fatal("undo after CRLF paste failed")
	}
	if !tt.Command("undo") {
		t.Fatal("Command(undo) returned false")
	}
	if got := sess.Buf.String(); got != initial {
		t.Fatalf("after undo, buf = %q, want %q", got, initial)
	}
	if !tt.Command("redo") {
		t.Fatal("Command(redo) returned false")
	}
	if got := sess.Buf.String(); !strings.HasSuffix(got, "新增尾巴") {
		t.Fatalf("after redo, buf = %q", got)
	}

	// 选区覆盖 [链接](https://example.com) 的全部可见文字「链接」后退格，验证 Winc 自动清除隐藏外壳。
	linkLabelStart := strings.Index(sess.Buf.String(), "链接")
	linkLabelEnd := linkLabelStart + len("链接")
	u16S := sess.Buf.ByteToUTF16(linkLabelStart)
	u16E := sess.Buf.ByteToUTF16(linkLabelEnd)
	if setter, ok := client.(myui.TextInputSelectionSetter); ok {
		setter.SetTextSelection(myui.TextInputRange{Start: u16S, End: u16E})
		tt.Frame()
	}
	tt.Key(0, myui.KeyBackspace)
	if strings.Contains(sess.Buf.String(), "https://example.com") {
		t.Fatalf("deleting visible link text left hidden shell behind: %q", sess.Buf.String())
	}

	assertNoMyGoViolations(t, tt)
}

func TestMarkdownEditorIMELogicalDocEscRollbackAndGTKCoalesce(t *testing.T) {
	initial := "你好世界😀！"
	ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, initial)
	sess := ctrl.Session("doc.md")

	tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
	client := tt.TextInputState().Client
	if client == nil {
		t.Fatal("TextInputClient is nil after click")
	}

	// 1. 选中「世界」(UTF-16: 2..4)，开始组字「zhong」：
	//    验证逻辑文档不含被替换的原选区、End: math.MaxInt 钳制安全、Buffer 未落盘中间串且自动保存已暂停。
	if setter, ok := client.(myui.TextInputSelectionSetter); ok {
		setter.SetTextSelection(myui.TextInputRange{Start: 2, End: 4})
		tt.Frame()
	}
	client.SetMarkedText(nil, "zhong", myui.TextInputRange{Start: 5, End: 5})
	tt.Frame()

	if !sess.Composing {
		t.Fatal("expected sess.Composing == true during IME composition")
	}
	if sess.Buf.String() != initial {
		t.Fatalf("Buffer mutated during preedit: got %q, want %q", sess.Buf.String(), initial)
	}
	gotLogical, gotRange := client.TextForRange(myui.TextInputRange{Start: 0, End: math.MaxInt})
	if gotLogical != "你好zhong😀！" {
		t.Fatalf("logical doc during replace-selection preedit = %q (range=%+v), want %q", gotLogical, gotRange, "你好zhong😀！")
	}
	if _, _, ok := client.BoundsForRange(myui.TextInputRange{Start: 2, End: 7}); !ok {
		t.Fatal("expected BoundsForRange for visible preedit to return ok=true")
	}
	// 回归 N08：查询组字之后的逻辑 UTF-16 范围（"😀！" 位于 [7,10)）必须返回单调非反向逻辑区间。
	if _, actual, ok := client.BoundsForRange(myui.TextInputRange{Start: 7, End: 10}); !ok || actual.Start > actual.End || actual.Start != 7 || actual.End != 10 {
		t.Fatalf("BoundsForRange after preedit = %+v (ok=%v), want [7,10)", actual, ok)
	}
	// 回归 N01：组字期间系统级 cut/copy 必须被拒收，绝不破坏原 Buffer 导致后续上屏误删相邻正文。
	if tt.Command("cut") {
		t.Fatal("Command(cut) should be disabled while IME composition is active")
	}
	if sess.Buf.String() != initial {
		t.Fatalf("cut during preedit mutated Buffer: got %q, want %q", sess.Buf.String(), initial)
	}

	// 2. Esc 取消组字（SetMarkedText(nil, "", {0,0})）：原样恢复「世界」与选区，且撤销栈为零。
	client.SetMarkedText(nil, "", myui.TextInputRange{})
	tt.Frame()
	if sess.Composing {
		t.Fatal("expected sess.Composing == false after Esc cancel")
	}
	if sess.Buf.String() != initial {
		t.Fatalf("after Esc cancel, buf = %q, want %q", sess.Buf.String(), initial)
	}
	if sess.History.CanUndo() {
		t.Fatal("Esc cancel should not leave any undo history entry")
	}
	if sel := client.Selection(); sel.Range.Start != 2 || sel.Range.End != 4 {
		t.Fatalf("selection after Esc cancel = %+v, want [2,4)", sel)
	}

	// 3. 模拟 GTK / Windows IMM32 提交序列：先 UnmarkText() 再 ReplaceText(&oldMarkedRange, "中文")，
	//    验证整体合并为单个 core/text.Transaction 撤销单元！
	client.SetMarkedText(nil, "zhongwen", myui.TextInputRange{Start: 8, End: 8})
	tt.Frame()
	marked, ok := client.MarkedRange()
	if !ok || marked.Start != 2 || marked.End != 10 {
		t.Fatalf("MarkedRange = %+v, ok=%v, want [2,10)", marked, ok)
	}
	client.UnmarkText()
	tt.Frame()
	client.ReplaceText(&marked, "中文")
	tt.Frame()

	if got := sess.Buf.String(); got != "你好中文😀！" {
		t.Fatalf("after GTK/IMM32 commit, buf = %q, want %q", got, "你好中文😀！")
	}
	if sess.Composing {
		t.Fatal("expected sess.Composing == false after commit")
	}
	// 单次撤销必须直接回到原始「你好世界😀！」，绝不暴露中间的「zhongwen」！
	if !tt.Command("undo") {
		t.Fatal("Command(undo) failed after GTK/IMM32 commit")
	}
	if got := sess.Buf.String(); got != initial {
		t.Fatalf("single undo after GTK/IMM32 commit = %q, want %q", got, initial)
	}

	// 4. 显式非空 replaceRange 命中 Emoji 代理对中间（UTF-16 偏移 5 位于 😀 4..6 中间）：安全对齐不损坏 UTF-8。
	r := myui.TextInputRange{Start: 4, End: 6}
	client.ReplaceText(&r, "🎉")
	tt.Frame()
	if got := sess.Buf.String(); got != "你好世界🎉！" {
		t.Fatalf("explicit replaceRange over emoji = %q, want %q", got, "你好世界🎉！")
	}

	// 5. 组字中显式局部替换（含 Emoji 前缀）必须累加 keepBefore 的 UTF-16 偏移（回归 R04），
	//    且 UnmarkText 后独立键入普通字符必须追加而非覆盖上一段已提交正文（回归 R01）。
	endU16 := myui.UTF16Len(sess.Buf.String())
	if setter, ok := client.(myui.TextInputSelectionSetter); ok {
		setter.SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
		tt.Frame()
	}
	client.SetMarkedText(nil, "😀abc", myui.TextInputRange{Start: 5, End: 5})
	tt.Frame()
	// 替换组字中的 'b'（😀=2 UTF-16 + 'a'=1 -> 偏移 endU16+3..endU16+4）为 "X"，组字内光标在 X 后（1）。
	repB := myui.TextInputRange{Start: endU16 + 3, End: endU16 + 4}
	client.SetMarkedText(&repB, "X", myui.TextInputRange{Start: 1, End: 1})
	tt.Frame()
	if sel := client.Selection(); sel.Range.Start != endU16+4 || sel.Range.End != endU16+4 {
		t.Fatalf("IME selection after local replace with emoji = %+v, want %d (😀aX|c)", sel.Range, endU16+4)
	}
	// UnmarkText 按原样落盘 "😀aXc"，随后独立输入 "!" 必须追加得到 "😀aXc!"，绝不覆盖。
	client.UnmarkText()
	tt.Frame()
	client.ReplaceText(nil, "!")
	tt.Frame()
	if got := sess.Buf.String(); !strings.HasSuffix(got, "😀aXc!") {
		t.Fatalf("independent ReplaceText(nil, \"!\") after UnmarkText = %q, want suffix %q", got, "😀aXc!")
	}

	assertNoMyGoViolations(t, tt)
}

func TestMarkdownEditorSourceModeToggleSharesBufferAndHistory(t *testing.T) {
	initial := "# 标题\n\n正文 **加粗**"
	ctrl, proj, _, tt, edBox := setupMarkdownEditorTester(t, initial)
	sess := ctrl.Session("doc.md")

	// 在所见即所得模式激活并追加内容。
	tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
	client := tt.TextInputState().Client
	endU16 := myui.UTF16Len(initial)
	if setter, ok := client.(myui.TextInputSelectionSetter); ok {
		setter.SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
		tt.Frame()
	}
	tt.Type("A")
	afterWYSIWYG := sess.Buf.String()
	if !strings.HasSuffix(afterWYSIWYG, "A") {
		t.Fatalf("after WYSIWYG type = %q", afterWYSIWYG)
	}

	// ⌘/ 切换到纯源码模式，继续输入并验证与所见即所得共享同一 Buffer 与撤销栈。
	tt.Key(myui.Cmd, myui.KeySlash)
	if !proj.ActivePane().SourceMode.Peek() {
		t.Fatal("expected Cmd+/ to enter SourceMode")
	}
	tt.Type("B")
	if got := sess.Buf.String(); !strings.HasSuffix(got, "AB") {
		t.Fatalf("after SourceMode type = %q", got)
	}

	// 在源码模式下连续撤销两步，跨模式依次撤销源码编辑与所见即所得编辑。
	// （单字符连续输入可能归并，先用换行断开合并再验证两步跨模式撤销亦可，此处验证能完整还原至初始正文。）
	for sess.History.CanUndo() {
		tt.Command("undo")
	}
	if got := sess.Buf.String(); got != initial {
		t.Fatalf("undo across Source/WYSIWYG modes = %q, want %q", got, initial)
	}

	// ⌘/ 切回所见即所得模式。
	tt.Key(myui.Cmd, myui.KeySlash)
	if proj.ActivePane().SourceMode.Peek() {
		t.Fatal("expected second Cmd+/ to exit SourceMode")
	}

	assertNoMyGoViolations(t, tt)
}

func TestMarkdownEditorLiveWritingFromBlankDocument(t *testing.T) {
	ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, "")
	sess := ctrl.Session("doc.md")

	// 逐字符模拟真实键盘敲击（tt.Type 整串等价于 IME 整词上屏）。
	typeKeys := func(s string) {
		for _, r := range s {
			tt.Type(string(r))
		}
	}

	// 1. 休眠态按 ↓ / PageDown 只滚动不激活编辑光标，点击空白画布激活编辑。
	tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})

	// 2. 键入 `# 标题` + 回车 -> 自动开启新段落 `\n\n`；再键入两段正文用单次回车自然分段。
	typeKeys("# 标题")
	tt.Key(0, myui.KeyEnter)
	typeKeys("第一段")
	tt.Key(0, myui.KeyEnter)
	typeKeys("第二段")
	if got := sess.Buf.String(); got != "# 标题\n\n第一段\n\n第二段" {
		t.Fatalf("after heading + two paragraphs = %q", got)
	}

	// 3. 回车后键入 `- 第一项` + 回车 + Tab：先核验空子项光标坐标（必须停在第 2 行且右移一层缩进，
	//    绝不误落至左边界第 3 行），再输入 `子项` 并三次回车逐层退出列表。
	tt.Key(0, myui.KeyEnter)
	typeKeys("- 第一项")
	tt.Key(0, myui.KeyEnter)
	client := tt.TextInputState().Client
	if client == nil {
		t.Fatal("TextInputClient is nil during live writing")
	}
	enterCaret := client.Selection().Range
	enterRect, _, ok := client.BoundsForRange(enterCaret)
	if !ok {
		t.Fatal("BoundsForRange failed on empty list item after Enter")
	}
	tt.Key(0, myui.KeyTab)
	tabCaret := client.Selection().Range
	tabRect, _, ok := client.BoundsForRange(tabCaret)
	if !ok {
		t.Fatal("BoundsForRange failed on empty nested list item after Tab")
	}
	if math.Abs(float64(tabRect.Y-enterRect.Y)) > 2 {
		t.Fatalf("caret Y jumped to another line after Tab: enterY=%.1f, tabY=%.1f", enterRect.Y, tabRect.Y)
	}
	if tabRect.X <= enterRect.X+16 {
		t.Fatalf("caret X did not indent right after Tab: enterX=%.1f, tabX=%.1f", enterRect.X, tabRect.X)
	}
	typeKeys("子项")
	tt.Key(0, myui.KeyEnter)
	tt.Key(0, myui.KeyEnter) // 退回外层 `- `
	tt.Key(0, myui.KeyEnter) // 退出列表另起空段
	wantList := "# 标题\n\n第一段\n\n第二段\n\n- 第一项\n  - 子项\n\n"
	if got := sess.Buf.String(); got != wantList {
		t.Fatalf("after list flow = %q, want %q", got, wantList)
	}

	// 4. 空格简写 `[] ` 转待办任务，⌘↩ 勾选完成。
	typeKeys("[] 待办")
	if !strings.HasSuffix(sess.Buf.String(), "- [ ] 待办") {
		t.Fatalf("task shorthand failed: %q", sess.Buf.String())
	}
	tt.Key(myui.Cmd, myui.KeyEnter)
	if !strings.HasSuffix(sess.Buf.String(), "- [x] 待办") {
		t.Fatalf("Cmd+Enter task toggle failed: %q", sess.Buf.String())
	}

	// 5. 退出任务列表，键入 3 个反引号即时自动闭合围栏并输入语言名，回车进入代码体，⌘↩ 跳出代码块。
	tt.Key(0, myui.KeyEnter)
	tt.Key(0, myui.KeyEnter)
	typeKeys("```go")
	if !strings.HasSuffix(sess.Buf.String(), "```go\n```") {
		t.Fatalf("3rd backtick auto-close failed: %q", sess.Buf.String())
	}
	tt.Key(0, myui.KeyEnter)
	typeKeys("x := 1")
	tt.Key(myui.Cmd, myui.KeyEnter)
	if !strings.HasSuffix(sess.Buf.String(), "```go\nx := 1\n```\n\n") {
		t.Fatalf("code block Enter + Cmd+Enter escape failed: %q", sess.Buf.String())
	}

	// 6. ⌘B 切换粗体并输入文字。
	tt.Key(myui.Cmd, myui.KeyB)
	typeKeys("重点")
	if !strings.HasSuffix(sess.Buf.String(), "**重点**") {
		t.Fatalf("Cmd+B bold wrap failed: %q", sess.Buf.String())
	}

	assertNoMyGoViolations(t, tt)
}

func TestMarkdownEditorTableCompactWidthCellSpacesAndWideHorizontalScroll(t *testing.T) {
	initial := strings.Join([]string{
		"| 项 | 值 |",
		"| --- | ---: |",
		"| A | 1 |",
		"",
		"| 列一标题很长用于触发最小宽度 | 列二标题很长用于触发最小宽度 | 列三标题很长用于触发最小宽度 | 列四标题很长用于触发最小宽度 | 列五标题很长用于触发最小宽度 | 列六标题很长用于触发最小宽度 | 列七标题很长用于触发最小宽度 |",
		"| --- | --- | --- | --- | --- | --- | --- |",
		"| 数据1 | 数据2 | 数据3 | 数据4 | 数据5 | 数据6 | 末尾列 |",
	}, "\n")
	ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, initial)
	sess := ctrl.Session("doc.md")

	colX := edBox.X + max(float32(32), (edBox.W-720)/2)
	tt.ClickAt(myui.Point{X: colX + 20, Y: edBox.Y + 40})
	client := tt.TextInputState().Client
	if client == nil {
		t.Fatal("TextInputClient is nil after clicking table")
	}

	// 1. 窄 2 列表按内容自然宽度紧凑摆放，第 2 列不应被强行拉到 720px 右半段。
	setter, ok := client.(myui.TextInputSelectionSetter)
	if !ok {
		t.Fatal("TextInputClient missing SelectionSetter")
	}
	bCol2 := strings.Index(initial, "| 1 |") + 2
	uCol2 := sess.Buf.ByteToUTF16(bCol2)
	setter.SetTextSelection(myui.TextInputRange{Start: uCol2, End: uCol2})
	tt.Frame()
	rCol2, _, ok := client.BoundsForRange(myui.TextInputRange{Start: uCol2, End: uCol2})
	if !ok {
		t.Fatal("BoundsForRange failed in narrow table col 2")
	}
	if rCol2.X > float64(colX+260) {
		t.Fatalf("narrow 2-col table stretched too wide: col2 X=%.1f, colX=%.1f", rCol2.X, colX)
	}

	// 2. 在单元格内容末尾键入空格，验证 Winc cell_content 使光标可见右移。
	bA := strings.Index(initial, "| A |") + 3 // A 后、边距空格前
	uA := sess.Buf.ByteToUTF16(bA)
	setter.SetTextSelection(myui.TextInputRange{Start: uA, End: uA})
	tt.Frame()
	beforeSpace, _, ok := client.BoundsForRange(myui.TextInputRange{Start: uA, End: uA})
	if !ok {
		t.Fatal("BoundsForRange failed before typing space in cell")
	}
	tt.Type(" ")
	afterSel := client.Selection().Range
	afterSpace, _, ok := client.BoundsForRange(afterSel)
	if !ok {
		t.Fatal("BoundsForRange failed after typing space in cell")
	}
	if afterSpace.X <= beforeSpace.X+1 {
		t.Fatalf("typing space at end of table cell did not advance caret: before=%.1f after=%.1f", beforeSpace.X, afterSpace.X)
	}

	// 3. 超宽 7 列表：落入首列后连续按 Tab 直到末列「末尾列」，验证宽表自动横向滚动使光标保持在视口内。
	curSrc := sess.Buf.String()
	bWideStart := strings.Index(curSrc, "数据1")
	uWide := sess.Buf.ByteToUTF16(bWideStart)
	setter.SetTextSelection(myui.TextInputRange{Start: uWide, End: uWide})
	tt.Frame()
	for range 6 {
		tt.Key(0, myui.KeyTab)
	}
	lastSel := client.Selection().Range
	lastRect, _, ok := client.BoundsForRange(lastSel)
	if !ok {
		t.Fatal("BoundsForRange failed in last column of wide scrollable table")
	}
	if lastRect.X < float64(edBox.X) || lastRect.X > float64(edBox.X+edBox.W-12) {
		t.Fatalf("wide table caret after Tab did not horizontally scroll into viewport: caretX=%.1f, edBox=[%.1f..%.1f]",
			lastRect.X, edBox.X, edBox.X+edBox.W)
	}

	assertNoMyGoViolations(t, tt)
}

func TestMarkdownEditorLifecycleComposingRevealStabilizationAndLargeDoc(t *testing.T) {
	t.Run("external update during IME composition defers without dropping preedit", func(t *testing.T) {
		ctrl, _, host, tt, edBox := setupMarkdownEditorTester(t, "原文")
		sess := ctrl.Session("doc.md")
		diskPath := filepath.Join(ctrl.VaultRoot(), "doc.md")

		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client := tt.TextInputState().Client
		client.SetMarkedText(nil, "pinyin", myui.TextInputRange{Start: 6, End: 6})
		tt.Frame()
		if !sess.Composing {
			t.Fatal("expected sess.Composing == true")
		}

		// 外部改写磁盘文件并触发监听：组字必须毫发无损。
		if err := os.WriteFile(diskPath, []byte("外部新版"), 0o644); err != nil {
			t.Fatal(err)
		}
		host.emitWatch("doc.md")
		// 排空主线程事件队列。
		for range 3 {
			select {
			case fn := <-host.posts:
				fn()
				tt.Frame()
			case <-time.After(100 * time.Millisecond):
			}
		}
		if !sess.Composing {
			t.Fatal("external watch event cleared active IME composition")
		}
		if _, ok := client.MarkedRange(); !ok {
			t.Fatal("MarkedRange lost after external file update during composition")
		}
		if sess.Buf.String() != "原文" {
			t.Fatalf("buffer mutated while composing: %q", sess.Buf.String())
		}

		// Esc 取消组字后，延迟对账应自动静默加载外部新版。
		client.SetMarkedText(nil, "", myui.TextInputRange{})
		tt.Frame()
		host.drain(t, tt, func() bool { return sess.Buf.String() == "外部新版" })

		// 再次组字期间外部改写磁盘，本次确认上屏：必须保留用户刚提交的中文并转入 ConflictModified，绝不丢失或覆盖。
		endU16 := myui.UTF16Len(sess.Buf.String())
		if setter, ok := client.(myui.TextInputSelectionSetter); ok {
			setter.SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
			tt.Frame()
		}
		client.SetMarkedText(nil, "zhongwen", myui.TextInputRange{Start: 8, End: 8})
		tt.Frame()
		if err := os.WriteFile(diskPath, []byte("外部第三版"), 0o644); err != nil {
			t.Fatal(err)
		}
		host.emitWatch("doc.md")
		client.ReplaceText(nil, "中文")
		tt.Frame()
		host.drain(t, tt, func() bool { return sess.Conflict == app.ConflictModified })
		if got := sess.Buf.String(); got != "外部新版中文" {
			t.Fatalf("committed text lost on external conflict: %q, want %q", got, "外部新版中文")
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("normal window close commits active IME composition and flushes save", func(t *testing.T) {
		ctrl, _, host, tt, edBox := setupMarkdownEditorTester(t, "初稿")
		sess := ctrl.Session("doc.md")
		diskPath := filepath.Join(ctrl.VaultRoot(), "doc.md")

		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client := tt.TextInputState().Client
		endU16 := myui.UTF16Len("初稿")
		if setter, ok := client.(myui.TextInputSelectionSetter); ok {
			setter.SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
			tt.Frame()
		}
		client.SetMarkedText(nil, "未上屏", myui.TextInputRange{Start: 3, End: 3})
		tt.Frame()

		// 正常关闭窗口必须先提交组字、拦截直接关闭并完成异步刷盘。
		if ctrl.RequestCloseWindow(false) {
			t.Fatal("RequestCloseWindow(false) closed immediately and dropped active IME composition")
		}
		if sess.Composing {
			t.Fatal("expected active IME composition to be committed before closing")
		}
		if got := sess.Buf.String(); got != "初稿未上屏" {
			t.Fatalf("committed buffer = %q, want %q", got, "初稿未上屏")
		}
		host.drain(t, tt, host.isCloseReady)
		raw, err := os.ReadFile(diskPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "初稿未上屏" {
			t.Fatalf("disk content after close flush = %q, want %q", string(raw), "初稿未上屏")
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("Reveal scroll anchor stability, session GC on tab close and vertical resize", func(t *testing.T) {
		var b strings.Builder
		for range 18 {
			b.WriteString("前置占位段落内容，用于让目标链接位于可滚动视口中段。\n\n")
		}
		linkLine := "这里有一个很长的链接 [短标题](https://example.com/very/long/path/segment/one/two/three/four/five/six/seven/eight/nine/ten/eleven/twelve) 紧跟尾巴文字。"
		b.WriteString(linkLine)
		b.WriteString("\n\n")
		for range 18 {
			b.WriteString("后置占位段落内容，确保下方拥有充裕的滚动空间。\n\n")
		}
		initial := b.String()
		ctrl, proj, _, tt, edBox := setupMarkdownEditorTester(t, initial)
		sess := ctrl.Session("doc.md")
		sessID := sess.ID

		// 先滚至中段并聚焦在长链接之后的段落，再移动到链接尾部「尾巴」：
		// 点击/移入长链接展开多行 URL 后，keep_caret_still 应补偿滚动，保持目标字符屏幕 Y 基本不动。
		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client := tt.TextInputState().Client
		setter := client.(myui.TextInputSelectionSetter)

		// 先滚动到文档下段再回到长链接，使长链接位于视口中段（避开底部 48px 自动滚屏边距）。
		bAfter := strings.Index(initial, "后置占位段落")
		uAfter := sess.Buf.ByteToUTF16(bAfter + len("后置占位段落内容，用于让目标链接")*3)
		setter.SetTextSelection(myui.TextInputRange{Start: min(uAfter, myui.UTF16Len(initial)), End: min(uAfter, myui.UTF16Len(initial))})
		tt.Frame()
		bLink := strings.Index(initial, "短标题")
		uLink := sess.Buf.ByteToUTF16(bLink)
		setter.SetTextSelection(myui.TextInputRange{Start: uLink, End: uLink})
		tt.Frame()

		// 确认 URL 展开后「尾巴」所在行低于「短标题」所在行（确实发生了多行折行展开）。
		bTail := strings.Index(initial, "尾巴")
		uTail := sess.Buf.ByteToUTF16(bTail)
		linkRevealedRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: uLink, End: uLink})
		if !ok {
			t.Fatal("BoundsForRange failed on revealed link")
		}
		beforeTailRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: uTail, End: uTail})
		if !ok {
			t.Fatal("BoundsForRange failed on tail while link revealed")
		}
		if beforeTailRect.Y <= linkRevealedRect.Y+10 {
			t.Fatalf("expected long URL reveal to push tail onto a lower line: linkY=%.1f tailY=%.1f", linkRevealedRect.Y, beforeTailRect.Y)
		}
		// 将光标移出链接落到「尾巴」上：上方 URL 收起导致段落高度回缩，keep_caret_still 应补偿滚动保持屏幕 Y 不跳动。
		setter.SetTextSelection(myui.TextInputRange{Start: uTail, End: uTail})
		tt.Frame()
		afterTailRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: uTail, End: uTail})
		if !ok {
			t.Fatal("BoundsForRange failed on tail after link collapsed")
		}
		if math.Abs(afterTailRect.Y-beforeTailRect.Y) > 2 {
			t.Fatalf("Reveal collapse jumped target screen Y: before=%.1f after=%.1f (expected keep_caret_still)", beforeTailRect.Y, afterTailRect.Y)
		}

		// 仅调整窗口高度（垂直 Resize）不应引发异常或 MyGo 违规。
		tt.Resize(1100, 520)
		tt.Frame()
		tt.Resize(1100, 860)
		tt.Frame()

		// 切入源码模式后关闭唯一标签：控制器与投影源码态均应释放会话。
		tt.Key(myui.Cmd, myui.KeySlash)
		if !proj.ActivePane().SourceMode.Peek() {
			t.Fatal("expected SourceMode == true")
		}
		ws := ctrl.Workspace()
		pane := ws.FindPane(ws.ActivePane)
		ctrl.Dispatch(app.CloseTabCmd{PaneID: pane.ID, TabID: pane.ActiveTab().ID})
		tt.Frame()
		if ctrl.HasSession(sessID) {
			t.Fatal("expected closed tab session to be removed from Controller")
		}
		if proj.ActivePane().SourceMode.Peek() {
			t.Fatal("expected SourceMode to reset after closing tab")
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("large >=128KB doc uses async parse, merges cross-block drift and keeps non-active blocks visible", func(t *testing.T) {
		// 构造略低于 128 KiB 的文档，文首含 8 个独立短段后接 "next" 锚点段；
		// 将前 8 段整体替换为 128 字节新段使其跨过 128 KiB 阈值触发异步解析，验证回归 N06 / S02 / S04。
		prefix := strings.Repeat("a\n\n", 8) + "next\n\n"
		const chunk = "## 章节标题\n\n这是一段用于验证超过 128 KB 大文档异步后台解析与漂移保护的正文内容。\n\n"
		repeatN := (128*1024 - len(prefix) - 64) / len(chunk)
		initial := prefix + strings.Repeat(chunk, repeatN)
		ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, initial)
		sess := ctrl.Session("doc.md")

		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client := tt.TextInputState().Client
		repEnd := len(strings.Repeat("a\n\n", 8)) - 2 // 覆盖前 8 个段落本体（不含 "next" 前空行）
		newPara := strings.Repeat("新", 44)            // 132 字节 > 原 22 字节，使总长跨越 128 KiB 阈值
		ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   "doc.md",
			Changes:   []text.Change{{Start: 0, End: repEnd, Insert: newPara}},
			BeforeSel: text.Selection{Anchor: 0, Head: repEnd},
			AfterSel:  text.Caret(len(newPara)),
			Merge:     text.MergeNone,
		})
		// 在后台解析尚未返回前改变窗口宽度使缓存全部失效，再测量 "next" 纵坐标（覆盖 N06 + S02）。
		tt.Resize(1040, 760)
		tt.Frame()

		nextOff := strings.Index(sess.Buf.String(), "next")
		nextU16 := sess.Buf.ByteToUTF16(nextOff)
		driftedRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: nextU16, End: nextU16 + 4})
		if !ok {
			t.Fatal("BoundsForRange failed on next paragraph during async drift")
		}
		if driftedRect.W <= 0 {
			t.Fatalf("non-active drifted block rendered blank width: %+v", driftedRect)
		}

		// 等待后台解析落地并重排，验证 "next" 纵坐标未因重复排版产生大幅跳动（旧缺陷差值达 504 DIP）。
		for range 30 {
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
		settledRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: nextU16, End: nextU16 + 4})
		if !ok {
			t.Fatal("BoundsForRange failed on next paragraph after async parse settled")
		}
		if diff := math.Abs(settledRect.Y - driftedRect.Y); diff > 32 {
			t.Fatalf("cross-block drift duplicated layout: driftedY=%.1f settledY=%.1f (diff=%.1f DIP)", driftedRect.Y, settledRect.Y, diff)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("openDoc, pending close save, conflict reload and extension rename protect IME and undo history", func(t *testing.T) {
		ctrl, _, host, tt, edBox := setupMarkdownEditorTester(t, "abc")
		otherPath := filepath.Join(ctrl.VaultRoot(), "other.md")
		if err := os.WriteFile(otherPath, []byte("另一篇"), 0o600); err != nil {
			t.Fatal(err)
		}
		sess := ctrl.Session("doc.md")

		// 1. 回归 N03：在 doc.md 组字中经 OpenDocCmd 切往 other.md，必须先提交原文档组字。
		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client := tt.TextInputState().Client
		setter := client.(myui.TextInputSelectionSetter)
		setter.SetTextSelection(myui.TextInputRange{Start: 3, End: 3})
		tt.Frame()
		client.SetMarkedText(nil, "!", myui.TextInputRange{Start: 1, End: 1})
		tt.Frame()
		ctrl.Dispatch(app.OpenDocCmd{DocPath: "other.md"})
		host.drain(t, tt, func() bool { return ctrl.Session("other.md") != nil })
		if sess.Composing {
			t.Fatal("openDoc left previous doc session Composing == true")
		}
		if got := sess.Buf.String(); got != "abc!" {
			t.Fatalf("openDoc dropped previous doc IME preedit: got %q, want %q", got, "abc!")
		}

		// 2. 回归 N02：Markdown 改名为 .txt 并经纯文本编辑后再改回 .md，撤销不得按旧偏移破坏正文。
		ctrl.Dispatch(app.SaveDocCmd{DocPath: "doc.md"})
		host.drain(t, tt, func() bool { return !sess.Dirty() && !sess.Saving })
		ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "doc.md", NewPath: "doc.txt"})
		host.drain(t, tt, func() bool { return ctrl.Session("doc.txt") != nil })
		ctrl.Dispatch(app.EditDocTextCmd{DocPath: "doc.txt", NewText: "NEW abc!"})
		ctrl.Dispatch(app.SaveDocCmd{DocPath: "doc.txt"})
		host.drain(t, tt, func() bool { s := ctrl.Session("doc.txt"); return s != nil && !s.Dirty() && !s.Saving })
		ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "doc.txt", NewPath: "doc.md"})
		host.drain(t, tt, func() bool { return ctrl.Session("doc.md") != nil })
		ctrl.Dispatch(app.UndoDocCmd{DocPath: "doc.md"})
		if got := ctrl.Session("doc.md").Buf.String(); got != "NEW abc!" {
			t.Fatalf("stale undo after .md->.txt->.md corrupted buffer: got %q, want %q", got, "NEW abc!")
		}

		// 3. 回归 N05：冲突重新加载在途期间开始的新组字不得被迟到读盘回执清空。
		ctrl.Dispatch(app.OpenDocCmd{DocPath: "other.md"})
		tt.Frame()
		other := ctrl.Session("other.md")
		ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   "other.md",
			Changes:   []text.Change{{Start: 0, End: 0, Insert: "本地"}},
			BeforeSel: text.Caret(0),
			AfterSel:  text.Caret(len("本地")),
			Merge:     text.MergeNone,
		})
		if err := os.WriteFile(otherPath, []byte("外部新版"), 0o600); err != nil {
			t.Fatal(err)
		}
		ctrl.Dispatch(app.SaveDocCmd{DocPath: "other.md"})
		host.drain(t, tt, func() bool { return other.Conflict == app.ConflictModified })
		ctrl.Dispatch(app.ResolveConflictCmd{DocPath: "other.md", Action: app.ConflictReload})
		// 重载回执尚未派发到主线程前开始新的 IME 组字。
		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client = tt.TextInputState().Client
		client.SetMarkedText(nil, "新拼音", myui.TextInputRange{Start: 3, End: 3})
		tt.Frame()
		for range 20 {
			time.Sleep(5 * time.Millisecond)
			host.flush(tt)
		}
		if !other.Composing || other.Buf.String() == "外部新版" {
			t.Fatalf("in-flight ConflictReload wiped new IME composition: composing=%v buf=%q", other.Composing, other.Buf.String())
		}
		client.SetMarkedText(nil, "", myui.TextInputRange{})
		tt.Frame()
		// 解决冲突后继续验证 N04：等待关闭保存期间开始的新组字必须一并提交落盘。
		ctrl.Dispatch(app.ResolveConflictCmd{DocPath: "other.md", Action: app.ConflictOverwrite})
		host.drain(t, tt, func() bool { return !other.Dirty() && !other.Saving && other.Conflict == app.ConflictNone })

		ctrl.Dispatch(app.ApplyDocChangesCmd{
			DocPath:   "other.md",
			Changes:   []text.Change{{Start: other.Buf.Len(), End: other.Buf.Len(), Insert: "A"}},
			BeforeSel: text.Caret(other.Buf.Len()),
			AfterSel:  text.Caret(other.Buf.Len() + 1),
			Merge:     text.MergeNone,
		})
		if ctrl.RequestCloseWindow(false) {
			t.Fatal("RequestCloseWindow should defer while dirty doc saves")
		}
		// 趁保存尚未回执，在当前文档开始新组字 "B"。
		tt.ClickAt(myui.Point{X: edBox.X + 80, Y: edBox.Y + 40})
		client = tt.TextInputState().Client
		endU16 := myui.UTF16Len(other.Buf.String())
		client.(myui.TextInputSelectionSetter).SetTextSelection(myui.TextInputRange{Start: endU16, End: endU16})
		tt.Frame()
		client.SetMarkedText(nil, "B", myui.TextInputRange{Start: 1, End: 1})
		tt.Frame()
		host.drain(t, tt, host.isCloseReady)
		disk, err := os.ReadFile(otherPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(disk), "AB") {
			t.Fatalf("new IME composition during pending close save was lost: disk=%q, want suffix %q", string(disk), "AB")
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("frontmatter properties block collapses without editing and expands YAML on row click", func(t *testing.T) {
		initial := "---\ntitle: 属性区测试\nauthor: Lynx\ntags:\n  - 知识库\n  - Markdown\naliases: [笔记, 规格]\ndraft: false\nsource: \"[[参考资料]]\"\n---\n\n# 正文标题\n\n第一段正文。\n"
		ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, initial)
		sess := ctrl.Session("doc.md")
		colX := edBox.X + max(float32(32), (edBox.W-720)/2)

		// 1. 先点击正文区域以挂载 TextInputClient，定位「第一段正文」的纵坐标。
		tt.ClickAt(myui.Point{X: colX + 40, Y: edBox.Y + 340})
		tt.Frame()
		client := tt.TextInputState().Client
		if client == nil {
			t.Fatal("expected focused Markdown editor to register TextInputClient")
		}
		bodyOff := strings.Index(initial, "第一段正文")
		bodyU16 := sess.Buf.ByteToUTF16(bodyOff)
		expandedRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: bodyU16, End: bodyU16})
		if !ok {
			t.Fatal("BoundsForRange failed on body while frontmatter expanded")
		}

		// 2. 点击「▾ 属性」折叠标题行：正文显著上移，源码未变，且光标不跳入 Frontmatter。
		togglePt := myui.Point{X: colX + 24, Y: edBox.Y + 36}
		tt.ClickAt(togglePt)
		tt.Frame()

		collapsedRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: bodyU16, End: bodyU16})
		if !ok {
			t.Fatal("BoundsForRange failed on body while frontmatter collapsed")
		}
		if collapsedRect.Y >= expandedRect.Y-80 {
			t.Fatalf("expected collapsing frontmatter to pull body upward: expandedY=%.1f collapsedY=%.1f", expandedRect.Y, collapsedRect.Y)
		}
		if sess.Buf.String() != initial {
			t.Fatalf("collapsing frontmatter mutated source: %q", sess.Buf.String())
		}
		fmEndU16 := sess.Buf.ByteToUTF16(strings.Index(initial, "# 正文标题"))
		if selAfterToggle := client.Selection().Range; selAfterToggle.Start < fmEndU16 {
			t.Fatalf("clicking toggle moved caret into frontmatter: %+v (fmEnd=%d)", selAfterToggle, fmEndU16)
		}

		// 3. 再次点击标题行展开属性区，正文应恢复至原高度附近。
		tt.ClickAt(togglePt)
		tt.Frame()
		reExpandedRect, _, ok := client.BoundsForRange(myui.TextInputRange{Start: bodyU16, End: bodyU16})
		if !ok {
			t.Fatal("BoundsForRange failed after re-expanding frontmatter")
		}
		if math.Abs(reExpandedRect.Y-expandedRect.Y) > 2 {
			t.Fatalf("re-expanded body Y mismatch: got %.1f want %.1f", reExpandedRect.Y, expandedRect.Y)
		}

		// 4. 点击第二行属性（author: Lynx），应局部 Reveal 展开原始 YAML 卡片且光标落入该行。
		//    顶边距 28 + 标题行 24 + 间隔 4 + 第一行(title) ~28 = 84，第二行位于 y ≈ edBox.Y + 96。
		tt.ClickAt(myui.Point{X: colX + 40, Y: edBox.Y + 96})
		tt.Frame()
		sel := client.Selection().Range
		authorStart := sess.Buf.ByteToUTF16(strings.Index(initial, "author: Lynx"))
		authorEnd := sess.Buf.ByteToUTF16(strings.Index(initial, "author: Lynx") + len("author: Lynx"))
		if sel.Start < authorStart || sel.Start > authorEnd {
			t.Fatalf("expected caret on author line [%d,%d], got [%d,%d]", authorStart, authorEnd, sel.Start, sel.End)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("table floating toolbar toggles alignment, edits columns, deletes table and undoes", func(t *testing.T) {
		initial := "前文段落\n\n| 名称 | 数量 |\n| --- | --- |\n| 苹果 | 3 |\n\n后文段落"
		ctrl, _, _, tt, edBox := setupMarkdownEditorTester(t, initial)
		sess := ctrl.Session("doc.md")
		colX := edBox.X + max(float32(32), (edBox.W-720)/2)

		// 只读休眠态下工具栏不可见。
		if _, found := tt.Find("表格工具栏"); found {
			t.Fatal("expected table toolbar hidden before clicking into table")
		}

		// 点击正文段落：工具栏仍不显现。
		tt.ClickAt(myui.Point{X: colX + 20, Y: edBox.Y + 36})
		tt.Frame()
		if _, found := tt.Find("表格工具栏"); found {
			t.Fatal("expected table toolbar hidden while caret is in prose paragraph")
		}

		// 点击表格数据行「苹果」单元格（段首 y≈28 + 28 + 16 = 72，表头 ~34，数据行 ~120）。
		tt.ClickAt(myui.Point{X: colX + 28, Y: edBox.Y + 124})
		tt.Frame()
		if _, found := tt.Find("表格工具栏"); !found {
			t.Fatalf("expected table toolbar visible when caret is inside table cell")
		}

		// 点击「居中对齐」→ 生成 `:---:`；再次点击清除对齐回 `---`。
		if err := tt.Click("居中对齐"); err != nil {
			t.Fatalf("click align center failed: %v", err)
		}
		tt.Frame()
		if !strings.Contains(sess.Buf.String(), "| :---: | --- |") {
			t.Fatalf("expected center align applied, got:\n%s", sess.Buf.String())
		}
		if err := tt.Click("居中对齐"); err != nil {
			t.Fatalf("second click align center failed: %v", err)
		}
		tt.Frame()
		if !strings.Contains(sess.Buf.String(), "| --- | --- |") {
			t.Fatalf("expected second click to clear alignment, got:\n%s", sess.Buf.String())
		}

		// 点击「插入列」并撤销验证。
		if err := tt.Click("插入列"); err != nil {
			t.Fatalf("click insert col failed: %v", err)
		}
		tt.Frame()
		if !strings.Contains(sess.Buf.String(), "| 名称 |  | 数量 |") {
			t.Fatalf("expected column inserted, got:\n%s", sess.Buf.String())
		}
		ctrl.Dispatch(app.UndoDocCmd{OriginPaneID: ctrl.Workspace().ActivePane, DocPath: "doc.md"})
		tt.Frame()
		if !strings.Contains(sess.Buf.String(), "| 名称 | 数量 |") {
			t.Fatalf("expected undo to restore 2 columns, got:\n%s", sess.Buf.String())
		}

		// 点击「删除表格」应整表移除，且单步撤销可完整恢复。
		if err := tt.Click("删除表格"); err != nil {
			t.Fatalf("click delete table failed: %v", err)
		}
		tt.Frame()
		if strings.Contains(sess.Buf.String(), "| 名称 |") {
			t.Fatalf("expected table deleted, got:\n%s", sess.Buf.String())
		}
		if _, found := tt.Find("表格工具栏"); found {
			t.Fatal("expected table toolbar hidden after deleting table")
		}
		ctrl.Dispatch(app.UndoDocCmd{OriginPaneID: ctrl.Workspace().ActivePane, DocPath: "doc.md"})
		tt.Frame()
		if !strings.Contains(sess.Buf.String(), "| 苹果 | 3 |") {
			t.Fatalf("expected undo to restore deleted table, got:\n%s", sess.Buf.String())
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("clipboard PNG paste saves to assets and decodes local image asynchronously", func(t *testing.T) {
		ctrl, _, host, tt, edBox := setupMarkdownEditorTester(t, "开头\n\n")
		sess := ctrl.Session("doc.md")
		colX := edBox.X + max(float32(32), (edBox.W-720)/2)

		tt.ClickAt(myui.Point{X: colX + 20, Y: edBox.Y + 40})
		tt.Frame()
		tt.Key(myui.Cmd, myui.KeyDown)
		tt.Frame()

		// 构造真实有效的小尺寸 PNG 放入测试剪贴板。
		img := image.NewRGBA(image.Rect(0, 0, 120, 80))
		for y := range 80 {
			for x := range 120 {
				img.Set(x, y, color.RGBA{R: 58, G: 120, B: 220, A: 255})
			}
		}
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			t.Fatal(err)
		}
		tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBuf.Bytes()))))
		tt.Key(myui.Cmd, myui.KeyV)

		host.drain(t, tt, func() bool {
			return strings.Contains(sess.Buf.String(), "![image](assets/")
		})

		// 确认 assets/ 目录下已落盘对应 PNG 文件，等待后台解码完成后验证图片行具有有效有限布局几何。
		matches, err := filepath.Glob(filepath.Join(ctrl.VaultRoot(), "assets", "*.png"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("expected 1 pasted png in assets/, got %v (err=%v)", matches, err)
		}
		tt.Frame()
		ctrl.WaitBackground()
		host.flush(tt)
		tt.Frame()
		imgClient := tt.TextInputState().Client
		if imgClient == nil {
			t.Fatal("missing TextInputClient after PNG paste")
		}
		imgOff := sess.Buf.ByteToUTF16(strings.Index(sess.Buf.String(), "![image]"))
		if r, _, ok := imgClient.BoundsForRange(myui.TextInputRange{Start: imgOff, End: imgOff}); !ok || math.IsNaN(float64(r.Y)) || math.IsInf(float64(r.Y), 0) {
			t.Fatalf("pasted PNG layout bounds invalid: rect=%+v ok=%v", r, ok)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("dual pane same document preserves independent view mode and remaps remote cursor via MapOffset", func(t *testing.T) {
		initial := "# 标题\n\n第一段文字\n\n尾部段落"
		ctrl, proj, host, tt, _ := setupMarkdownEditorTester(t, initial)
		tt.Resize(1280, 720)
		tt.Frame()

		pane1 := ctrl.Workspace().ActivePane
		ctrl.Dispatch(app.SplitPaneCmd{
			AtPane:   pane1,
			Axis:     workspace.AxisHorizontal,
			ContentW: 1000,
			ContentH: 680,
		})
		tt.Frame()
		pane2 := ctrl.Workspace().ActivePane
		if pane2 == pane1 {
			t.Fatal("expected horizontal split to create and focus pane2")
		}

		// 仅将右侧窗格切入纯源码模式；左侧窗格保持所见即所得。
		ctrl.Dispatch(app.ToggleViewModeCmd{PaneID: pane2})
		tt.Frame()
		if proj.Pane(pane1).SourceMode.Peek() {
			t.Fatal("expected pane1 to stay in WYSIWYG mode")
		}
		if !proj.Pane(pane2).SourceMode.Peek() {
			t.Fatal("expected pane2 to enter source mode")
		}

		// 定位左右两个编辑器画布的屏幕区域，先点右侧窗格把光标移至文末。
		sess := ctrl.Session("doc.md")
		p1Rect, ok1 := ctrl.Workspace().ComputeLayout(1000, 680, 6).RectOf(pane1)
		p2Rect, ok2 := ctrl.Workspace().ComputeLayout(1000, 680, 6).RectOf(pane2)
		if !ok1 || !ok2 || p2Rect.X <= p1Rect.X {
			t.Fatalf("unexpected split rects: p1=%+v p2=%+v", p1Rect, p2Rect)
		}

		// 点击右侧窗格编辑器区域并按 Cmd+Down 将其光标停在文档末尾。
		tt.ClickAt(myui.Point{X: 960, Y: 140})
		tt.Frame()
		tt.Key(myui.Cmd, myui.KeyDown)
		tt.Frame()
		p2Client := tt.TextInputState().Client
		if p2Client == nil {
			t.Fatal("expected pane2 TextInputClient after clicking right pane")
		}
		endBefore := p2Client.Selection().Range.Start
		if endBefore != sess.Buf.ByteToUTF16(sess.Buf.Len()) {
			t.Fatalf("pane2 caret before edit = %d, want doc end %d", endBefore, sess.Buf.ByteToUTF16(sess.Buf.Len()))
		}

		// 模拟左侧窗格（pane1）在文档最前端插入 "ABC"，右侧窗格光标应通过 MapOffset 后移 3 个 UTF-16 单元而非跳到 3。
		ctrl.Dispatch(app.ApplyDocChangesCmd{
			OriginPaneID: pane1,
			DocPath:      "doc.md",
			Changes:      []text.Change{{Start: 0, End: 0, Insert: "ABC"}},
			BeforeSel:    text.Caret(0),
			AfterSel:     text.Caret(3),
			Merge:        text.MergeNone,
		})
		host.flush(tt)

		endAfter := p2Client.Selection().Range.Start
		if endAfter != endBefore+3 {
			t.Fatalf("pane2 caret after remote pane1 prefix insert = %d, want %d (remapped, not hijacked to 3)", endAfter, endBefore+3)
		}

		// 切回 pane1 并在缩窄窗口暂隐 pane2（卸载视图）期间连续提交 40 笔事务（> maxRecentTxs=32）
		// 以及「插 5 字节 + 删 5 字节」同帧批事务，再切至 pane2 验证光标经 MapOffset 精确停在原位置+40。
		tt.Resize(560, 600)
		tt.Frame()
		ctrl.Dispatch(app.FocusPaneCmd{PaneID: pane1})
		tt.Frame()
		for range 40 {
			ctrl.Dispatch(app.ApplyDocChangesCmd{
				OriginPaneID: pane1,
				DocPath:      "doc.md",
				Changes:      []text.Change{{Start: 0, End: 0, Insert: "x"}},
				BeforeSel:    text.Caret(0),
				AfterSel:     text.Caret(1),
				Merge:        text.MergeNone,
			})
		}
		ctrl.Dispatch(app.ApplyDocChangesCmd{
			OriginPaneID: pane1,
			DocPath:      "doc.md",
			Changes:      []text.Change{{Start: 0, End: 0, Insert: "12345"}},
			BeforeSel:    text.Caret(0),
			AfterSel:     text.Caret(5),
			Merge:        text.MergeNone,
		})
		ctrl.Dispatch(app.ApplyDocChangesCmd{
			OriginPaneID: pane1,
			DocPath:      "doc.md",
			Changes:      []text.Change{{Start: 0, End: 5, Insert: ""}},
			BeforeSel:    text.Caret(5),
			AfterSel:     text.Caret(0),
			Merge:        text.MergeNone,
		})
		host.flush(tt)
		// 通过窄窗胶囊切至 pane2 并以无障碍聚焦读取光标（不点画布、不改选区）。
		if err := tt.Click("切换已暂隐窗格"); err != nil {
			t.Fatalf("switch to hidden pane2 failed: %v", err)
		}
		tt.Frame()
		if err := tt.Focus("Markdown 编辑器"); err != nil {
			t.Fatalf("focus pane2 editor failed: %v", err)
		}
		tt.Frame()
		p2After40 := tt.TextInputState().Client
		if p2After40 == nil {
			t.Fatal("expected pane2 TextInputClient after focusing restored pane2")
		}
		if got := p2After40.Selection().Range.Start; got != endAfter+40 {
			t.Fatalf("pane2 caret after 40 hidden-pane remote edits = %d, want %d", got, endAfter+40)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("multi-image document exceeding 64MiB LRU budget settles without relayout thrash loop", func(t *testing.T) {
		var sb strings.Builder
		for i := range 5 {
			fmt.Fprintf(&sb, "![big%d](assets/big%d.png)\n\n", i, i)
		}
		ctrl, _, host, tt, _ := setupMarkdownEditorTester(t, sb.String())
		assetsDir := filepath.Join(ctrl.VaultRoot(), "assets")
		if err := os.MkdirAll(assetsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		// 单色 2048x2048 PNG 磁盘压缩极小但解码后每张约 16 MiB RGBA，5 张合计 80 MiB > 64 MiB LRU 上限。
		bigImg := image.NewRGBA(image.Rect(0, 0, 2048, 2048))
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, bigImg); err != nil {
			t.Fatal(err)
		}
		raw := pngBuf.Bytes()
		changes := make([]app.WatchChange, 5)
		for i := range 5 {
			name := fmt.Sprintf("big%d.png", i)
			if err := os.WriteFile(filepath.Join(assetsDir, name), raw, 0o644); err != nil {
				t.Fatal(err)
			}
			changes[i] = app.WatchChange{Op: app.WatchCreate, Path: "assets/" + name}
		}
		ctrl.Apply(app.WatchBatchEvent{VaultGen: ctrl.VaultGen(), Changes: changes})
		for range 12 {
			tt.Advance(25 * time.Millisecond)
			host.flush(tt)
		}
		// 稳定后推进 300ms 必须保持静止，绝不可出现淘汰-重排-重解码死循环。
		framesBefore := tt.Stats().Frames
		for range 6 {
			tt.Advance(50 * time.Millisecond)
			host.flush(tt)
		}
		if delta := tt.Stats().Frames - framesBefore; delta > 2 {
			t.Fatalf("detected image LRU thrash loop after settling: extra frames=%d", delta)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("image security, SVG Inf guard, table cell image, invalidation, IME table toolbar, and reveal Down Arrow", func(t *testing.T) {
		initial := "![pic](assets/cell.png)\n\n下段文字\n\n| 图列 | 值 |\n| --- | --- |\n| ![t](assets/cell.png) | OK |\n\n![bad](assets/bad.svg)\n"
		ctrl, proj, host, tt, edBox := setupMarkdownEditorTester(t, initial)
		sess := ctrl.Session("doc.md")
		assetsDir := filepath.Join(ctrl.VaultRoot(), "assets")
		if err := os.MkdirAll(assetsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		makePNG := func(w, h int, c color.RGBA) []byte {
			img := image.NewRGBA(image.Rect(0, 0, w, h))
			for y := range h {
				for x := range w {
					img.Set(x, y, c)
				}
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, img); err != nil {
				t.Fatal(err)
			}
			return buf.Bytes()
		}
		if err := os.WriteFile(filepath.Join(assetsDir, "cell.png"), makePNG(96, 64, color.RGBA{R: 40, G: 130, B: 220, A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		// 含极大 viewBox / +Inf 风险的恶意 SVG 必须安全失败而不污染滚动坐标或白屏。
		badSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1e309" height="100"></svg>`)
		if err := os.WriteFile(filepath.Join(assetsDir, "bad.svg"), badSVG, 0o644); err != nil {
			t.Fatal(err)
		}
		// 触发资产变更通知并等待后台附件解码完成（含表格单元格图片与恶意 SVG）。
		ctrl.Apply(app.WatchBatchEvent{
			VaultGen: ctrl.VaultGen(),
			Changes: []app.WatchChange{
				{Op: app.WatchCreate, Path: "assets/cell.png"},
				{Op: app.WatchCreate, Path: "assets/bad.svg"},
			},
		})
		tt.Frame()
		ctrl.WaitBackground()
		host.flush(tt)
		tt.Frame()

		// 1. 仅含 transfer.URIList（无 FileList）的恶意剪贴板绝不得触发本地图片读取。
		colX := edBox.X + max(float32(32), (edBox.W-720)/2)
		tt.ClickAt(myui.Point{X: colX + 10, Y: edBox.Y + 40})
		tt.Frame()
		secretFile := filepath.Join(t.TempDir(), "secret.png")
		if err := os.WriteFile(secretFile, makePNG(16, 16, color.RGBA{R: 200, G: 20, B: 20, A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.URIList, []byte("file://"+secretFile+"\r\n")))))
		beforePaste := sess.Buf.String()
		tt.Key(myui.Cmd, myui.KeyV)
		for range 4 {
			tt.Advance(20 * time.Millisecond)
			host.flush(tt)
		}
		if sess.Buf.String() != beforePaste {
			t.Fatalf("URIList-only clipboard unexpectedly pasted image: %q", sess.Buf.String())
		}

		// 2. 光标落于展开态独立图片源码上按 ↓ 必须逃出图片落到「下段文字」而非死循环。
		client := tt.TextInputState().Client
		setter, _ := client.(myui.TextInputSelectionSetter)
		if setter == nil {
			t.Fatal("missing TextInputSelectionSetter")
		}
		setter.SetTextSelection(myui.TextInputRange{Start: 4, End: 4})
		tt.Frame()
		tt.Key(0, myui.KeyDown)
		tt.Frame()
		afterDownByte := sess.Buf.UTF16ToByte(client.Selection().Range.Start)
		nextParaOff := strings.Index(sess.Buf.String(), "下段文字")
		if afterDownByte < nextParaOff {
			t.Fatalf("Down Arrow trapped inside standalone revealed image: caretByte=%d want>=%d", afterDownByte, nextParaOff)
		}

		// 3. 表格内处于 IME 组字态时必须隐藏悬浮工具栏，防止 KeepFocus 点击读取过期文档快照越界崩溃。
		okOff := strings.Index(sess.Buf.String(), "OK")
		okU16 := sess.Buf.ByteToUTF16(okOff)
		setter.SetTextSelection(myui.TextInputRange{Start: okU16, End: okU16})
		tt.Frame()
		if _, found := tt.Find("表格工具栏"); !found {
			t.Fatal("expected table toolbar visible when caret inside table cell")
		}
		client.SetMarkedText(nil, "zhongwen", myui.TextInputRange{Start: 8, End: 8})
		tt.Frame()
		if _, found := tt.Find("表格工具栏"); found {
			t.Fatal("expected table toolbar hidden while IME composing")
		}
		client.UnmarkText()
		tt.Frame()

		// 4. 外部覆盖图片文件改变尺寸后，WatchBatchEvent 失效 imageReady 槽位并重新解码，后续正文垂直坐标随之更新。
		nextParaU16 := sess.Buf.ByteToUTF16(strings.Index(sess.Buf.String(), "下段文字"))
		beforeResizeRect, _, beforeOK := client.BoundsForRange(myui.TextInputRange{Start: nextParaU16, End: nextParaU16})
		if !beforeOK {
			t.Fatal("expected BoundsForRange for paragraph below cell.png")
		}
		if err := os.WriteFile(filepath.Join(assetsDir, "cell.png"), makePNG(240, 220, color.RGBA{R: 20, G: 200, B: 90, A: 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		ctrl.Apply(app.WatchBatchEvent{
			VaultGen: ctrl.VaultGen(),
			Changes:  []app.WatchChange{{Op: app.WatchWrite, Path: "assets/cell.png"}},
		})
		tt.Frame()
		ctrl.WaitBackground()
		host.flush(tt)
		tt.Frame()
		afterResizeRect, _, afterOK := client.BoundsForRange(myui.TextInputRange{Start: nextParaU16, End: nextParaU16})
		if !afterOK || afterResizeRect.Y <= beforeResizeRect.Y+80 {
			t.Fatalf("overwritten larger image did not relayout below paragraph: beforeY=%.1f afterY=%.1f (ok=%v)",
				beforeResizeRect.Y, afterResizeRect.Y, afterOK)
		}
		// 异常 +Inf SVG 必须安全回落至有限的紧凑错误卡（显著矮于 140 DIP 加载占位），不得污染文档底部坐标。
		badU16 := sess.Buf.ByteToUTF16(strings.Index(sess.Buf.String(), "![bad]"))
		if badRect, _, badOK := client.BoundsForRange(myui.TextInputRange{Start: badU16, End: badU16}); !badOK ||
			math.IsNaN(float64(badRect.Y)) || math.IsInf(float64(badRect.Y), 0) || badRect.H <= 0 || badRect.H >= 140 {
			t.Fatalf("bad SVG did not settle to finite error card bounds: rect=%+v ok=%v", badRect, badOK)
		}

		// 5. SplitPaneCmd 切走活动窗格后，旧窗格必须主动释放焦点与表格工具栏，不出现双窗格焦点分裂。
		pane1 := ctrl.Workspace().ActivePane
		ctrl.Dispatch(app.SplitPaneCmd{
			AtPane:   pane1,
			Axis:     workspace.AxisHorizontal,
			ContentW: 1000,
			ContentH: 680,
		})
		tt.Frame()
		if ctrl.Workspace().ActivePane == pane1 {
			t.Fatal("expected SplitPaneCmd to focus new pane")
		}
		if _, found := tt.Find("表格工具栏"); found {
			t.Fatal("expected old pane table toolbar dismissed after SplitPaneCmd moved active pane")
		}
		if proj.ActivePane().EditorText.Peek() != "" {
			t.Fatal("expected Markdown projection not to materialize EditorText string")
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("markdown renamed to txt preserves original text on first edit", func(t *testing.T) {
		ctrl, proj, host, tt, _ := setupMarkdownEditorTester(t, "original")
		sess := ctrl.Session("doc.md")
		if proj.ActivePane().EditorText.Peek() != "" {
			t.Fatalf("expected empty EditorText for markdown, got %q", proj.ActivePane().EditorText.Peek())
		}

		ctrl.Dispatch(app.RenameOrMoveCmd{OldPath: "doc.md", NewPath: "doc.txt"})
		host.drain(t, tt, func() bool {
			return ctrl.Session("doc.txt") != nil && proj.ActivePane().DocPath.Peek() == "doc.txt"
		})
		if got := proj.ActivePane().EditorText.Peek(); got != "original" {
			t.Fatalf("EditorText after .md -> .txt rename = %q, want %q", got, "original")
		}
		if err := tt.Click("文档正文"); err != nil {
			t.Fatalf("click plain text editor failed: %v", err)
		}
		tt.Type("X")
		tt.Frame()
		if got := sess.Buf.String(); !strings.Contains(got, "original") || !strings.Contains(got, "X") {
			t.Fatalf("first edit after .md -> .txt rename wiped original text: got %q", got)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("dual pane shared image cache refreshes second pane when scrolled into view", func(t *testing.T) {
		// 构造长文档使共享图片位于初始视口之外（双窗格首次均按 140 DIP loading 占位缓存），
		// 窗格 1 滚入并完成 240x280 解码后，窗格 2 再滚入必须立刻刷新至真实图片高度而非永久卡在加载中。
		filler := strings.Repeat("占位段落用于把共享图片推到首屏视口之外。\n\n", 26)
		initial := filler + "![shared](assets/shared.png)\n\n尾行标记\n"
		ctrl, _, host, tt, _ := setupMarkdownEditorTester(t, initial)
		tt.Resize(1280, 720)
		tt.Frame()

		assetsDir := filepath.Join(ctrl.VaultRoot(), "assets")
		if err := os.MkdirAll(assetsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tallImg := image.NewRGBA(image.Rect(0, 0, 240, 280))
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, tallImg); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(assetsDir, "shared.png"), pngBuf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}

		pane1 := ctrl.Workspace().ActivePane
		ctrl.Dispatch(app.SplitPaneCmd{
			AtPane:   pane1,
			Axis:     workspace.AxisHorizontal,
			ContentW: 1000,
			ContentH: 680,
		})
		tt.Frame()

		sess := ctrl.Session("doc.md")
		tailU16 := sess.Buf.ByteToUTF16(strings.Index(sess.Buf.String(), "尾行标记"))
		imgLineU16 := sess.Buf.ByteToUTF16(strings.Index(sess.Buf.String(), "![shared]"))

		// 1. 先让左窗格滚至文末触发 shared.png 解码（右窗格仍停留在文档顶部未注册为 waiter）。
		tt.ClickAt(myui.Point{X: 420, Y: 140})
		tt.Frame()
		tt.Key(myui.Cmd, myui.KeyDown)
		tt.Frame()
		ctrl.WaitBackground()
		host.flush(tt)
		tt.Frame()
		// 图片高度由 140 DIP 占位撑开至 280 DIP 后，再次滚至文末确保图片与尾行同时落于视口内可量测。
		tt.Key(myui.Cmd, myui.KeyDown)
		tt.Frame()
		p1Client := tt.TextInputState().Client
		if p1Client == nil {
			t.Fatal("missing pane1 TextInputClient")
		}
		p1ImgRect, _, ok1 := p1Client.BoundsForRange(myui.TextInputRange{Start: imgLineU16, End: imgLineU16})
		p1TailRect, _, ok2 := p1Client.BoundsForRange(myui.TextInputRange{Start: tailU16, End: tailU16})
		if !ok1 || !ok2 {
			t.Fatalf("pane1 bounds missing: img=%v tail=%v", ok1, ok2)
		}
		p1Gap := p1TailRect.Y - p1ImgRect.Y
		if p1Gap < 250 {
			t.Fatalf("expected pane1 decoded 280px image height, got gap=%.1f", p1Gap)
		}

		// 2. 切到右窗格并滚至文末：共享缓存已 Ready，右窗格必须检出过期 loading 缓存并立刻重排至相同 280px 高度。
		tt.ClickAt(myui.Point{X: 960, Y: 140})
		tt.Frame()
		tt.Key(myui.Cmd, myui.KeyDown)
		tt.Frame()
		ctrl.WaitBackground()
		host.flush(tt)
		tt.Frame()
		tt.Key(myui.Cmd, myui.KeyDown)
		tt.Frame()
		p2Client := tt.TextInputState().Client
		if p2Client == nil {
			t.Fatal("missing pane2 TextInputClient")
		}
		p2ImgRect, _, ok3 := p2Client.BoundsForRange(myui.TextInputRange{Start: imgLineU16, End: imgLineU16})
		p2TailRect, _, ok4 := p2Client.BoundsForRange(myui.TextInputRange{Start: tailU16, End: tailU16})
		if !ok3 || !ok4 {
			t.Fatalf("pane2 bounds missing: img=%v tail=%v", ok3, ok4)
		}
		p2Gap := p2TailRect.Y - p2ImgRect.Y
		if math.Abs(float64(p2Gap-p1Gap)) > 8 {
			t.Fatalf("pane2 stayed on stale loading placeholder after shared image decoded: pane1Gap=%.1f pane2Gap=%.1f", p1Gap, p2Gap)
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("dual pane table column insert preserves remote pane cell selection", func(t *testing.T) {
		initial := "| a | b |\n| --- | --- |\n| one | two |"
		ctrl, _, host, tt, _ := setupMarkdownEditorTester(t, initial)
		tt.Resize(1280, 720)
		tt.Frame()

		pane1 := ctrl.Workspace().ActivePane
		ctrl.Dispatch(app.SplitPaneCmd{
			AtPane:   pane1,
			Axis:     workspace.AxisHorizontal,
			ContentW: 1000,
			ContentH: 680,
		})
		tt.Frame()

		sess := ctrl.Session("doc.md")
		twoStart := sess.Buf.ByteToUTF16(strings.Index(initial, "two"))
		twoEnd := sess.Buf.ByteToUTF16(strings.Index(initial, "two") + len("two"))

		// 右窗格选中第二列 "two"。
		tt.ClickAt(myui.Point{X: 960, Y: 140})
		tt.Frame()
		p2Client := tt.TextInputState().Client
		p2Setter, _ := p2Client.(myui.TextInputSelectionSetter)
		if p2Setter == nil {
			t.Fatal("missing pane2 TextInputSelectionSetter")
		}
		p2Setter.SetTextSelection(myui.TextInputRange{Start: twoStart, End: twoEnd})
		tt.Frame()

		// 左窗格进入第一列 "a" 并点击表格工具栏「插入列」。
		tt.ClickAt(myui.Point{X: 420, Y: 140})
		tt.Frame()
		p1Client := tt.TextInputState().Client
		p1Setter, _ := p1Client.(myui.TextInputSelectionSetter)
		aPos := sess.Buf.ByteToUTF16(strings.Index(initial, "a"))
		p1Setter.SetTextSelection(myui.TextInputRange{Start: aPos, End: aPos})
		tt.Frame()
		if err := tt.Click("插入列"); err != nil {
			t.Fatalf("click 插入列 in pane1 failed: %v", err)
		}
		host.flush(tt)

		// 缩窄并经胶囊切回右窗格且通过无障碍聚焦读取右窗格活跃 TextInputClient（不点击画布、不改选区）。
		tt.Resize(560, 600)
		tt.Frame()
		if err := tt.Click("切换已暂隐窗格"); err != nil {
			t.Fatalf("switch to pane2 failed: %v", err)
		}
		tt.Frame()
		if err := tt.Focus("Markdown 编辑器"); err != nil {
			t.Fatalf("focus pane2 editor failed: %v", err)
		}
		tt.Frame()
		p2Live := tt.TextInputState().Client
		if p2Live == nil {
			t.Fatal("missing live pane2 TextInputClient")
		}
		sel := p2Live.Selection().Range
		selected, _ := p2Live.TextForRange(sel)
		if selected != "two" {
			t.Fatalf("pane2 selection after pane1 column insert = %q (range=%+v), want \"two\" in %q", selected, sel, sess.Buf.String())
		}
		assertNoMyGoViolations(t, tt)
	})

	t.Run("dual pane table column delete preserves remote pane selection on duplicate and pipe-less rows", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			initial string
			delWord string
		}{
			{"duplicate cells", "| h1 | h2 |\n| --- | --- |\n| one | one |", "h2"},
			{"pipe-less table", "h1 | h2\n--- | ---\none | two", "two"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctrl, _, host, tt, _ := setupMarkdownEditorTester(t, tc.initial)
				tt.Resize(1280, 720)
				tt.Frame()

				pane1 := ctrl.Workspace().ActivePane
				ctrl.Dispatch(app.SplitPaneCmd{
					AtPane:   pane1,
					Axis:     workspace.AxisHorizontal,
					ContentW: 1000,
					ContentH: 680,
				})
				tt.Frame()

				sess := ctrl.Session("doc.md")
				oneStart := sess.Buf.ByteToUTF16(strings.Index(tc.initial, "one"))
				oneEnd := sess.Buf.ByteToUTF16(strings.Index(tc.initial, "one") + len("one"))

				// 右窗格选中第一列 "one"。
				tt.ClickAt(myui.Point{X: 960, Y: 140})
				tt.Frame()
				p2Setter, _ := tt.TextInputState().Client.(myui.TextInputSelectionSetter)
				p2Setter.SetTextSelection(myui.TextInputRange{Start: oneStart, End: oneEnd})
				tt.Frame()

				// 左窗格进入第二列并点击表格工具栏「删除列」。
				tt.ClickAt(myui.Point{X: 420, Y: 140})
				tt.Frame()
				p1Setter, _ := tt.TextInputState().Client.(myui.TextInputSelectionSetter)
				delPos := sess.Buf.ByteToUTF16(strings.Index(tc.initial, tc.delWord))
				p1Setter.SetTextSelection(myui.TextInputRange{Start: delPos, End: delPos})
				tt.Frame()
				if err := tt.Click("删除列"); err != nil {
					t.Fatalf("click 删除列 in pane1 failed: %v", err)
				}
				host.flush(tt)

				// 切至右窗格核验选区仍完整保留在 "one"。
				tt.Resize(560, 600)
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
				sel := p2Live.Selection().Range
				got, _ := p2Live.TextForRange(sel)
				if got != "one" {
					t.Fatalf("%s: pane2 selection after pane1 delete col = %q (range=%+v), want \"one\" in %q", tc.name, got, sel, sess.Buf.String())
				}
				assertNoMyGoViolations(t, tt)
			})
		}
	})
}
