package markdown_test

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"cella/internal/core/text"
	"cella/internal/ext/markdown"
)

func parseDoc(src string) (*markdown.Engine, *markdown.Document) {
	eng := markdown.NewEngine()
	buf := text.NewBuffer(src)
	return eng, eng.Parse(buf.Snapshot())
}

func TestFrontmatterVariantsAndSetextDistinction(t *testing.T) {
	t.Run("dash closing and setext body", func(t *testing.T) {
		src := "---\ntitle: 测试\n---\n\n正文标题\n---\n\n一段正文"
		_, doc := parseDoc(src)
		if len(doc.Blocks) < 3 {
			t.Fatalf("blocks = %d, want >= 3", len(doc.Blocks))
		}
		if doc.Blocks[0].Kind != markdown.BlockFrontmatter {
			t.Fatalf("block[0].Kind = %v, want BlockFrontmatter", doc.Blocks[0].Kind)
		}
		if strings.TrimSpace(doc.Blocks[0].FrontmatterBody) != "title: 测试" {
			t.Fatalf("frontmatter body = %q", doc.Blocks[0].FrontmatterBody)
		}
		if doc.Blocks[1].Kind != markdown.BlockHeading || doc.Blocks[1].Level != 2 {
			t.Fatalf("block[1] = %+v, want Setext H2", doc.Blocks[1])
		}
		// Setext 标题范围必须完整包含下划线 `---`。
		gotHeadingSrc := src[doc.Blocks[1].Start:doc.Blocks[1].End]
		if gotHeadingSrc != "正文标题\n---" {
			t.Fatalf("Setext heading range slice = %q, want %q", gotHeadingSrc, "正文标题\n---")
		}
	})

	t.Run("dots closing keeps original buffer untouched", func(t *testing.T) {
		src := "---\ntags: [go]\n...\n\n# 标题"
		_, doc := parseDoc(src)
		if len(doc.Blocks) < 2 || doc.Blocks[0].Kind != markdown.BlockFrontmatter {
			t.Fatalf("expected Frontmatter with ... closing, blocks=%+v", doc.Blocks)
		}
		if got := src[doc.Blocks[0].Start:doc.Blocks[0].End]; !strings.HasSuffix(got, "...") {
			t.Fatalf("frontmatter slice = %q, expected original ... closing", got)
		}
		if doc.Blocks[1].Kind != markdown.BlockHeading || doc.Blocks[1].Level != 1 {
			t.Fatalf("block[1] = %+v, want H1", doc.Blocks[1])
		}
	})

	t.Run("UTF-8 BOM and TOML rejected as frontmatter", func(t *testing.T) {
		bomSrc := "\xef\xbb\xbf---\ntitle: bom\n---\n"
		_, doc := parseDoc(bomSrc)
		if len(doc.Blocks) > 0 && doc.Blocks[0].Kind == markdown.BlockFrontmatter {
			t.Fatalf("UTF-8 BOM must not be accepted as byte-0 frontmatter")
		}
		tomlSrc := "+++\ntitle = \"x\"\n+++\n"
		_, doc2 := parseDoc(tomlSrc)
		if len(doc2.Blocks) > 0 && doc2.Blocks[0].Kind == markdown.BlockFrontmatter {
			t.Fatalf("TOML +++ must not be accepted as YAML frontmatter")
		}
	})
}

func TestBlockRangeNormalizationLinkDefsAndDetails(t *testing.T) {
	src := strings.Join([]string{
		"# 标题 ###",
		"",
		"| 列1 | [[note\\|别名]] |",
		"| --- | --- |",
		"| 值1 | 值2 |",
		"",
		"> ",
		"",
		"> [!NOTE]",
		">",
		"> 提示正文",
		"",
		"[ref]: https://example.com \"示例\"",
		"",
		"<details>",
		"<summary>展开</summary>",
		"",
		"内部段落",
		"",
		"</details>",
	}, "\n")

	_, doc := parseDoc(src)

	// 1. ATX 闭合 ### 必须完整落入块范围。
	if doc.Blocks[0].Kind != markdown.BlockHeading || src[doc.Blocks[0].Start:doc.Blocks[0].End] != "# 标题 ###" {
		t.Fatalf("ATX heading range = %q, want %q", src[doc.Blocks[0].Start:doc.Blocks[0].End], "# 标题 ###")
	}

	// 2. 表格包含末尾 `|` 且单元格内 `[[note\|别名]]` 正确切分为 Wiki 双链。
	var tbl *markdown.Block
	for i := range doc.Blocks {
		if doc.Blocks[i].Kind == markdown.BlockTable {
			tbl = &doc.Blocks[i]
			break
		}
	}
	if tbl == nil {
		t.Fatal("table block missing")
	}
	if !strings.HasSuffix(src[tbl.Start:tbl.End], "|") {
		t.Fatalf("table range dropped trailing pipe: %q", src[tbl.Start:tbl.End])
	}
	if len(tbl.Rows) < 1 || len(tbl.Rows[0].Cells) < 2 {
		t.Fatalf("unexpected table header cells: %+v", tbl.Rows)
	}
	wikiCell := tbl.Rows[0].Cells[1]
	if wikiCell.Text != "别名" || len(wikiCell.Runs) == 0 || wikiCell.Runs[0].Style&markdown.StyleWikiLink == 0 || wikiCell.Runs[0].Target != "note" {
		t.Fatalf("table wikilink cell = %+v", wikiCell)
	}

	// 3. 空引用 > 有非零行范围，Alert 无 0 行空子段。
	var foundEmptyQuote, foundAlert, foundLinkDef, foundDetails bool
	for _, b := range doc.Blocks {
		switch b.Kind {
		case markdown.BlockQuote:
			if b.Alert == markdown.AlertNote {
				foundAlert = true
				for _, ch := range b.Children {
					if ch.Kind == markdown.BlockParagraph && ch.Inline.Text == "" {
						t.Fatalf("alert quote retained empty 0-line paragraph: %+v", b.Children)
					}
				}
			} else if strings.HasPrefix(src[b.Start:b.End], ">") {
				foundEmptyQuote = true
			}
		case markdown.BlockLinkDef:
			foundLinkDef = true
			if src[b.Start:b.End] != `[ref]: https://example.com "示例"` {
				t.Fatalf("link def slice = %q", src[b.Start:b.End])
			}
		case markdown.BlockDetails:
			foundDetails = true
			if b.Summary != "展开" || len(b.Children) != 1 {
				t.Fatalf("details block = %+v", b)
			}
		}
	}
	if !foundEmptyQuote || !foundAlert || !foundLinkDef || !foundDetails {
		t.Fatalf("missing normalized blocks: emptyQuote=%v alert=%v linkDef=%v details=%v",
			foundEmptyQuote, foundAlert, foundLinkDef, foundDetails)
	}
	if !strings.Contains(doc.LinkDefs, `[ref]: https://example.com "示例"`) {
		t.Fatalf("LinkDefs = %q", doc.LinkDefs)
	}
}

func TestWikiLinkEscapingAndSplitRecovery(t *testing.T) {
	src := "普通 \\[[不解析]] 与 [[目标#节|展示名]] 与 ![[pic.png]] 以及 [[ref]]\n\n[ref]: https://example.com"
	_, doc := parseDoc(src)
	p := doc.Blocks[0].Inline

	var wikis []string
	var embeds []string
	for _, r := range p.Runs {
		if r.Style&markdown.StyleWikiLink != 0 {
			wikis = append(wikis, r.Target+"#"+r.Anchor+"="+p.Text[r.Start:r.End])
		}
		if r.Style&markdown.StyleEmbed != 0 {
			embeds = append(embeds, r.Target)
		}
	}
	if !slices.Equal(wikis, []string{"目标#节=展示名", "ref#=ref"}) {
		t.Fatalf("wikis = %v, text=%q", wikis, p.Text)
	}
	if !slices.Equal(embeds, []string{"pic.png"}) {
		t.Fatalf("embeds = %v", embeds)
	}
	if !strings.Contains(p.Text, "[[不解析]]") {
		t.Fatalf("escaped wikilink should remain literal text, got %q", p.Text)
	}
}

func TestSourceMapMonotonicityAndIncrementalEquivalence(t *testing.T) {
	src := "# 中文😀标题\n\n测试 **粗体！** 与 `代码` 与 A &amp; B\n软换行行二\n\n> 嵌套 *斜体* 引用"
	buf := text.NewBuffer(src)
	eng := markdown.NewEngine()
	doc := eng.Parse(buf.Snapshot())

	// 校验每个正文块 SourceMap 单调且不越界。
	for _, b := range doc.Blocks {
		if b.Kind != markdown.BlockParagraph && b.Kind != markdown.BlockHeading {
			continue
		}
		prevSrc := -1
		for pos := 0; pos <= len(b.Inline.Text); {
			s := b.Inline.Map.SourceAt(pos)
			if s < prevSrc || s > b.End-b.Start {
				t.Fatalf("non-monotonic SourceAt(%d)=%d (prev=%d, blockLen=%d)", pos, s, prevSrc, b.End-b.Start)
			}
			prevSrc = s
			if pos == len(b.Inline.Text) {
				break
			}
			_, sz := utf8.DecodeRuneInString(b.Inline.Text[pos:])
			pos += sz
		}
		prevTxt := -1
		for off := 0; off <= b.End-b.Start; off++ {
			to := b.Inline.Map.TextAt(off, len(b.Inline.Text))
			if to < prevTxt || to > len(b.Inline.Text) {
				t.Fatalf("non-monotonic TextAt(%d)=%d (prev=%d)", off, to, prevTxt)
			}
			prevTxt = to
		}
	}

	// 连续增量编辑并与全量重建严格等价。
	edits := []text.Change{
		{Start: strings.Index(src, "粗体"), End: strings.Index(src, "粗体") + len("粗体"), Insert: "加粗"},
		{Start: 0, End: 0, Insert: "---\nk: v\n---\n\n"},
	}
	for _, ch := range edits {
		tx, err := text.ApplyChanges(buf, []text.Change{ch}, text.Caret(ch.Start), text.Caret(ch.Start+len(ch.Insert)), text.MergeNone, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		inc := eng.ApplyEdit(buf.Snapshot(), tx)
		full := markdown.NewEngine().Parse(buf.Snapshot())
		if len(inc.Blocks) != len(full.Blocks) || !slices.Equal(inc.BlockHashes, full.BlockHashes) || !slices.Equal(inc.Ranges, full.Ranges) {
			t.Fatalf("incremental != full:\ninc ranges=%v\nfull ranges=%v", inc.Ranges, full.Ranges)
		}
	}
}

func TestWincAlignedRevealAndIMEPreedit(t *testing.T) {
	t.Run("touched-only inline reveal and dormant mode", func(t *testing.T) {
		src := "前缀 **粗体** 与 *斜体* 后缀"
		_, doc := parseDoc(src)
		lf := doc.Leaves[0]

		// 休眠态：不揭露任何语法符号。
		dormant := markdown.RevealProse(src, lf, markdown.RevealOptions{Caret: strings.Index(src, "粗体"), Active: false})
		if dormant.Text != "前缀 粗体 与 斜体 后缀" {
			t.Fatalf("dormant text = %q", dormant.Text)
		}

		// 光标落入 **粗体**：仅显现 **，*斜体* 保持纯净渲染。
		rev := markdown.RevealProse(src, lf, markdown.RevealOptions{Caret: strings.Index(src, "粗体"), Active: true})
		if rev.Text != "前缀 **粗体** 与 斜体 后缀" {
			t.Fatalf("revealed bold text = %q", rev.Text)
		}

		// 嵌入 IME 组字：插入光标位置并标记 StylePreedit。
		revIME := markdown.RevealProse(src, lf, markdown.RevealOptions{
			Caret:   strings.Index(src, "粗体"),
			Preedit: "zhong",
			Active:  true,
		})
		if !strings.Contains(revIME.Text, "**zhong粗体**") {
			t.Fatalf("revealed IME text = %q", revIME.Text)
		}
		hasPreeditRun := false
		for _, r := range revIME.Runs {
			if r.Style&markdown.StylePreedit != 0 && revIME.Text[r.Start:r.End] == "zhong" {
				hasPreeditRun = true
			}
		}
		if !hasPreeditRun {
			t.Fatalf("missing StylePreedit run in %+v", revIME.Runs)
		}
	})

	t.Run("image reveal preserves image below syntax", func(t *testing.T) {
		src := "看图 ![示意图](assets/a.png)"
		_, doc := parseDoc(src)
		rev := markdown.RevealProse(src, doc.Leaves[0], markdown.RevealOptions{
			Caret:  strings.Index(src, "示意图"),
			Active: true,
		})
		if !strings.Contains(rev.Text, "![示意图](assets/a.png)\n"+markdown.ImageObjectRune) {
			t.Fatalf("image reveal text = %q", rev.Text)
		}
	})

	t.Run("code block reveals only caret fence line (Winc raw.rs)", func(t *testing.T) {
		src := "```go\nfmt.Println(1)\n```"
		_, doc := parseDoc(src)
		cb := doc.Blocks[0]
		if cb.Kind != markdown.BlockCode || len(cb.CodeLines) != 3 {
			t.Fatalf("code block = %+v", cb)
		}

		// 光标在代码正文行：首尾围栏均保持隐藏，避免点入代码时跳行。
		inBody := markdown.RevealCodeBlock(cb, cb.CodeLines[1].Start+2, true)
		if inBody.Lines[0].Visible || !inBody.Lines[1].Visible || inBody.Lines[2].Visible {
			t.Fatalf("body caret fence visibility = %+v, want [false true false]", inBody.Lines)
		}

		// 光标落在开围栏行：仅开围栏显现。
		onOpen := markdown.RevealCodeBlock(cb, 2, true)
		if !onOpen.Lines[0].Visible || !onOpen.Lines[1].Visible || onOpen.Lines[2].Visible {
			t.Fatalf("open fence visibility = %+v, want [true true false]", onOpen.Lines)
		}

		// 光标落在闭围栏行：仅闭围栏显现。
		onClose := markdown.RevealCodeBlock(cb, cb.CodeLines[2].Start+1, true)
		if onClose.Lines[0].Visible || !onClose.Lines[1].Visible || !onClose.Lines[2].Visible {
			t.Fatalf("close fence visibility = %+v, want [false true true]", onClose.Lines)
		}
	})
}

func TestDriftAndBasicEditReversibility(t *testing.T) {
	// 1. Drift 在后台解析滞后期间安全映射并钳制 UTF-8 字符边界。
	src := "你好世界\n\n第二段"
	buf := text.NewBuffer(src)
	_, doc := parseDoc(src)
	var drift markdown.Drift
	drift.Reset(doc.Revision)
	tx, err := text.ApplyChanges(buf, []text.Change{{Start: 0, End: 0, Insert: "前缀😀"}}, text.Caret(0), text.Caret(len("前缀😀")), text.MergeNone, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	drift.Push(tx)
	lf, ok := markdown.FindLeafAt(doc, &drift, buf, buf.Len())
	if !ok || buf.Slice(lf.Start, lf.End) != "第二段" {
		t.Fatalf("drifted leaf = %+v (%q), want 第二段", lf, buf.Slice(lf.Start, lf.End))
	}

	// 2. 删净链接全部可见文字自动清除隐藏外壳，且撤销精确还原。
	linkSrc := "参考 [文档](https://example.com) 说明"
	lbuf := text.NewBuffer(linkSrc)
	lhist := text.NewHistory()
	_, ldoc := parseDoc(linkSrc)
	s0 := strings.Index(linkSrc, "文档")
	s1 := s0 + len("文档")
	changes, after := markdown.DeleteChanges(ldoc, nil, lbuf, text.Selection{Anchor: s0, Head: s1}, false)
	ltx, err := text.ApplyChanges(lbuf, changes, text.Selection{Anchor: s0, Head: s1}, after, text.MergeNone, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	lhist.Push(ltx)
	if got := lbuf.String(); got != "参考  说明" {
		t.Fatalf("after deleting link label = %q, want %q", got, "参考  说明")
	}
	if _, _, ok := lhist.Undo(lbuf); !ok || lbuf.String() != linkSrc {
		t.Fatalf("undo failed: %q", lbuf.String())
	}

	// 3. 围栏首行后退格保护：不破坏开围栏换行。
	codeSrc := "```go\nx := 1\n```"
	cbuf := text.NewBuffer(codeSrc)
	_, cdoc := parseDoc(codeSrc)
	bodyStart := strings.Index(codeSrc, "x := 1")
	delCh, _ := markdown.DeleteChanges(cdoc, nil, cbuf, text.Caret(bodyStart), false)
	if len(delCh) != 0 {
		t.Fatalf("expected fenced code line-1 backspace guard, got changes=%+v", delCh)
	}

	// 4. 块间空行输入自动补齐分隔换行并可撤销还原。
	blankSrc := "第一段\n\n\n第二段"
	bbuf := text.NewBuffer(blankSrc)
	bhist := text.NewHistory()
	_, bdoc := parseDoc(blankSrc)
	blankPos := strings.Index(blankSrc, "\n\n\n") + 2
	insCh, insAfter := markdown.InsertTextChanges(bdoc, nil, bbuf, text.Caret(blankPos), "新段", false)
	btx, err := text.ApplyChanges(bbuf, insCh, text.Caret(blankPos), insAfter, text.MergeNone, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bhist.Push(btx)
	if got := bbuf.String(); got != "第一段\n\n新段\n\n第二段" {
		t.Fatalf("blank line padded insert = %q, want %q", got, "第一段\n\n新段\n\n第二段")
	}
	if _, _, ok := bhist.Undo(bbuf); !ok || bbuf.String() != blankSrc {
		t.Fatalf("blank line undo = %q, want %q", bbuf.String(), blankSrc)
	}
}

func TestWincEmptyItemsBlankSlotsAndFrontmatterPairs(t *testing.T) {
	t.Run("bare marker vs empty list item vs bare task vs empty sublist", func(t *testing.T) {
		// 1. 裸 `-`（无空格）：Bare=true，保留原文 `-` 贴左渲染，不画圆点。
		_, docBare := parseDoc("-")
		if len(docBare.Blocks) != 1 || docBare.Blocks[0].Kind != markdown.BlockList || !docBare.Blocks[0].Items[0].Bare {
			t.Fatalf("bare `-` = %+v, want Bare=true", docBare.Blocks)
		}

		// 2. 有效空列表项 `- `（有空格）：Bare=false，合成空锚点段落 2..2，杜绝双重记号 `• - `。
		_, docEmpty := parseDoc("- ")
		if len(docEmpty.Blocks) != 1 || docEmpty.Blocks[0].Kind != markdown.BlockList {
			t.Fatalf("`- ` blocks = %+v", docEmpty.Blocks)
		}
		it := docEmpty.Blocks[0].Items[0]
		if it.Bare || len(it.Blocks) != 1 || it.Blocks[0].Start != 2 || it.Blocks[0].End != 2 || it.Blocks[0].Inline.Text != "" {
			t.Fatalf("`- ` item = %+v, want non-bare empty anchor at 2..2", it)
		}

		// 3. 空列表项后追加空格 `-   `：多余空格保留在段落内容中，光标随空格前进。
		_, docSpaces := parseDoc("-   ")
		itSp := docSpaces.Blocks[0].Items[0]
		if itSp.Bare || len(itSp.Blocks) != 1 || itSp.Blocks[0].Inline.Text != "  " {
			t.Fatalf("`-   ` item = %+v, want 2 trailing spaces in paragraph", itSp)
		}

		// 4. 裸任务项 `- [ ] `（尚无正文）：升级为 Task != nil + 空锚点，避免被 GFM 降级成普通圆点。
		_, docTask := parseDoc("- [ ] ")
		itTask := docTask.Blocks[0].Items[0]
		if itTask.Bare || itTask.Task == nil || *itTask.Task || itTask.TaskSource != 2 {
			t.Fatalf("`- [ ] ` item = %+v, want unchecked task at offset 2", itTask)
		}

		// 5. `- parent\n  -` 避免被 CommonMark 误判为 Setext H2，还原为父段 + 裸子项。
		_, docSub := parseDoc("- parent\n  -")
		subIt := docSub.Blocks[0].Items[0]
		if len(subIt.Blocks) != 2 || subIt.Blocks[0].Kind != markdown.BlockParagraph || subIt.Blocks[1].Kind != markdown.BlockList || !subIt.Blocks[1].Items[0].Bare {
			t.Fatalf("`- parent\\n  -` blocks = %+v, want para + bare sublist", subIt.Blocks)
		}

		// 5b. Tab 缩进空子项回归（`- 测试\n  - `、`1. 测试\n   1. `、`* 测试\n  * `、`+ 测试\n  + `、三级嵌套与引用内 Setext）：
		//     必须还原为非裸子列表（Bare=false + 空锚点），且外层容器 End 完整覆盖子项尾部，避免视图误判为文末空行。
		for _, tc := range []struct {
			name    string
			src     string
			ordered bool
		}{
			{"dash space sublist", "- 测试\n  - ", false},
			{"ordered space sublist", "1. 测试\n   1. ", true},
			{"star space sublist", "* 测试\n  * ", false},
			{"plus space sublist", "+ 测试\n  + ", false},
		} {
			_, d := parseDoc(tc.src)
			if len(d.Blocks) != 1 || d.Blocks[0].Kind != markdown.BlockList {
				t.Fatalf("%s: blocks = %+v", tc.name, d.Blocks)
			}
			if d.Blocks[0].End != len(tc.src) {
				t.Fatalf("%s: outer list End = %d, want %d", tc.name, d.Blocks[0].End, len(tc.src))
			}
			it0 := d.Blocks[0].Items[0]
			if it0.End != len(tc.src) {
				t.Fatalf("%s: outer item End = %d, want %d", tc.name, it0.End, len(tc.src))
			}
			if len(it0.Blocks) != 2 || it0.Blocks[0].Kind != markdown.BlockParagraph || it0.Blocks[1].Kind != markdown.BlockList {
				t.Fatalf("%s: item blocks = %+v, want [Para, List]", tc.name, it0.Blocks)
			}
			subList := it0.Blocks[1]
			if subList.Ordered != tc.ordered || len(subList.Items) != 1 || subList.Items[0].Bare {
				t.Fatalf("%s: subList = %+v, want non-bare nested list (ordered=%v)", tc.name, subList, tc.ordered)
			}
			subPara := subList.Items[0].Blocks[0]
			if subPara.Start != len(tc.src) || subPara.End != len(tc.src) || subPara.Inline.Text != "" {
				t.Fatalf("%s: subPara = %+v, want empty anchor at %d", tc.name, subPara, len(tc.src))
			}
		}
		// 三级嵌套空子项、有序三级嵌套、插入在已有子项上方的空子项、带多余空格、引用内 Setext 与 ATX+分隔线边界。
		src3 := "- 测试\n  - 子\n    - "
		if _, d3 := parseDoc(src3); len(d3.Blocks) != 1 || d3.Blocks[0].End != len(src3) {
			t.Fatalf("3-level empty sublist outer End = %d, want %d", d3.Blocks[0].End, len(src3))
		}
		srcOrd3 := "1. 测试\n   1. 子\n      1. "
		if _, dO3 := parseDoc(srcOrd3); len(dO3.Blocks) != 1 || dO3.Blocks[0].End != len(srcOrd3) {
			t.Fatalf("3-level ordered empty sublist outer End = %d, want %d", dO3.Blocks[0].End, len(srcOrd3))
		} else {
			mid := dO3.Blocks[0].Items[0].Blocks[1].Items[0]
			if len(mid.Blocks) != 2 || mid.Blocks[1].Kind != markdown.BlockList || !mid.Blocks[1].Ordered || mid.Blocks[1].Items[0].Bare {
				t.Fatalf("3-level ordered mid item blocks = %+v, want [Para, ordered subList]", mid.Blocks)
			}
		}
		srcMid := "- 第一\n  - \n  - 子2"
		if _, dMid := parseDoc(srcMid); len(dMid.Blocks) != 1 || len(dMid.Blocks[0].Items[0].Blocks) != 2 {
			t.Fatalf("empty child above sibling = %+v, want [Para, merged 2-item subList]", dMid.Blocks)
		} else if sub := dMid.Blocks[0].Items[0].Blocks[1]; sub.Kind != markdown.BlockList || len(sub.Items) != 2 || sub.Items[0].Bare {
			t.Fatalf("merged sublist = %+v, want 2 items with non-bare first", sub)
		}
		srcSubSp := "- 测试\n  -   "
		if _, dSp := parseDoc(srcSubSp); len(dSp.Blocks) != 1 || dSp.Blocks[0].End != len(srcSubSp) {
			t.Fatalf("sublist extra spaces outer End = %d, want %d", dSp.Blocks[0].End, len(srcSubSp))
		} else if p := dSp.Blocks[0].Items[0].Blocks[1].Items[0].Blocks[0]; p.Inline.Text != "  " {
			t.Fatalf("sublist extra spaces text = %q, want %q", p.Inline.Text, "  ")
		}
		srcQSub := "> - 测试\n>   - "
		if _, dQS := parseDoc(srcQSub); len(dQS.Blocks) != 1 || dQS.Blocks[0].End != len(srcQSub) {
			t.Fatalf("quote nested empty sublist End = %d, want %d", dQS.Blocks[0].End, len(srcQSub))
		}
		srcQ := "> 标题\n> ---"
		if _, dQ := parseDoc(srcQ); len(dQ.Blocks) != 1 || dQ.Blocks[0].End != len(srcQ) {
			t.Fatalf("quote Setext End = %d, want %d", dQ.Blocks[0].End, len(srcQ))
		}
		srcQATX := "> ## 标题\n> ---"
		if _, dQA := parseDoc(srcQATX); len(dQA.Blocks) != 1 || len(dQA.Blocks[0].Children) != 2 ||
			dQA.Blocks[0].Children[0].Kind != markdown.BlockHeading || dQA.Blocks[0].Children[1].Kind != markdown.BlockRule {
			t.Fatalf("quote ATX + rule = %+v, want [Heading, Rule]", dQA.Blocks)
		}

		// 6. 裸 `#` 与裸 `>` 保持普通段落，带空格后才转为标题与引用。
		_, docHash := parseDoc("#")
		if docHash.Blocks[0].Kind != markdown.BlockParagraph {
			t.Fatalf("bare `#` kind = %v, want Paragraph", docHash.Blocks[0].Kind)
		}
		_, docHashSp := parseDoc("# ")
		if docHashSp.Blocks[0].Kind != markdown.BlockHeading || docHashSp.Blocks[0].Level != 1 {
			t.Fatalf("`# ` = %+v, want H1", docHashSp.Blocks[0])
		}
		_, docGt := parseDoc(">")
		if docGt.Blocks[0].Kind != markdown.BlockParagraph {
			t.Fatalf("bare `>` kind = %v, want Paragraph", docGt.Blocks[0].Kind)
		}
		_, docGtSp := parseDoc("> ")
		if docGtSp.Blocks[0].Kind != markdown.BlockQuote || len(docGtSp.Blocks[0].Children) != 1 {
			t.Fatalf("`> ` = %+v, want Quote with anchor child", docGtSp.Blocks[0])
		}
	})

	t.Run("trailing blank line slot at EOF and list split on double blank", func(t *testing.T) {
		_, doc := parseDoc("# Hello\n\n")
		if len(doc.Blocks) != 2 || doc.Blocks[0].Kind != markdown.BlockHeading || doc.Blocks[1].Kind != markdown.BlockBlankLine || doc.Blocks[1].Start != 9 {
			t.Fatalf("`# Hello\\n\\n` blocks = %+v, want [Heading, BlankLine@9]", doc.Blocks)
		}

		// 有序列表隔 2 条空行拆段并保持序号接续。
		_, docSplit := parseDoc("1. 一\n\n\n2. 二")
		if len(docSplit.Blocks) != 3 ||
			docSplit.Blocks[0].Kind != markdown.BlockList ||
			docSplit.Blocks[1].Kind != markdown.BlockBlankLine ||
			docSplit.Blocks[2].Kind != markdown.BlockList ||
			docSplit.Blocks[2].StartNumber != 2 {
			t.Fatalf("split ordered list = %+v, want [List(1), BlankLine, List(2)]", docSplit.Blocks)
		}
	})

	t.Run("frontmatter properties (scalar, inline array, multiline list) vs nested YAML", func(t *testing.T) {
		_, docSimple := parseDoc("---\ntitle: \"Cella\"\nauthor: Lynx\ntags:\n  - 知识库\n  - MyGo\naliases: [笔记, \"本地优先\"]\n---\n\n正文")
		props := docSimple.Blocks[0].FrontProps
		if len(props) != 4 ||
			props[0].Key != "title" || props[0].Value != "Cella" || props[0].IsList ||
			props[1].Key != "author" || props[1].Value != "Lynx" || props[1].IsList ||
			props[2].Key != "tags" || !props[2].IsList || len(props[2].Items) != 2 || props[2].Items[0] != "知识库" || props[2].Items[1] != "MyGo" ||
			props[3].Key != "aliases" || !props[3].IsList || len(props[3].Items) != 2 || props[3].Items[1] != "本地优先" {
			t.Fatalf("FrontProps = %+v", props)
		}
		_, docNested := parseDoc("---\nmeta:\n  nested: 1\n---\n\n正文")
		if docNested.Blocks[0].FrontProps != nil {
			t.Fatalf("nested YAML FrontProps = %+v, want nil", docNested.Blocks[0].FrontProps)
		}
	})

	t.Run("reveal trailing spaces advances caret", func(t *testing.T) {
		src := "hello "
		_, doc := parseDoc(src)
		rev := markdown.RevealProse(src, doc.Leaves[0], markdown.RevealOptions{Caret: len(src), Active: true})
		if rev.Text != "hello " {
			t.Fatalf("trailing space reveal = %q, want %q", rev.Text, "hello ")
		}
	})
}

func TestWincStructuredEditingEnterBackspaceTabFormatAndTables(t *testing.T) {
	applyEnter := func(src string, caret int, shift, cmd, alt bool) (string, text.Selection, bool) {
		buf := text.NewBuffer(src)
		_, doc := parseDoc(src)
		res := markdown.EnterChanges(doc, nil, buf, text.Caret(caret), shift, cmd, alt)
		if len(res.Changes) > 0 {
			if _, err := text.ApplyChanges(buf, res.Changes, text.Caret(caret), res.AfterSel, text.MergeNone, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		return buf.String(), res.AfterSel, res.SoftBreak
	}

	// 1. 段落与标题回车（新段落 \n\n、标题行首下移、智能续行拆分、Shift+Enter 段内换行）。
	if got, sel, _ := applyEnter("# Hello", 7, false, false, false); got != "# Hello\n\n" || sel.Head != 9 {
		t.Fatalf("heading EOL enter = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("# Hello", 2, false, false, false); got != "\n# Hello" || sel.Head != 3 {
		t.Fatalf("heading start enter = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("第一段", len("第一段"), false, false, false); got != "第一段\n\n" || sel.Head != len("第一段\n\n") {
		t.Fatalf("para EOL enter = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("a\nb", 1, false, false, false); got != "a\n\nb" || sel.Head != 3 {
		t.Fatalf("para smart split = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, soft := applyEnter("- item", 6, true, false, false); got != "- item\n  " || sel.Head != 9 || !soft {
		t.Fatalf("list Shift+Enter = %q (caret=%d, soft=%v)", got, sel.Head, soft)
	}

	// 2. 列表延续、嵌套退出、顶层退出、有序列表重排与子项缩进同步调整。
	if got, sel, _ := applyEnter("- 第一项", len("- 第一项"), false, false, false); got != "- 第一项\n- " || sel.Head != len(got) {
		t.Fatalf("unordered list enter = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("- a\n  - ", len("- a\n  - "), false, false, false); got != "- a\n- " || sel.Head != len(got) {
		t.Fatalf("empty nested list enter = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("- a\n- ", len("- a\n- "), false, false, false); got != "- a\n\n" || sel.Head != len(got) {
		t.Fatalf("empty top list enter = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("9. a\n10. b\n    sub", 4, false, false, false); got != "9. a\n10. \n11. b\n    sub" || sel.Head != 9 {
		t.Fatalf("ordered renumber = %q (caret=%d)", got, sel.Head)
	}
	if got, sel, _ := applyEnter("8. a\n9. b\n   sub", 4, false, false, false); got != "8. a\n9. \n10. b\n    sub" || sel.Head != 8 {
		t.Fatalf("ordered digit width child shift = %q (caret=%d)", got, sel.Head)
	}
	if got, _, _ := applyEnter("- [x] 完成", len("- [x] 完成"), false, false, false); got != "- [x] 完成\n- [ ] " {
		t.Fatalf("task list enter = %q", got)
	}

	// 3. 引用延续与空引用退出（吞掉冗余 `>` 分隔行）。
	if got, _, _ := applyEnter("> 引用", len("> 引用"), false, false, false); got != "> 引用\n>\n> " {
		t.Fatalf("quote enter = %q", got)
	}
	if got, _, _ := applyEnter("> 引用\n>\n> ", len("> 引用\n>\n> "), false, false, false); got != "> 引用\n\n" {
		t.Fatalf("empty quote exit with gap cleanup = %q", got)
	}

	// 4. 围栏自动闭合（Enter 补全与第 3 个反引号即时补全）及 Cmd+Enter 逃出代码块 / 切换待办。
	if got, sel, _ := applyEnter("```go", 5, false, false, false); got != "```go\n\n```" || sel.Head != 6 {
		t.Fatalf("fence enter complete = %q (caret=%d)", got, sel.Head)
	}
	bufFence := text.NewBuffer("``")
	_, docFence := parseDoc("``")
	chF, selF, okF := markdown.AutoCloseFenceChanges(docFence, nil, bufFence, text.Caret(2), "`", false)
	if !okF {
		t.Fatal("expected AutoCloseFenceChanges on 3rd backtick")
	}
	_, _ = text.ApplyChanges(bufFence, chF, text.Caret(2), selF, text.MergeNone, time.Now())
	if bufFence.String() != "```\n```" || selF.Head != 3 {
		t.Fatalf("3rd backtick auto-close = %q (caret=%d)", bufFence.String(), selF.Head)
	}
	if got, sel, _ := applyEnter("```go\nx := 1\n```", 7, false, true, false); got != "```go\nx := 1\n```\n\n" || sel.Head != len(got) {
		t.Fatalf("Cmd+Enter leave fenced = %q (caret=%d)", got, sel.Head)
	}
	if got, _, _ := applyEnter("- [ ] 任务", 4, false, true, false); got != "- [x] 任务" {
		t.Fatalf("Cmd+Enter toggle task = %q", got)
	}

	// 5. 空格触发任务与中文全角简写。
	for _, tc := range []struct{ before, want string }{
		{"[]", "- [ ] "},
		{"[x]", "- [x] "},
		{"【】", "- [ ] "},
		{"》", "> "},
		{"1。", "1. "},
		{"2）", "2) "},
	} {
		b := text.NewBuffer(tc.before)
		_, d := parseDoc(tc.before)
		ch, aSel, ok := markdown.SpaceShorthandChanges(d, nil, b, text.Caret(len(tc.before)))
		if !ok {
			t.Fatalf("shorthand %q not triggered", tc.before)
		}
		_, _ = text.ApplyChanges(b, ch, text.Caret(len(tc.before)), aSel, text.MergeNone, time.Now())
		if b.String() != tc.want {
			t.Fatalf("shorthand %q -> %q, want %q", tc.before, b.String(), tc.want)
		}
	}

	// 6. 退格与前向删除（标题/任务/列表/引用按层剥离、段落一步合并、围栏保护、列表重连）。
	applyDel := func(src string, caret int, forward bool) (string, text.Selection) {
		b := text.NewBuffer(src)
		_, d := parseDoc(src)
		ch, aSel := markdown.DeleteChanges(d, nil, b, text.Caret(caret), forward)
		if len(ch) > 0 {
			_, _ = text.ApplyChanges(b, ch, text.Caret(caret), aSel, text.MergeNone, time.Now())
		}
		return b.String(), aSel
	}
	if got, sel := applyDel("# 标题", 2, false); got != "标题" || sel.Head != 0 {
		t.Fatalf("heading backspace = %q (caret=%d)", got, sel.Head)
	}
	if got, sel := applyDel("- [ ] 任务", 6, false); got != "- 任务" || sel.Head != 2 {
		t.Fatalf("task backspace = %q (caret=%d)", got, sel.Head)
	}
	if got, sel := applyDel("- a\n- ", 6, false); got != "- a\n\n" || sel.Head != 5 {
		t.Fatalf("empty list exit backspace = %q (caret=%d)", got, sel.Head)
	}
	if got, sel := applyDel("- a\n\n", 5, false); got != "- a" || sel.Head != 3 {
		t.Fatalf("EOF blank backspace = %q (caret=%d)", got, sel.Head)
	}
	if got, sel := applyDel("a\n\nb", 3, false); got != "ab" || sel.Head != 1 {
		t.Fatalf("para merge backspace = %q (caret=%d)", got, sel.Head)
	}
	if got, sel := applyDel("a\n\nb", 1, true); got != "ab" || sel.Head != 1 {
		t.Fatalf("para merge forward delete = %q (caret=%d)", got, sel.Head)
	}
	if got, sel := applyDel("```\ncode\n```\n\nnext", 14, false); got != "```\ncode\n```\n\nnext" || sel.Head != 8 {
		t.Fatalf("backspace after code block = %q (caret=%d), want caret at code end 8", got, sel.Head)
	}

	// 7. Tab / Shift+Tab 列表缩进与反缩进（含子项跟随、跨段落不误缩进新列表首项）。
	tabSrc := "- a\n- b\n  - c"
	tBuf := text.NewBuffer(tabSrc)
	_, tDoc := parseDoc(tabSrc)
	tCh, tSel, okT := markdown.TabChanges(tDoc, nil, tBuf, text.Caret(7), false)
	if !okT {
		t.Fatal("TabChanges failed on list item")
	}
	_, _ = text.ApplyChanges(tBuf, tCh, text.Caret(7), tSel, text.MergeNone, time.Now())
	if tBuf.String() != "- a\n  - b\n    - c" {
		t.Fatalf("Tab list indent = %q", tBuf.String())
	}
	// 新列表首项上方隔着正文段落时，按 Tab 不应跨段借用旧列表缩进。
	sepSrc := "- old\n\npara\n\n- new"
	sepBuf := text.NewBuffer(sepSrc)
	_, sepDoc := parseDoc(sepSrc)
	sepCh, _, sepOK := markdown.TabChanges(sepDoc, nil, sepBuf, text.Caret(len(sepSrc)), false)
	if !sepOK || len(sepCh) != 0 {
		t.Fatalf("Tab on first item of separated list = changes=%+v ok=%v, want no-op", sepCh, sepOK)
	}

	// 8. 格式化切换（⌘B / ⌘I / ⌘K）与表格 Tab / Enter 步进与续行。
	fBuf := text.NewBuffer("hello world")
	fCh, fSel, okF2 := markdown.FormatToggleChanges(fBuf, text.Selection{Anchor: 6, Head: 11}, "**")
	if !okF2 {
		t.Fatal("FormatToggleChanges failed")
	}
	_, _ = text.ApplyChanges(fBuf, fCh, text.Selection{Anchor: 6, Head: 11}, fSel, text.MergeNone, time.Now())
	if fBuf.String() != "hello **world**" {
		t.Fatalf("bold toggle = %q", fBuf.String())
	}
	// 再次切换移除粗体。
	fCh2, fSel2, _ := markdown.FormatToggleChanges(fBuf, fSel, "**")
	_, _ = text.ApplyChanges(fBuf, fCh2, fSel, fSel2, text.MergeNone, time.Now())
	if fBuf.String() != "hello world" {
		t.Fatalf("bold untoggle = %q", fBuf.String())
	}

	tblSrc := "| A | B |\n| --- | --- |\n| 1 | 2 |"
	if got, sel, _ := applyEnter(tblSrc, strings.Index(tblSrc, "1"), false, false, false); !strings.HasSuffix(got, "\n|  |  |") || sel.Head <= len(tblSrc) {
		t.Fatalf("table last-row Enter = %q (caret=%d)", got, sel.Head)
	}

	// 9. 表格单元格首尾空格边距规则（对齐 Winc table.rs::cell_content）。
	if s0, e0, empty := markdown.TableCellVisibleRange(" 标题 ", 0); empty || s0 != 1 || e0 != 7 {
		t.Fatalf("pad boundary caret = (%d,%d,%v), want (1,7,false)", s0, e0, empty)
	}
	if s0, e0, empty := markdown.TableCellVisibleRange(" 标题  ", 8); empty || s0 != 1 || e0 != 8 {
		t.Fatalf("trailing typed space = (%d,%d,%v), want (1,8,false)", s0, e0, empty)
	}
	if s0, e0, empty := markdown.TableCellVisibleRange("  标题 ", 2); empty || s0 != 1 || e0 != 8 {
		t.Fatalf("leading typed space = (%d,%d,%v), want (1,8,false)", s0, e0, empty)
	}
	if s0, e0, empty := markdown.TableCellVisibleRange("  ", 1); !empty || s0 != 1 || e0 != 1 {
		t.Fatalf("empty cell anchor = (%d,%d,%v), want (1,1,true)", s0, e0, empty)
	}
	if s0, e0, empty := markdown.TableCellVisibleRange("    ", 3); empty || s0 != 1 || e0 != 3 {
		t.Fatalf("empty cell extra spaces = (%d,%d,%v), want (1,3,false)", s0, e0, empty)
	}
}

func TestTableColumnsAlignAndDelete(t *testing.T) {
	tbl := "| 名称 | 数值 |\n| ---- | :---: |\n| Alpha | 10 |"

	// 1. 合法单元格上下文识别（分隔行返回 false，表头/数据行返回准确行列与对齐）。
	if _, ok := markdown.TableCellContext(tbl, strings.Index(tbl, "----")); ok {
		t.Fatal("expected delimiter row not to produce table cell context")
	}
	meta, ok := markdown.TableCellContext(tbl, strings.Index(tbl, "10"))
	if !ok || meta.Row != 2 || meta.Col != 1 || meta.Cols != 2 || meta.Align != markdown.AlignCenter {
		t.Fatalf("TableCellContext on col 1 = %+v (ok=%v)", meta, ok)
	}

	// 2. 右侧插入列、切换对齐（保留连字符数与空白）、再次清除对齐与删除列。
	withCol, caret, ok := markdown.TableChange(tbl, strings.Index(tbl, "Alpha"), markdown.TableColRight)
	if !ok {
		t.Fatal("TableColRight failed")
	}
	wantCol := "| 名称 |  | 数值 |\n| ---- | --- | :---: |\n| Alpha |  | 10 |"
	if withCol != wantCol {
		t.Fatalf("TableColRight =\n%s\nwant:\n%s", withCol, wantCol)
	}
	if m2, ok := markdown.TableCellContext(withCol, caret); !ok || m2.Row != 2 || m2.Col != 1 || m2.Cols != 3 {
		t.Fatalf("caret after TableColRight = %+v (ok=%v)", m2, ok)
	}

	aligned, _, ok := markdown.TableChange(tbl, strings.Index(tbl, "Alpha"), markdown.TableAlignRight)
	if !ok || !strings.Contains(aligned, "| ----: | :---: |") {
		t.Fatalf("TableAlignRight failed: %q (ok=%v)", aligned, ok)
	}
	cleared, _, ok := markdown.TableChange(aligned, strings.Index(aligned, "Alpha"), markdown.TableAlignNone)
	if !ok || !strings.Contains(cleared, "| ---- | :---: |") {
		t.Fatalf("TableAlignNone failed: %q (ok=%v)", cleared, ok)
	}

	deletedCol, _, ok := markdown.TableChange(withCol, caret, markdown.TableDeleteCol)
	if !ok || deletedCol != tbl {
		t.Fatalf("TableDeleteCol roundtrip =\n%s\nwant:\n%s", deletedCol, tbl)
	}

	// 单列表格不允许继续删除列。
	singleCol := "| 唯一 |\n| --- |\n| 值 |"
	if _, _, ok := markdown.TableChange(singleCol, strings.Index(singleCol, "值"), markdown.TableDeleteCol); ok {
		t.Fatal("expected TableDeleteCol on 1-column table to be rejected")
	}

	// 3. 删除整张表格（含引用块内尾随空行保留逻辑，避免破坏后续引用结构）。
	doc := "前文\n\n" + tbl + "\n\n后文"
	tStart := strings.Index(doc, tbl)
	tEnd := tStart + len(tbl)
	ds, de, nc, ok := markdown.TableDeleteRange(doc, tStart, tEnd)
	if !ok {
		t.Fatal("TableDeleteRange failed on top-level table")
	}
	afterDel := doc[:ds] + doc[de:]
	if afterDel != "前文\n\n后文" || nc != len("前文\n\n") {
		t.Fatalf("after TableDeleteRange = %q (caret=%d)", afterDel, nc)
	}

	quoted := "> | A | B |\n> | --- | --- |\n> | 1 | 2 |\n> 后续引用"
	qEnd := strings.Index(quoted, "\n> 后续引用")
	qs, qe, _, ok := markdown.TableDeleteRange(quoted, 0, qEnd)
	if !ok {
		t.Fatal("TableDeleteRange failed on quoted table")
	}
	if got := quoted[:qs] + quoted[qe:]; got != "> 后续引用" {
		t.Fatalf("quoted table delete = %q, want %q", got, "> 后续引用")
	}
	// 当解析器给出的 start 跳过首行 `> ` 落在 `|` 时，仍应吸收首行前缀，不残留 `> > 后续引用`。
	qs2, qe2, _, ok := markdown.TableDeleteRange(quoted, 2, qEnd)
	if !ok {
		t.Fatal("TableDeleteRange with prefixed offset failed")
	}
	if got := quoted[:qs2] + quoted[qe2:]; got != "> 后续引用" {
		t.Fatalf("quoted table delete from offset 2 = %q, want %q", got, "> 后续引用")
	}

	// 4. 列表缩进内表格改写保留行首缩进、跨列未闭合 `$` 不吞列、无尾竖线反斜杠不转义新竖线。
	indented := "  | A | B |\n  | --- | --- |\n  | 1 | 2 |"
	alignedInd, _, ok := markdown.TableChange(indented, strings.Index(indented, "1"), markdown.TableAlignRight)
	if !ok || !strings.Contains(alignedInd, "\n  | ---: | --- |") {
		t.Fatalf("indented table align lost indentation: %q (ok=%v)", alignedInd, ok)
	}
	mathCross := "| $a | b$ |\n| --- | --- |\n| 1 | 2 |"
	delMath, _, ok := markdown.TableChange(mathCross, strings.Index(mathCross, "2"), markdown.TableDeleteCol)
	if !ok || !strings.HasPrefix(delMath, "| $a |\n| --- |\n| 1 |") {
		t.Fatalf("cross-column $ TableDeleteCol corrupted columns: %q (ok=%v)", delMath, ok)
	}
	unpipedBS := "a | b\\\n--- | ---\n1 | 2"
	addedBS, _, ok := markdown.TableChange(unpipedBS, strings.Index(unpipedBS, "2"), markdown.TableColRight)
	if !ok || strings.Contains(addedBS, `b\|`) {
		t.Fatalf("unpiped trailing backslash escaped new pipe: %q (ok=%v)", addedBS, ok)
	}

	// 无边界竖线的合法 GFM 表格：首列左插与末列右插必须自动补齐边界竖线，保持各行列数一致且光标落在新空列。
	pipeless := "A | B\n--- | ---\nx | y"
	plRight, plRCaret, ok := markdown.TableChange(pipeless, strings.Index(pipeless, "y"), markdown.TableColRight)
	if !ok {
		t.Fatal("TableColRight on pipe-less table failed")
	}
	for i, ln := range strings.Split(plRight, "\n") {
		if got := len(markdown.SplitTableCellsForCols(ln, 3)); got != 3 {
			t.Fatalf("pipe-less TableColRight row %d parsed %d cols (want 3): %q", i, got, plRight)
		}
	}
	if m, ok := markdown.TableCellContext(plRight, plRCaret); !ok || m.Row != 2 || m.Col != 2 || m.Cols != 3 {
		t.Fatalf("pipe-less TableColRight caret meta = %+v (ok=%v), want Row=2 Col=2 Cols=3", m, ok)
	}
	plLeft, plLCaret, ok := markdown.TableChange(pipeless, strings.Index(pipeless, "x"), markdown.TableColLeft)
	if !ok {
		t.Fatal("TableColLeft on pipe-less table failed")
	}
	for i, ln := range strings.Split(plLeft, "\n") {
		if got := len(markdown.SplitTableCellsForCols(ln, 3)); got != 3 {
			t.Fatalf("pipe-less TableColLeft row %d parsed %d cols (want 3): %q", i, got, plLeft)
		}
	}
	if m, ok := markdown.TableCellContext(plLeft, plLCaret); !ok || m.Row != 2 || m.Col != 0 || m.Cols != 3 {
		t.Fatalf("pipe-less TableColLeft caret meta = %+v (ok=%v), want Row=2 Col=0 Cols=3", m, ok)
	}

	// TableTextChanges 按行生成非重叠变更，使双窗格插入列后另一窗格对未改单元格 "two" 的选区经 MapOffset 保持不变。
	mapTbl := "| a | b |\n| --- | --- |\n| one | two |"
	twoStart := strings.Index(mapTbl, "two")
	twoEnd := twoStart + len("two")
	mapNext, _, ok := markdown.TableChange(mapTbl, strings.Index(mapTbl, "a"), markdown.TableColRight)
	if !ok {
		t.Fatal("TableColRight for MapOffset test failed")
	}
	lineChanges := markdown.TableTextChanges(0, mapTbl, mapNext)
	if len(lineChanges) != 3 {
		t.Fatalf("expected 3 per-line changes, got %d: %+v", len(lineChanges), lineChanges)
	}
	bufMap := text.NewBuffer(mapTbl)
	txMap, err := text.ApplyChanges(bufMap, lineChanges, text.Caret(0), text.Caret(0), text.MergeNone, time.Now())
	if err != nil {
		t.Fatalf("ApplyChanges failed: %v", err)
	}
	mappedStart := txMap.MapOffset(twoStart, false)
	mappedEnd := txMap.MapOffset(twoEnd, false)
	if got := bufMap.Slice(mappedStart, mappedEnd); got != "two" {
		t.Fatalf("mapped selection after col insert = [%d,%d) %q, want \"two\" in %q", mappedStart, mappedEnd, got, bufMap.String())
	}

	// TableChangeEdits 删列：即使两列文本相同（| one | one |）或无边界竖线缩为单列（one | two），
	// 也按精确列偏移生成独立变更，保留另一窗格在未删列上的选区。
	for _, tc := range []struct {
		name      string
		src       string
		delTarget string
		keepText  string
		keepNth   int
	}{
		{"duplicate cells delete col 1", "| a | a |\n| --- | --- |\n| one | one |", "a |", "one", 1},
		{"pipe-less delete col 1", "a | b\n--- | ---\none | two", "two", "one", 1},
		{"pipe-less delete col 0", "a | b\n--- | ---\none | two", "one", "two", 1},
	} {
		keepStart := strings.Index(tc.src, tc.keepText)
		if tc.keepNth == 2 {
			keepStart = strings.LastIndex(tc.src, tc.keepText)
		}
		keepEnd := keepStart + len(tc.keepText)
		delCaret := strings.LastIndex(tc.src, tc.delTarget)
		if tc.name == "pipe-less delete col 0" {
			delCaret = strings.Index(tc.src, tc.delTarget)
		}
		edits, _, ok := markdown.TableChangeEdits(0, tc.src, delCaret, markdown.TableDeleteCol)
		if !ok || len(edits) == 0 {
			t.Fatalf("%s: TableChangeEdits failed", tc.name)
		}
		b := text.NewBuffer(tc.src)
		tx, err := text.ApplyChanges(b, edits, text.Caret(0), text.Caret(0), text.MergeNone, time.Now())
		if err != nil {
			t.Fatalf("%s: ApplyChanges failed: %v", tc.name, err)
		}
		ms := tx.MapOffset(keepStart, true)
		me := tx.MapOffset(keepEnd, false)
		if got := b.Slice(ms, me); got != tc.keepText {
			t.Fatalf("%s: mapped selection = [%d,%d) %q, want %q in %q", tc.name, ms, me, got, tc.keepText, b.String())
		}
	}

	// 5. Markdown 图片链接格式化（路径编码与 alt 清洗）以及展开态独立图片 SourceMap 严格单调。
	if got := markdown.FormatImageLink("notes/sub/doc.md", "assets/my (1) %#?.png", "[alt]\\`a\nb"); got != "![alta b](../../assets/my%20%281%29%20%25%23%3F.png)" {
		t.Fatalf("FormatImageLink = %q", got)
	}
	if got := markdown.SanitizeImageAlt("[]\\`"); got != "image" {
		t.Fatalf("SanitizeImageAlt empty fallback = %q", got)
	}
	imgSrc := "![pic](assets/a.png)"
	revealed := markdown.RevealProse(imgSrc, markdown.LeafRange{Kind: markdown.LeafProse, Start: 0, End: len(imgSrc)}, markdown.RevealOptions{
		Caret:  3,
		Active: true,
	})
	for i := 1; i < len(revealed.Map); i++ {
		if revealed.Map[i].Source < revealed.Map[i-1].Source {
			t.Fatalf("revealed image SourceMap regressed at %d: %+v", i, revealed.Map)
		}
	}
}
