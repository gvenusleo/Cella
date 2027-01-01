package view

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"cella/internal/ext/markdown"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	pagePadX      float32 = 32
	pagePadTop    float32 = 28
	pagePadBottom float32 = 180

	// 以下间距与尺寸严格按 Winc winc-typeset/src/lib.rs 比例推导（base = theme.FontProse = 16）。
	paraGap            float32 = 16 // base * 1.0
	codePadX           float32 = 16 // base * 1.0
	codePadY           float32 = 16 // base * 1.0
	codeRadius         float32 = 6
	quoteBarW          float32 = 4  // round(base * 0.25)
	quotePadLeft       float32 = 16 // base * 1.0
	listIndentStep     float32 = 32 // base * 2.0
	listItemGap        float32 = 4  // base * 0.25 (LIST_GAP)
	taskBoxSize        float32 = 14 // round(base * 0.85)
	tableCellPadX      float32 = 11
	tableCellPadY      float32 = 7
	tableRadius        float32 = 6
	tableWrapMin       float32 = 140 // 对齐 Winc WRAP_MIN(10) * 14px，防止窄列挤成每行一两字
	tableMinColW       float32 = 48  // 空列最小可点击宽
	tableScrollBarRoom float32 = 12  // 对齐 Winc SCROLL_BAR_ROOM，为宽表底部水平滚动条预留空间
	tableFadeW         float32 = 24  // 宽表溢出边缘渐隐宽度
	ruleHeight         float32 = 24  // base * 1.5
	ruleThickness      float32 = 4   // round(base * 0.25)
	imageSlotH         float32 = 140
)

type shapeKind uint8

const (
	shapeFill shapeKind = iota
	shapeCodeCard
	shapeTopFill
	shapeBorder
	shapeCircleStroke
	shapeLine
	shapeCheckbox
	shapeChevron
	shapeBullet
	shapeImageBox
)

type laidShape struct {
	kind   shapeKind
	rect   ui.Rect // 相对顶层块左上角坐标
	x0, y0 float32
	x1, y1 float32
	radius float32
	width  float32
	color  s.Color
	color2 s.Color
	flag   bool   // checked 状态（Checkbox）或 collapsed 状态（Chevron）
	label  string // 图标文字 / 图片路径提示 / 语言徽标
}

// laidFragment 是统一承载正文段落、标题、列表项、表格单元格、代码行与源码行的最小可交互文本片段。
type laidFragment struct {
	x, y       float32 // 相对顶层块左上角坐标
	w, h       float32
	lineHeight float32
	layout     *ui.TextLayout
	spans      []ui.Span
	text       string
	srcMap     markdown.SourceMap
	docStart   int // 本片段首字节在 Buffer 中的绝对 UTF-8 偏移
	docEnd     int // 本片段末字节在 Buffer 中的绝对 UTF-8 偏移
	defColor   s.Color
	isFence    bool
	isPreedit  bool
	// 若片段处于组字替换选区状态，记录被虚拟隐藏的原选区范围以反向映射光标。
	hasReplacedGap bool
	gapOrigStart   int
	gapOrigEnd     int
	gapPreeditS    int // preedit 在 frag.text 中的字节起止
	gapPreeditE    int
}

// taskHitArea 记录任务复选框相对顶层块的命中热区，点击直接改写 `[ ]` / `[x]` 不强行激活编辑态。
type taskHitArea struct {
	rect    ui.Rect
	srcOff  int // `[` 在 Buffer 中的绝对偏移
	checked bool
}

// tableScroller 描述一个可独立横向滚动的表格视口与内容区间（对齐 Winc winc-typeset::Scroller）。
type tableScroller struct {
	key        int     // 稳定标识（该表格在文档中的起始字节偏移）
	viewRect   ui.Rect // 相对顶层块左上角：不含滚动条的表格裁切视口
	barRect    ui.Rect // 相对顶层块左上角：底部水平滚动条轨道
	contentW   float32 // 表格完整排版宽度（> viewRect.W）
	shapeStart int     // 属于该表格的 shapes[shapeStart:shapeEnd]
	shapeEnd   int
	fragStart  int // 属于该表格的 frags[fragStart:fragEnd]
	fragEnd    int
}

// laidBlock 保存一个顶层块的预整形文本片段、装饰几何、宽表滚动视口与交互热区。
type laidBlock struct {
	height      float32
	topGap      float32
	botGap      float32
	shapes      []laidShape
	frags       []laidFragment
	tasks       []taskHitArea
	scrollers   []tableScroller
	hasFMToggle bool
	fmToggle    ui.Rect // 相对顶层块左上角的 Frontmatter 属性区折叠/展开按钮热区
	// 顶层块覆盖的源码范围，用于快速定位光标所属块。
	docStart int
	docEnd   int
}

func (b *laidBlock) scrollerForFrag(fragIdx int) (tableScroller, bool) {
	for _, sc := range b.scrollers {
		if fragIdx >= sc.fragStart && fragIdx < sc.fragEnd {
			return sc, true
		}
	}
	return tableScroller{}, false
}

// laidEntry 将 laidBlock 挂载到文档绝对纵向坐标，按 y 严格递增，供视口二分裁剪。
type laidEntry struct {
	y     float32
	block *laidBlock
}

// layoutEnv 封装单次排版所需的常量上下文与 MyGo 文本整形能力。
type layoutEnv struct {
	shaper       func([]ui.Span, s.Attr, float32) *ui.TextLayout
	shaperWith   func([]ui.Span, s.Attr, ui.TextShape) *ui.TextLayout
	pal          theme.Palette
	proseFont    string
	monoFont     string
	viewportW    float32
	colX         float32
	colW         float32
	src          string
	linkDefs     string
	caret        int
	active       bool
	composing    bool
	preedit      string
	replaceStart int
	replaceEnd   int
	fmCollapsed  bool
}

func (e *layoutEnv) baseProseStyle(fontSize, lineHeight float32, weight s.Weight, col s.Color) s.Attr {
	attrs := []s.Attr{
		s.FontSize(fontSize),
		s.LineHeight(lineHeight),
		s.TextColor(col),
	}
	if e.proseFont != "" {
		attrs = append(attrs, s.Font(e.proseFont))
	}
	if weight != 0 {
		attrs = append(attrs, s.FontWeight(weight))
	}
	return s.Of(attrs...)
}

func (e *layoutEnv) baseMonoStyle(fontSize, lineHeight float32, col s.Color) s.Attr {
	font := cmp.Or(e.monoFont, "monospace")
	return s.Of(
		s.Font(font),
		s.FontSize(fontSize),
		s.LineHeight(lineHeight),
		s.TextColor(col),
	)
}

// ensureLayout 按需重建或复用排版缓存，并在 Reveal 引起活动块高度变化时执行 Winc 风格滚动稳定补偿。
func (st *editorSession) ensureLayout(
	shaper func([]ui.Span, s.Attr, float32) *ui.TextLayout,
	shaperWith func([]ui.Span, s.Attr, ui.TextShape) *ui.TextLayout,
	pal theme.Palette,
	proseFont, monoFont string,
	readingWidth int,
	viewportW, viewportH float32,
	stabilize bool,
) {
	if viewportW <= 0 {
		viewportW = 720
	}
	if viewportH <= 0 {
		viewportH = 600
	}
	st.viewportW = viewportW
	st.viewportH = viewportH

	themeSig := fmt.Sprintf("%v|%v|%v|%v", pal.Dark, pal.Card, pal.Text, pal.Accent)
	if themeSig != st.themeSig {
		st.themeSig = themeSig
		st.themeGen++
		st.laidValid = false
	}
	fontSig := proseFont + "\x00" + monoFont
	if fontSig != st.fontSig {
		st.fontSig = fontSig
		st.fontGen++
		st.laidValid = false
	}

	rc := st.revealCaret()
	ra := st.isRevealActive()
	if st.laidValid &&
		st.lastLayoutW == viewportW &&
		st.lastReadW == readingWidth &&
		st.lastCaret == rc &&
		st.lastActive == ra &&
		st.lastSource == st.sourceMode &&
		st.lastPreedit == st.preedit &&
		st.lastFMCollapsed == st.frontmatterCollapsed {
		if st.lastLayoutH != viewportH {
			st.lastLayoutH = viewportH
			st.contentH = st.bodyContentH + max(pagePadBottom, st.viewportH*0.45)
			st.scrollY = clampF32(st.scrollY, 0, st.maxScrollY())
		}
		return
	}

	// 记录重排前光标在视口内的相对 Y（仅在旧布局仍属于同一文档修订与宽度时采样），
	// 即使调用方已将 laidValid 标脏也能正确建立锚点，确保 Reveal 展开/收起时不跳屏（对齐 Winc keep_caret_still）。
	var (
		hasAnchor   bool
		oldScreenY  float32
		oldCaretDoc = st.sel.Head
	)
	if stabilize && len(st.laid) > 0 && st.active && !st.sourceMode && !st.lastSource &&
		st.lastLayoutRev == st.lastBufRev && st.lastLayoutW == viewportW && st.lastReadW == readingWidth {
		if r, ok := st.caretDocRect(); ok {
			sy := r.Y - st.scrollY
			if sy >= -40 && sy <= st.viewportH+40 {
				hasAnchor = true
				oldScreenY = sy
			}
		}
	}

	colW := viewportW - pagePadX*2
	if readingWidth > 0 && float32(readingWidth) < colW {
		colW = float32(readingWidth)
	}
	colW = max(240, colW)
	colX := max(pagePadX, (viewportW-colW)/2)

	env := &layoutEnv{
		shaper:       shaper,
		shaperWith:   shaperWith,
		pal:          pal,
		proseFont:    proseFont,
		monoFont:     monoFont,
		viewportW:    viewportW,
		colX:         colX,
		colW:         colW,
		src:          st.snapText(),
		linkDefs:     st.linkDefs,
		caret:        rc,
		active:       ra,
		composing:    st.composing,
		preedit:      st.preedit,
		replaceStart: st.replaceOriginSel.Min(),
		replaceEnd:   st.replaceOriginSel.Max(),
		fmCollapsed:  st.frontmatterCollapsed,
	}

	if st.sourceMode || (st.doc == nil && st.buf != nil && st.buf.Len() > 0) {
		st.layoutSourceMode(env)
	} else {
		st.layoutWYSIWYG(env)
	}

	st.laidValid = true
	st.lastLayoutW = viewportW
	st.lastLayoutH = viewportH
	st.lastLayoutRev = st.lastBufRev
	st.lastReadW = readingWidth
	st.lastCaret = rc
	st.lastActive = ra
	st.lastSource = st.sourceMode
	st.lastPreedit = st.preedit
	st.lastFMCollapsed = st.frontmatterCollapsed

	// 滚动稳定补偿（对齐 Winc keep_caret_still）。
	if hasAnchor && oldCaretDoc == st.sel.Head {
		if r, ok := st.caretDocRect(); ok {
			dy := r.Y - (oldScreenY + st.scrollY)
			if dy > 0.5 || dy < -0.5 {
				st.scrollY = clampF32(st.scrollY+dy, 0, st.maxScrollY())
			}
		}
	}
	st.scrollY = clampF32(st.scrollY, 0, st.maxScrollY())
}

func (st *editorSession) maxScrollY() float32 {
	return max(0, st.contentH-st.viewportH)
}

// layoutSourceMode 以等宽源码行构建与所见即所得完全一致的 laidEntry/laidFragment 结构，
// 使 ⌘/ 切换零重建且共享同一 Buffer、History、选区与 IME。
func (st *editorSession) layoutSourceMode(env *layoutEnv) {
	src := env.src
	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)

	st.laid = st.laid[:0]
	usedKeys := make(map[cacheKey]struct{}, 64)
	layoutWKey := int32(env.colW*2) | 1
	viewportWKey := int32(env.viewportW * 2)
	y := pagePadTop
	pos := 0
	for {
		end := len(src)
		if rel := strings.IndexByte(src[pos:], '\n'); rel >= 0 {
			end = pos + rel
		}
		lineRaw := src[pos:end]
		isActiveLine := (env.active && env.caret >= pos && env.caret <= end) ||
			(env.composing && env.replaceStart <= end && env.replaceEnd >= pos)

		var lb *laidBlock
		var ck cacheKey
		if !isActiveLine {
			ck = cacheKey{
				blockHash:  hashString64("src\x00" + lineRaw),
				layoutW:    layoutWKey,
				viewportW:  viewportWKey,
				themeGen:   st.themeGen,
				fontGen:    st.fontGen,
				assetGen:   st.assetGen,
				resolveGen: 0,
			}
			usedKeys[ck] = struct{}{}
			lb = st.cache[ck]
		}
		if lb == nil {
			frag := buildMonoLineFragment(env, pos, end, pos, lineRaw, baseSt, env.pal.Text, env.colX, 0, env.colW, monoLH, false)
			lb = &laidBlock{
				height:   max(monoLH, frag.h),
				frags:    []laidFragment{frag},
				docStart: pos,
				docEnd:   end,
			}
			if !isActiveLine && len(st.cache) < 2048 {
				st.cache[ck] = lb
			}
		} else {
			// 缓存复用时需克隆片段并修正其文档偏移（不同行可能文本相同）。
			cp := *lb
			cp.docStart = pos
			cp.docEnd = end
			if len(lb.frags) > 0 {
				fr := lb.frags[0]
				fr.docStart = pos
				fr.docEnd = end
				fr.x = env.colX
				cp.frags = []laidFragment{fr}
			}
			lb = &cp
		}

		st.laid = append(st.laid, laidEntry{y: y, block: lb})
		y += lb.height
		if end >= len(src) {
			break
		}
		pos = end + 1
	}
	if len(st.cache) > len(usedKeys)*2+64 {
		for k := range st.cache {
			if _, ok := usedKeys[k]; !ok {
				delete(st.cache, k)
			}
		}
	}
	st.bodyContentH = y
	st.contentH = y + max(pagePadBottom, st.viewportH*0.45)
}

func (st *editorSession) layoutWYSIWYG(env *layoutEnv) {
	st.laid = st.laid[:0]
	y := pagePadTop

	if st.doc == nil || len(st.doc.Blocks) == 0 {
		// 空文档提供单个可输入空段落槽位，确保占位符、光标与 IME 随时可用。
		lb := buildEmptyDocBlock(env)
		st.laid = append(st.laid, laidEntry{y: y, block: lb})
		y += lb.height
		st.bodyContentH = y
		st.contentH = y + max(pagePadBottom, st.viewportH*0.45)
		return
	}

	usedKeys := make(map[cacheKey]struct{}, len(st.doc.Blocks))
	layoutWKey := int32(env.colW * 2)
	viewportWKey := int32(env.viewportW * 2)
	hasDrift := !st.drift.Empty()
	var prevBot float32

	type layoutSpan struct {
		blk    markdown.Block
		hash   uint64
		start  int
		end    int
		merged bool
	}

	var spans []layoutSpan
	if !hasDrift {
		spans = make([]layoutSpan, len(st.doc.Blocks))
		for i, blk := range st.doc.Blocks {
			var h uint64
			if i < len(st.doc.BlockHashes) {
				h = st.doc.BlockHashes[i]
			}
			spans[i] = layoutSpan{blk: blk, hash: h, start: blk.Start, end: blk.End}
		}
	} else {
		spans = make([]layoutSpan, 0, len(st.doc.Blocks))
		for i, blk := range st.doc.Blocks {
			s0 := st.drift.MapPos(blk.Start, false, st.buf)
			e0 := st.drift.MapPos(blk.End, true, st.buf)
			if e0 < s0 {
				e0 = s0
			}
			// 已被整块删除的旧区间不再产生幽灵空行。
			if blk.End > blk.Start && s0 == e0 {
				continue
			}
			var h uint64
			if i < len(st.doc.BlockHashes) {
				h = st.doc.BlockHashes[i]
			}
			if n := len(spans); n > 0 && s0 <= spans[n-1].end {
				// 多个旧块被同一次跨块替换/合并吞并：归并为单个有序不重叠临时区间，杜绝重复排版。
				if e0 > spans[n-1].end {
					spans[n-1].end = e0
				}
				spans[n-1].merged = true
				spans[n-1].hash = 0
				continue
			}
			spans = append(spans, layoutSpan{blk: blk, hash: h, start: s0, end: e0})
		}
		if len(spans) == 0 {
			lb := buildEmptyDocBlock(env)
			st.laid = append(st.laid, laidEntry{y: y, block: lb})
			y += lb.height
			st.bodyContentH = y
			st.contentH = y + max(pagePadBottom, st.viewportH*0.45)
			return
		}
	}

	for i, sp := range spans {
		blk := sp.blk
		blockHash := sp.hash
		blkStart, blkEnd := sp.start, sp.end
		isActiveBlock := env.active && env.caret >= blkStart && env.caret <= blkEnd
		if env.composing && env.replaceStart <= blkEnd && env.replaceEnd >= blkStart {
			isActiveBlock = true
		}

		var lb *laidBlock
		var ck cacheKey
		if !isActiveBlock && !sp.merged && blockHash != 0 && blk.Kind != markdown.BlockFrontmatter {
			ck = cacheKey{
				blockHash:  blockHash,
				layoutW:    layoutWKey,
				viewportW:  viewportWKey,
				themeGen:   st.themeGen,
				fontGen:    st.fontGen,
				assetGen:   st.assetGen,
				resolveGen: st.resolveGen,
			}
			usedKeys[ck] = struct{}{}
			if cached, ok := st.cache[ck]; ok {
				if cached.docStart == blkStart && cached.docEnd == blkEnd {
					lb = cached
				} else if hasDrift && cached.docStart == blk.Start && cached.docEnd == blk.End && (blkEnd-blkStart) == (blk.End-blk.Start) {
					lb = cloneShiftedBlock(cached, blkStart-blk.Start, blkStart, blkEnd)
				}
			}
		}

		if lb == nil {
			if hasDrift {
				lb = layoutDriftedBlock(env, blk, blkStart, blkEnd, isActiveBlock, sp.merged)
			} else {
				lb = layoutTopBlock(env, blk, env.colX, env.colW, 0, env.pal.Text)
				if !isActiveBlock && blockHash != 0 {
					st.cache[ck] = lb
				}
			}
		}

		// 对齐 Winc 外边距合并（max(prevBot, curTop)），避免标题上方出现叠加过宽空白。
		if i > 0 {
			y += max(prevBot, lb.topGap)
		}
		st.laid = append(st.laid, laidEntry{y: y, block: lb})
		y += lb.height
		prevBot = lb.botGap
	}

	// 对齐 Winc blanks(raw)：若活动光标落在末块之后的尾随单换行上（如 Shift+Enter 后 `"# Hello\n|"`），
	if (env.active || env.composing) && len(spans) > 0 {
		lastEnd := spans[len(spans)-1].end
		targetOff := env.caret
		if env.composing {
			targetOff = env.replaceStart
		}
		if targetOff > lastEnd && targetOff <= len(env.src) {
			tail := env.src[lastEnd:targetOff]
			if nlCount := strings.Count(tail, "\n"); nlCount >= 1 && strings.TrimSpace(tail) == "" {
				if nlCount >= 2 {
					y += prevBot
				}
				tailBlk := buildTrailingBlankBlock(env, targetOff)
				st.laid = append(st.laid, laidEntry{y: y, block: tailBlk})
				y += tailBlk.height
			}
		}
	}

	// 清理失效缓存键，防止长会话编辑后缓存无限增长。
	if len(st.cache) > len(usedKeys)*2+64 {
		for k := range st.cache {
			if _, ok := usedKeys[k]; !ok {
				delete(st.cache, k)
			}
		}
	}

	st.bodyContentH = y
	st.contentH = y + max(pagePadBottom, st.viewportH*0.45)
}

func cloneShiftedBlock(src *laidBlock, delta, newStart, newEnd int) *laidBlock {
	cp := *src
	cp.docStart = newStart
	cp.docEnd = newEnd
	if len(src.frags) > 0 {
		frags := make([]laidFragment, len(src.frags))
		for i, fr := range src.frags {
			fr.docStart += delta
			fr.docEnd += delta
			frags[i] = fr
		}
		cp.frags = frags
	}
	if len(src.tasks) > 0 {
		tasks := make([]taskHitArea, len(src.tasks))
		for i, tk := range src.tasks {
			tk.srcOff += delta
			tasks[i] = tk
		}
		cp.tasks = tasks
	}
	if len(src.scrollers) > 0 {
		scrollers := make([]tableScroller, len(src.scrollers))
		for i, sc := range src.scrollers {
			sc.key += delta
			scrollers[i] = sc
		}
		cp.scrollers = scrollers
	}
	return &cp
}

// layoutDriftedBlock 在大文档后台解析尚未返回前，直接基于最新原文切片渲染发生漂移的块，
// 保障活动段落连续输入零卡顿，且未命中缓存的非活动块仍展示真实原文而不出现空白。
func layoutDriftedBlock(env *layoutEnv, blk markdown.Block, start, end int, isActive, merged bool) *laidBlock {
	if start < 0 {
		start = 0
	}
	if end < start {
		end = start
	}
	if end > len(env.src) {
		end = len(env.src)
	}
	for start > 0 && start < len(env.src) && !utf8.RuneStart(env.src[start]) {
		start--
	}
	for end < len(env.src) && !utf8.RuneStart(env.src[end]) {
		end++
	}
	if isActive && !merged && (blk.Kind == markdown.BlockParagraph || blk.Kind == markdown.BlockHeading) {
		live := blk
		live.Start = start
		live.End = end
		if blk.Kind == markdown.BlockHeading {
			return layoutHeadingBlock(env, live, env.colX, env.colW)
		}
		return layoutParagraphBlock(env, live, env.colX, env.colW, 0, env.pal.Text)
	}
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, env.pal.Text)
	raw := safeSliceView(env.src, start, end)
	var sm markdown.SourceMap
	if len(raw) > 0 {
		sm.Push(0, 0, uint32(len(raw)))
	} else {
		sm.Push(0, 0, 0)
	}
	plain := markdown.Inline{
		Text: raw,
		Runs: []markdown.Run{{Start: 0, End: len(raw)}},
		Map:  sm,
	}
	frag, extra := buildProseFragment(env, start, end, markdown.LeafProse, plain, baseSt, theme.FontProse, proseLH, env.pal.Text, env.colX, 0, env.colW)
	return &laidBlock{
		height:   max(proseLH, frag.h),
		topGap:   0,
		botGap:   paraGap,
		shapes:   extra,
		frags:    []laidFragment{frag},
		docStart: start,
		docEnd:   end,
	}
}

func buildTrailingBlankBlock(env *layoutEnv, off int) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, env.pal.Text)
	var (
		txt   string
		spans []ui.Span
		sm    markdown.SourceMap
	)
	if env.composing && env.preedit != "" && env.replaceStart == off {
		txt = env.preedit
		spans = []ui.Span{{
			Text: env.preedit,
			Style: s.Of(
				s.TextColor(env.pal.Text),
				s.Underline(true),
				s.DecorationColor(env.pal.Accent),
			),
		}}
		sm.Push(0, 0, 0)
		sm.Push(uint32(len(env.preedit)), 0, 0)
	} else {
		sm.Push(0, 0, 0)
	}
	l := env.shaper(spans, baseSt, env.colW)
	h := max(proseLH, l.Height)
	return &laidBlock{
		height: h,
		frags: []laidFragment{{
			x:          env.colX,
			y:          0,
			w:          env.colW,
			h:          h,
			lineHeight: proseLH,
			layout:     l,
			spans:      spans,
			text:       txt,
			srcMap:     sm,
			docStart:   off,
			docEnd:     off,
			defColor:   env.pal.Text,
		}},
		docStart: off,
		docEnd:   off,
	}
}

func buildEmptyDocBlock(env *layoutEnv) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, env.pal.Text)
	var (
		txt   string
		spans []ui.Span
		sm    markdown.SourceMap
	)
	if env.composing && env.preedit != "" {
		txt = env.preedit
		spans = []ui.Span{{
			Text: env.preedit,
			Style: s.Of(
				s.TextColor(env.pal.Text),
				s.Underline(true),
				s.DecorationColor(env.pal.Accent),
			),
		}}
		sm.Push(0, 0, 0)
		sm.Push(uint32(len(env.preedit)), 0, 0)
	} else {
		sm.Push(0, 0, 0)
	}
	l := env.shaper(spans, baseSt, env.colW)
	h := max(proseLH, l.Height)
	return &laidBlock{
		height: h,
		frags: []laidFragment{{
			x:          env.colX,
			y:          0,
			w:          env.colW,
			h:          h,
			lineHeight: proseLH,
			layout:     l,
			spans:      spans,
			text:       txt,
			srcMap:     sm,
			docStart:   0,
			docEnd:     0,
			defColor:   env.pal.Text,
		}},
		docStart: 0,
		docEnd:   0,
	}
}

func layoutTopBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	switch blk.Kind {
	case markdown.BlockHeading:
		return layoutHeadingBlock(env, blk, x, width)
	case markdown.BlockParagraph:
		return layoutParagraphBlock(env, blk, x, width, depth, textColor)
	case markdown.BlockCode:
		return layoutCodeBlock(env, blk, x, width, depth)
	case markdown.BlockMath:
		return layoutMathBlock(env, blk, x, width, depth)
	case markdown.BlockFrontmatter:
		return layoutFrontmatterBlock(env, blk, x, width)
	case markdown.BlockHTML:
		return layoutHTMLBlock(env, blk, x, width, depth)
	case markdown.BlockRule:
		return layoutRuleBlock(env, blk, x, width)
	case markdown.BlockQuote:
		return layoutQuoteBlock(env, blk, x, width, depth)
	case markdown.BlockList:
		return layoutListBlock(env, blk, x, width, depth, textColor)
	case markdown.BlockTable:
		return layoutTableBlock(env, blk, x, width, depth)
	case markdown.BlockDetails:
		return layoutDetailsBlock(env, blk, x, width, depth, textColor)
	case markdown.BlockFootnote:
		return layoutFootnoteBlock(env, blk, x, width, depth, textColor)
	case markdown.BlockLinkDef:
		return layoutLinkDefBlock(env, blk, x, width)
	case markdown.BlockBlankLine:
		return layoutBlankLineBlock(env, blk, x, width, textColor)
	default:
		return layoutParagraphBlock(env, blk, x, width, depth, textColor)
	}
}

// headingSpec 结合 Cella 六级标题字号阶梯（26/22/18/16/16/16，H1/H2 带底线）与 Winc 合并外边距（24 / 16）。
func headingSpec(level int, pal theme.Palette) (size, lh, topGap, botGap float32, weight s.Weight, col s.Color, ruleGap float32) {
	switch level {
	case 1:
		return 26, 1.35, 24, 16, s.Semibold, pal.Text, 8
	case 2:
		return 22, 1.40, 24, 16, s.Semibold, pal.Text, 6
	case 3:
		return 18, 1.45, 24, 16, s.Semibold, pal.Text, 0
	case 4:
		return 16, 1.55, 24, 16, s.Semibold, pal.Text, 0
	case 5:
		return 16, 1.55, 24, 16, s.Medium, pal.Text, 0
	default:
		return 16, 1.55, 24, 16, s.Medium, pal.TextMuted, 0
	}
}

func layoutHeadingBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	size, lh, topGap, botGap, weight, col, ruleGap := headingSpec(blk.Level, env.pal)
	baseSt := env.baseProseStyle(size, lh, weight, col)
	frag, extraShapes := buildProseFragment(env, blk.Start, blk.End, markdown.LeafProse, blk.Inline, baseSt, size, size*lh, col, x, 0, width)
	h := max(size*lh, frag.h)
	shapes := extraShapes
	if ruleGap > 0 {
		// H1 / H2 默认下方绘制 1 DIP 细横线（颜色对齐 Winc MdBorder）。
		ruleY := h + ruleGap
		shapes = append(shapes, laidShape{
			kind:  shapeLine,
			x0:    x,
			y0:    ruleY,
			x1:    x + width,
			y1:    ruleY,
			width: 1,
			color: env.pal.MdBorder,
		})
		h = ruleY + 1
	}
	return &laidBlock{
		height:   h,
		topGap:   topGap,
		botGap:   botGap,
		shapes:   shapes,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutParagraphBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, textColor)
	frag, shapes := buildProseFragment(env, blk.Start, blk.End, markdown.LeafProse, blk.Inline, baseSt, theme.FontProse, proseLH, textColor, x, 0, width)
	h := max(proseLH, frag.h)
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:   h,
		topGap:   0,
		botGap:   botGap,
		shapes:   shapes,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutCodeBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)
	fenceSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)

	rev := markdown.RevealCodeBlock(blk, env.caret, env.active)
	innerX := x + codePadX
	innerW := max(120, width-codePadX*2)
	curY := codePadY
	frags := make([]laidFragment, 0, len(rev.Lines))

	for _, ln := range rev.Lines {
		if !ln.Visible {
			continue
		}
		rawLine := safeSliceView(env.src, ln.ContentOff, ln.End)
		st := baseSt
		col := env.pal.Text
		if ln.IsFence {
			st = fenceSt
			col = env.pal.TextMuted
		}
		frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.ContentOff, rawLine, st, col, innerX, curY, innerW, monoLH, ln.IsFence)
		frags = append(frags, frag)
		curY += max(monoLH, frag.h)
	}
	if len(frags) == 0 {
		// 空围栏代码块仍保留至少一行高度供点击与输入。
		curY += monoLH
	}
	totalH := curY + codePadY

	shapes := []laidShape{{
		kind:   shapeCodeCard,
		rect:   ui.Rect{X: x, Y: 0, W: width, H: totalH},
		radius: codeRadius,
		color:  env.pal.CodeBg,
		label:  blk.Lang,
	}}
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:   totalH,
		topGap:   0,
		botGap:   botGap,
		shapes:   shapes,
		frags:    frags,
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutMathBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	// 首版按等宽公式卡片优雅呈现，遵循相同的按围栏行 Reveal 规则（docs/modules/01-markdown-editor.md §2.2）。
	lb := layoutCodeBlock(env, blk, x, width, depth)
	if len(lb.shapes) > 0 && lb.shapes[0].label == "" {
		lb.shapes[0].label = "math"
	}
	return lb
}

func layoutFrontmatterBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	isActive := env.active && env.caret >= blk.Start && env.caret <= blk.End
	if env.composing && env.replaceStart <= blk.End && env.replaceEnd >= blk.Start {
		isActive = true
	}

	// 非活动态下简单标量与单层列表 Frontmatter 呈现为无重框、可折叠的纵向属性区；
	// 含嵌套对象或块标量的复杂 YAML 回退为紧凑 YAML 卡片；点击属性行或光标移入时原地展开原始 YAML 编辑。
	if !isActive && len(blk.FrontProps) > 0 {
		return layoutFrontmatterProps(env, blk, x, width)
	}
	if !isActive {
		monoLH := theme.FontMono * theme.LineMono
		baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)
		innerX := x + codePadX
		innerW := max(120, width-codePadX*2)
		curY := codePadY
		frags := make([]laidFragment, 0, len(blk.CodeLines))
		for _, ln := range blk.CodeLines {
			if ln.IsFence {
				continue
			}
			rawLine := safeSliceView(env.src, ln.Start, ln.End)
			frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.Start, rawLine, baseSt, env.pal.Text, innerX, curY, innerW, monoLH, false)
			frags = append(frags, frag)
			curY += max(monoLH, frag.h)
		}
		if len(frags) == 0 {
			curY += monoLH
		}
		totalH := curY + codePadY
		return &laidBlock{
			height: totalH,
			topGap: 0,
			botGap: paraGap,
			shapes: []laidShape{{
				kind:   shapeCodeCard,
				rect:   ui.Rect{X: x, Y: 0, W: width, H: totalH},
				radius: codeRadius,
				color:  env.pal.CodeBg,
				label:  "yaml",
			}},
			frags:    frags,
			docStart: blk.Start,
			docEnd:   blk.End,
		}
	}

	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.Text)
	fenceSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
	innerX := x + codePadX
	innerW := max(120, width-codePadX*2)
	curY := float32(12)
	frags := make([]laidFragment, 0, len(blk.CodeLines))
	for _, ln := range blk.CodeLines {
		rawLine := safeSliceView(env.src, ln.Start, ln.End)
		st := baseSt
		col := env.pal.Text
		if ln.IsFence {
			st = fenceSt
			col = env.pal.TextMuted
		}
		frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.Start, rawLine, st, col, innerX, curY, innerW, monoLH, ln.IsFence)
		frags = append(frags, frag)
		curY += max(monoLH, frag.h)
	}
	totalH := curY + 12
	return &laidBlock{
		height: totalH,
		topGap: 0,
		botGap: paraGap,
		shapes: []laidShape{
			{kind: shapeFill, rect: ui.Rect{X: x, Y: 0, W: width, H: totalH}, radius: codeRadius, color: env.pal.CodeBg},
		},
		frags:    frags,
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

// layoutFrontmatterProps 渲染 Obsidian 极简克制风格的无重框可折叠纵向属性区：
// 顶部弱色折叠标题行 + 左列弱色键名 + 右列标量/双链/轻胶囊多值标签 + 底部 1px 细分隔线。
func layoutFrontmatterProps(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	var (
		shapes []laidShape
		frags  []laidFragment
	)

	hdrText := "属性"
	if env.fmCollapsed {
		hdrText = fmt.Sprintf("属性 · %d 项", len(blk.FrontProps))
	}
	hdrSt := env.baseProseStyle(12, 1.4, s.Medium, env.pal.TextMuted)
	hdrSpans := []ui.Span{{Text: hdrText, Style: s.Of(s.TextColor(env.pal.TextMuted), s.FontWeight(s.Medium))}}
	hdrL := env.shaper(hdrSpans, hdrSt, max(80, width-18))
	const (
		hdrH     float32 = 24
		chevSize float32 = 10
		chevGap  float32 = 6
	)
	toggleRect := ui.Rect{
		X: x - 6,
		Y: 0,
		W: min(width+12, chevSize+chevGap+hdrL.Width+14),
		H: hdrH,
	}
	shapes = append(shapes, laidShape{
		kind:  shapeChevron,
		rect:  ui.Rect{X: x, Y: (hdrH - chevSize) / 2, W: chevSize, H: chevSize},
		color: env.pal.TextMuted,
		flag:  env.fmCollapsed,
	})
	var hdrSM markdown.SourceMap
	hdrSM.Push(0, 0, 0)
	frags = append(frags, laidFragment{
		x:          x + chevSize + chevGap,
		y:          (hdrH - hdrL.Height) / 2,
		w:          hdrL.Width,
		h:          hdrL.Height,
		lineHeight: hdrL.Height,
		layout:     hdrL,
		spans:      hdrSpans,
		text:       hdrText,
		srcMap:     hdrSM,
		docStart:   blk.Start,
		docEnd:     blk.Start,
		defColor:   env.pal.TextMuted,
	})

	curY := hdrH
	if env.fmCollapsed {
		return &laidBlock{
			height:      curY,
			topGap:      0,
			botGap:      16,
			shapes:      shapes,
			frags:       frags,
			hasFMToggle: true,
			fmToggle:    toggleRect,
			docStart:    blk.Start,
			docEnd:      blk.End,
		}
	}

	curY += 4
	keySt := env.baseProseStyle(13, 1.5, s.Regular, env.pal.TextMuted)
	valSt := env.baseProseStyle(13.5, 1.5, s.Regular, env.pal.Text)
	chipSt := env.baseProseStyle(12.5, 1.35, s.Regular, env.pal.Text)

	// 按当前文档全部键名的自然宽度自适应键列宽度，避免短键名与值列间出现过大留白。
	keyLayouts := make([]*ui.TextLayout, len(blk.FrontProps))
	var maxKeyW float32
	for i, prop := range blk.FrontProps {
		sp := []ui.Span{{Text: prop.Key, Style: s.TextColor(env.pal.TextMuted)}}
		kl := env.shaper(sp, keySt, 0)
		keyLayouts[i] = kl
		if kl.Width > maxKeyW {
			maxKeyW = kl.Width
		}
	}
	maxAllowedKeyW := min(float32(140), max(float32(72), width*0.26))
	keyW := clampF32(float32(math.Ceil(float64(maxKeyW)))+1, 56, maxAllowedKeyW)
	const colGap float32 = 20
	valX := x + keyW + colGap
	valW := max(float32(120), width-keyW-colGap)

	for i, prop := range blk.FrontProps {
		lineStart := max(blk.Start, min(prop.LineStart, blk.End))
		lineEnd := max(lineStart, min(prop.LineEnd, blk.End))

		var kSM markdown.SourceMap
		kSM.Push(0, 0, 0)
		kSpans := []ui.Span{{Text: prop.Key, Style: s.TextColor(env.pal.TextMuted)}}
		kL := keyLayouts[i]
		if kL.Width > keyW {
			kL = env.shaper(kSpans, keySt, keyW)
		}
		keyH := max(float32(20), kL.Height)
		frags = append(frags, laidFragment{
			x:          x,
			y:          curY + 2,
			w:          keyW,
			h:          keyH,
			lineHeight: keyH,
			layout:     kL,
			spans:      kSpans,
			text:       prop.Key,
			srcMap:     kSM,
			docStart:   lineStart,
			docEnd:     lineEnd,
			defColor:   env.pal.TextMuted,
		})

		var valH float32
		switch {
		case prop.IsList:
			if len(prop.Items) == 0 {
				valH = appendPropScalarFrag(&frags, env, "—", valSt, env.pal.TextDim, valX, curY+2, valW, lineStart, lineEnd)
			} else {
				const (
					chipH    float32 = 22
					chipPadX float32 = 8
					chipGapX float32 = 6
					chipGapY float32 = 5
				)
				cx, cy := valX, curY+1
				rowChipH := chipH
				for _, item := range prop.Items {
					display, isLink := formatFrontmatterValue(item)
					col := env.pal.Text
					if isLink {
						col = env.pal.Accent
					}
					sp := []ui.Span{{Text: display, Style: s.TextColor(col)}}
					nat := env.shaper(sp, chipSt, 0)
					chipW := min(valW, float32(math.Ceil(float64(nat.Width)))+chipPadX*2+1)
					if cx > valX && cx+chipW > valX+valW+0.5 {
						cx = valX
						cy += rowChipH + chipGapY
						rowChipH = chipH
					}
					l := nat
					if nat.Width > valW-chipPadX*2 {
						l = env.shaper(sp, chipSt, max(24, valW-chipPadX*2))
					}
					actualH := max(chipH, l.Height+4)
					rowChipH = max(rowChipH, actualH)
					shapes = append(shapes, laidShape{
						kind:   shapeFill,
						rect:   ui.Rect{X: cx, Y: cy, W: chipW, H: actualH},
						radius: 5,
						color:  env.pal.CodeInlineBg,
					})
					var sm markdown.SourceMap
					sm.Push(0, 0, 0)
					frags = append(frags, laidFragment{
						x:          cx + chipPadX,
						y:          cy + (actualH-l.Height)/2,
						w:          max(24, chipW-chipPadX*2),
						h:          l.Height,
						lineHeight: l.Height,
						layout:     l,
						spans:      sp,
						text:       display,
						srcMap:     sm,
						docStart:   lineStart,
						docEnd:     lineEnd,
						defColor:   col,
					})
					cx += chipW + chipGapX
				}
				valH = (cy + rowChipH + 1) - curY
			}

		case prop.Value == "true" || prop.Value == "false":
			checked := prop.Value == "true"
			const boxSz float32 = 13
			shapes = append(shapes, laidShape{
				kind:   shapeCheckbox,
				rect:   ui.Rect{X: valX, Y: curY + 5, W: boxSz, H: boxSz},
				radius: 3,
				color:  env.pal.AccentFill,
				color2: env.pal.TextMuted.Alpha(0.55),
				flag:   checked,
			})
			valH = appendPropScalarFrag(&frags, env, prop.Value, valSt, env.pal.TextMuted, valX+boxSz+7, curY+2, max(60, valW-boxSz-7), lineStart, lineEnd)

		case prop.Value == "":
			valH = appendPropScalarFrag(&frags, env, "—", valSt, env.pal.TextDim, valX, curY+2, valW, lineStart, lineEnd)

		default:
			display, isLink := formatFrontmatterValue(prop.Value)
			col := env.pal.Text
			if isLink {
				col = env.pal.Accent
			}
			valH = appendPropScalarFrag(&frags, env, display, valSt, col, valX, curY+2, valW, lineStart, lineEnd)
		}

		rowH := max(float32(24), max(keyH+4, valH+2))
		curY += rowH + 4
	}

	return &laidBlock{
		height:      curY,
		topGap:      0,
		botGap:      20,
		shapes:      shapes,
		frags:       frags,
		hasFMToggle: true,
		fmToggle:    toggleRect,
		docStart:    blk.Start,
		docEnd:      blk.End,
	}
}

func appendPropScalarFrag(
	frags *[]laidFragment,
	env *layoutEnv,
	text string,
	st s.Attr,
	col s.Color,
	x, y, width float32,
	lineStart, lineEnd int,
) float32 {
	sp := []ui.Span{{Text: text, Style: s.TextColor(col)}}
	l := env.shaper(sp, st, width)
	h := max(float32(20), l.Height)
	var sm markdown.SourceMap
	sm.Push(0, 0, 0)
	*frags = append(*frags, laidFragment{
		x:          x,
		y:          y,
		w:          width,
		h:          h,
		lineHeight: h,
		layout:     l,
		spans:      sp,
		text:       text,
		srcMap:     sm,
		docStart:   lineStart,
		docEnd:     lineEnd,
		defColor:   col,
	})
	return h
}

func formatFrontmatterValue(raw string) (display string, isLink bool) {
	if strings.HasPrefix(raw, "[[") && strings.HasSuffix(raw, "]]") && len(raw) > 4 {
		inner := raw[2 : len(raw)-2]
		if _, alias, ok := strings.Cut(inner, "|"); ok && strings.TrimSpace(alias) != "" {
			return strings.TrimSpace(alias), true
		}
		return strings.TrimSpace(inner), true
	}
	return raw, false
}

func layoutHTMLBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	// 对齐 Winc raw_with_preview：等宽源码卡片，无边框，悬停才浮现语言角标。
	monoLH := theme.FontMono * theme.LineMono
	baseSt := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
	innerX := x + codePadX
	innerW := max(120, width-codePadX*2)
	curY := float32(12)
	frags := make([]laidFragment, 0, len(blk.CodeLines))
	for _, ln := range blk.CodeLines {
		rawLine := safeSliceView(env.src, ln.Start, ln.End)
		frag := buildMonoLineFragment(env, ln.Start, ln.End, ln.Start, rawLine, baseSt, env.pal.TextMuted, innerX, curY, innerW, monoLH, false)
		frags = append(frags, frag)
		curY += max(monoLH, frag.h)
	}
	totalH := max(monoLH+24, curY+12)
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height: totalH,
		topGap: 0,
		botGap: botGap,
		shapes: []laidShape{
			{kind: shapeCodeCard, rect: ui.Rect{X: x, Y: 0, W: width, H: totalH}, radius: codeRadius, color: env.pal.CodeBg, label: "html"},
		},
		frags:    frags,
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutRuleBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	// 对齐 Winc rule_height(base) = 24px、bar = 4px MdBorder；揭露态垂直居中显示等宽 `---`，进入/离开零跳动。
	if markdown.RevealRule(blk, env.caret, env.active) || (env.composing && env.replaceStart <= blk.End && env.replaceEnd >= blk.Start) {
		monoLH := theme.FontMono * theme.LineMono
		raw := safeSliceView(env.src, blk.Start, blk.End)
		st := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
		frag := buildMonoLineFragment(env, blk.Start, blk.End, blk.Start, raw, st, env.pal.TextMuted, x, 0, width, monoLH, false)
		h := max(ruleHeight, frag.h)
		frag.y = (h - frag.h) / 2
		return &laidBlock{
			height:   h,
			topGap:   24,
			botGap:   24,
			frags:    []laidFragment{frag},
			docStart: blk.Start,
			docEnd:   blk.End,
		}
	}
	var sm markdown.SourceMap
	sm.Push(0, 0, 0)
	emptyLayout := env.shaper(nil, env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, env.pal.Text), width)
	return &laidBlock{
		height: ruleHeight,
		topGap: 24,
		botGap: 24,
		shapes: []laidShape{{
			kind:   shapeFill,
			rect:   ui.Rect{X: x, Y: (ruleHeight - ruleThickness) / 2, W: width, H: ruleThickness},
			radius: 0,
			color:  env.pal.MdBorder,
		}},
		frags: []laidFragment{{
			x:          x,
			y:          0,
			w:          width,
			h:          ruleHeight,
			lineHeight: ruleHeight,
			layout:     emptyLayout,
			srcMap:     sm,
			docStart:   blk.Start,
			docEnd:     blk.End,
			defColor:   env.pal.TextMuted,
		}},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func alertColor(kind markdown.AlertKind, pal theme.Palette) s.Color {
	switch kind {
	case markdown.AlertNote:
		return pal.AlertNote
	case markdown.AlertTip:
		return pal.AlertTip
	case markdown.AlertImportant:
		return pal.AlertImportant
	case markdown.AlertWarning:
		return pal.AlertWarning
	case markdown.AlertCaution:
		return pal.AlertCaution
	default:
		return pal.QuoteBar
	}
}

func layoutQuoteBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	innerX := x + quoteBarW + quotePadLeft
	innerW := max(120, width-quoteBarW-quotePadLeft)
	barColor := alertColor(blk.Alert, env.pal)
	// 对齐 Winc block.rs:113-155：普通引用正文使用 TextMuted，GitHub Alert 保持主文字色 Text。
	childColor := env.pal.TextMuted
	if blk.Alert != markdown.AlertNone {
		childColor = env.pal.Text
	}

	// 先占位左侧锐角 4px 竖条，循环结束后再回填高度，避免前插破坏子表格 scrollers 的 shape 索引。
	shapes := []laidShape{{
		kind:   shapeFill,
		rect:   ui.Rect{X: x, Y: 0, W: quoteBarW, H: 0},
		radius: 0,
		color:  barColor,
	}}
	var (
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		curY      float32
	)
	if blk.Alert != markdown.AlertNone {
		title := blk.Alert.Title()
		titleSt := env.baseProseStyle(theme.FontProse, 1.4, s.Semibold, barColor)
		spans := []ui.Span{{Text: title, Style: s.Of(s.TextColor(barColor), s.FontWeight(s.Semibold))}}
		l := env.shaper(spans, titleSt, innerW)
		var sm markdown.SourceMap
		sm.Push(0, 0, 0)
		frags = append(frags, laidFragment{
			x:          innerX,
			y:          curY,
			w:          innerW,
			h:          l.Height,
			lineHeight: l.Height,
			layout:     l,
			spans:      spans,
			text:       title,
			srcMap:     sm,
			docStart:   blk.Start,
			docEnd:     blk.Start,
			defColor:   barColor,
		})
		curY += l.Height + 4
	}

	if len(blk.Children) == 0 {
		proseLH := theme.FontProse * theme.LineProse
		baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, childColor)
		frag, _ := buildProseFragment(env, blk.Start, blk.End, markdown.LeafProse, blk.Inline, baseSt, theme.FontProse, proseLH, childColor, innerX, curY, innerW)
		frags = append(frags, frag)
		curY += max(proseLH, frag.h)
	} else {
		var prevBot float32
		for idx, ch := range blk.Children {
			child := layoutTopBlock(env, ch, innerX, innerW, depth+1, childColor)
			if idx > 0 {
				gap := max(prevBot, child.topGap)
				if gap == 0 {
					gap = 12
				}
				curY += gap
			}
			appendSubBlock(&shapes, &frags, &tasks, &scrollers, child, curY)
			curY += child.height
			prevBot = min(12, child.botGap)
		}
	}

	totalH := max(theme.FontProse*theme.LineProse, curY)
	shapes[0].rect.H = max(12, totalH)
	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:    totalH,
		topGap:    0,
		botGap:    botGap,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func showsListMarker(env *layoutEnv, item markdown.ListItem) bool {
	if !env.active || len(item.Blocks) == 0 {
		return false
	}
	firstStart := item.Blocks[0].Start
	return env.caret >= item.Start && env.caret < firstStart
}

func layoutListBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	contentX := x + listIndentStep
	roomW := max(120, width-listIndentStep)

	var (
		shapes    []laidShape
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		curY      float32
	)

	for i, item := range blk.Items {
		if i > 0 {
			curY += listItemGap
		}
		itemTop := curY
		rawMarker := item.Bare || showsListMarker(env, item)

		// 1. 裸记号（`-` / `1.` 无空格）或光标落入记号本身：贴左边缘按原文显示，不绘制圆点/序号/复选框（杜绝双重记号！）。
		if rawMarker {
			if !item.Bare {
				lineEnd := item.End
				if rel := strings.IndexByte(safeSliceView(env.src, item.Start, item.End), '\n'); rel >= 0 {
					lineEnd = item.Start + rel
				}
				baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, textColor)
				frag, extra := buildProseFragment(env, item.Start, lineEnd, markdown.LeafProse, markdown.Inline{}, baseSt, theme.FontProse, proseLH, textColor, x, curY, width)
				shapes = append(shapes, extra...)
				frags = append(frags, frag)
				curY += max(proseLH, frag.h)
				continue
			}
			for bIdx, sub := range item.Blocks {
				child := layoutTopBlock(env, sub, x, width, depth+1, textColor)
				if bIdx > 0 {
					curY += listItemGap
				}
				appendSubBlock(&shapes, &frags, &tasks, &scrollers, child, curY)
				curY += child.height
			}
			if len(item.Blocks) == 0 {
				curY += proseLH
			}
			continue
		}

		// 2. 正常列表项（含 `- ` / `1. ` / `- [ ] ` 有效空项）：在 contentX 排布子块，左侧按 Winc 精确几何绘制记号。
		firstFragIdx := len(frags)
		for bIdx, sub := range item.Blocks {
			child := layoutTopBlock(env, sub, contentX, roomW, depth+1, textColor)
			if bIdx > 0 {
				gap := max(listItemGap, child.topGap)
				curY += gap
			}
			appendSubBlock(&shapes, &frags, &tasks, &scrollers, child, curY)
			curY += child.height
		}
		if len(item.Blocks) == 0 {
			curY += proseLH
		}

		firstLineH := proseLH
		if firstFragIdx < len(frags) && frags[firstFragIdx].lineHeight > 0 {
			firstLineH = frags[firstFragIdx].lineHeight
		}
		midY := itemTop + firstLineH/2

		if item.Task != nil {
			boxRect := ui.Rect{
				X: contentX - taskBoxSize - theme.FontProse*0.45,
				Y: midY - taskBoxSize/2,
				W: taskBoxSize,
				H: taskBoxSize,
			}
			shapes = append(shapes, laidShape{
				kind:   shapeCheckbox,
				rect:   boxRect,
				radius: 3,
				color:  env.pal.AccentFill,
				color2: env.pal.TextMuted.Alpha(0.60),
				flag:   *item.Task,
			})
			if item.TaskSource >= 0 {
				tasks = append(tasks, taskHitArea{
					rect:    boxRect,
					srcOff:  item.TaskSource,
					checked: *item.Task,
				})
			}
		} else if blk.Ordered {
			numText := strconv.Itoa(blk.StartNumber+i) + "."
			shapes = append(shapes, laidShape{
				kind:  shapeBullet,
				rect:  ui.Rect{X: x, Y: itemTop, W: listIndentStep - theme.FontProse*0.4, H: firstLineH},
				color: textColor,
				label: numText,
			})
		} else {
			// 对齐 Winc bullet()：depth 0 实心圆点 / depth 1 空心圆圈 / depth 2+ 实心圆角方块，使用继承文字色。
			cx := contentX - theme.FontProse*0.75
			switch depth {
			case 0:
				r := theme.FontProse * 0.17
				shapes = append(shapes, laidShape{
					kind:   shapeFill,
					rect:   ui.Rect{X: cx - r, Y: midY - r, W: r * 2, H: r * 2},
					radius: r,
					color:  textColor,
				})
			case 1:
				r := theme.FontProse * 0.16
				shapes = append(shapes, laidShape{
					kind:   shapeCircleStroke,
					rect:   ui.Rect{X: cx - r, Y: midY - r, W: r * 2, H: r * 2},
					radius: r,
					width:  max(1.0, theme.FontProse*0.08),
					color:  textColor,
				})
			default:
				side := theme.FontProse * 0.30
				shapes = append(shapes, laidShape{
					kind:   shapeFill,
					rect:   ui.Rect{X: cx - side/2, Y: midY - side/2, W: side, H: side},
					radius: 1.0,
					color:  textColor,
				})
			}
		}
	}

	topGap := float32(0)
	botGap := paraGap
	if depth > 0 {
		topGap = listItemGap
		botGap = 0
	}
	return &laidBlock{
		height:    max(proseLH, curY),
		topGap:    topGap,
		botGap:    botGap,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

// tableColumnWidths 对齐 Winc table.rs::column_widths：
// 先保留各列最小可读宽度，再将剩余空间在尚未达到自然宽度的列间平分；
// 若最小宽度之和仍大于可用宽度，则保持最小宽度并由外层启用表格横向滚动。
func tableColumnWidths(minW, maxW []float32, availW float32) []float32 {
	n := len(minW)
	out := make([]float32, n)
	var sumMax, sumMin float32
	for i := range n {
		sumMax += maxW[i]
		sumMin += minW[i]
	}
	if sumMax <= availW {
		copy(out, maxW)
		return out
	}
	room := availW - sumMin
	if room <= 0 {
		copy(out, minW)
		return out
	}
	grow := make([]float32, n)
	for i := range n {
		grow[i] = max(0, maxW[i]-minW[i])
	}
	slices.Sort(grow)
	var share float32
	for i, extra := range grow {
		share = room / float32(n-i)
		if share <= extra {
			break
		}
		room -= extra
	}
	for i := range n {
		out[i] = min(minW[i]+share, maxW[i])
	}
	return out
}

// tableBleed 对齐 Winc table.rs::table_bleed：顶层表格可向左右留白溢出，缩进表格（列表/引用内）左缘不动仅向右溢出。
func tableBleed(env *layoutEnv, x, width float32, depth int) (left, right float32) {
	margin := pagePadX / 2
	if depth == 0 && x <= env.colX+0.5 {
		left = max(0, x-margin)
	}
	right = max(0, env.viewportW-margin-(x+width))
	return left, right
}

// tablePlace 对齐 Winc table.rs::table_place：
// 1. totalW <= width 时按自然宽度靠左紧凑摆放；
// 2. 超出正文宽但在留白范围内时以正文栏为中心向两侧溢出；
// 3. 超出留白后占满可用宽度并开启单表独立横向滚动。
func tablePlace(x, width, bleedLeft, bleedRight, totalW float32) (tableX, viewW float32, scrollable bool) {
	if totalW <= width+0.5 {
		return x, totalW, false
	}
	extra := totalW - width
	if extra <= bleedLeft+bleedRight+0.5 {
		least := clampF32(extra-bleedRight, 0, bleedLeft)
		shift := float32(math.Round(float64(clampF32(extra/2, least, bleedLeft))))
		return x - shift, totalW, false
	}
	return x - bleedLeft, width + bleedLeft + bleedRight, true
}

func placeTableColumns(env *layoutEnv, minW, maxW []float32, x, width float32, depth int) (colWidths []float32, totalW, tableX, viewW float32, scrollable bool) {
	bleedL, bleedR := tableBleed(env, x, width, depth)
	availW := max(120, width+bleedL+bleedR-1)
	colWidths = tableColumnWidths(minW, maxW, availW)
	totalW = 1
	for _, w := range colWidths {
		totalW += w
	}
	tableX, viewW, scrollable = tablePlace(x, width, bleedL, bleedR, totalW)
	return colWidths, totalW, tableX, viewW, scrollable
}

type resolvedTableCell struct {
	inline   markdown.Inline
	spans    []ui.Span
	docStart int
	docEnd   int
	gapFlag  bool
	gapOrigS int
	gapOrigE int
	gapPreS  int
	gapPreE  int
}

// layoutTableBlock 对齐 Winc 表格：14px 字体、11/7 留白、圆角外框 TableFrame、行间横线与淡色列间竖线、
// 窄表紧凑自然宽、宽表溢白与独立横向滚动、单元格空格边距与活动格局部 Reveal。
func layoutTableBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int) *laidBlock {
	numCols := len(blk.Aligns)
	for _, row := range blk.Rows {
		numCols = max(numCols, len(row.Cells))
	}
	if numCols == 0 || len(blk.Rows) == 0 {
		return layoutParagraphBlock(env, blk, x, width, depth, env.pal.Text)
	}

	fontSize := float32(14)
	lineH := fontSize * 1.5
	headSt := env.baseProseStyle(fontSize, 1.5, s.Semibold, env.pal.Text)
	bodySt := env.baseProseStyle(fontSize, 1.5, s.Regular, env.pal.Text)

	// 先解析每格最终显示的 Inline（含活动格局部 Reveal 与单元格首尾空格边距），再统一量测列宽边界。
	grid := make([][]resolvedTableCell, len(blk.Rows))
	minW := make([]float32, numCols)
	maxW := make([]float32, numCols)
	for rIdx, row := range blk.Rows {
		rowSt := bodySt
		if row.Header {
			rowSt = headSt
		}
		rawRow := safeSliceView(env.src, row.Start, row.End)
		cellSpans := markdown.SplitTableCellsForCols(rawRow, numCols)
		grid[rIdx] = make([]resolvedTableCell, numCols)

		for cIdx := range numCols {
			var base markdown.Inline
			if cIdx < len(row.Cells) {
				base = row.Cells[cIdx]
			}
			cStart, cEnd := row.End, row.End
			segStart, segEnd := row.End, row.End
			if cIdx < len(cellSpans) {
				cStart = row.Start + cellSpans[cIdx].ContentStart
				cEnd = row.Start + cellSpans[cIdx].ContentEnd
				segStart = row.Start + cellSpans[cIdx].SegStart
				segEnd = row.Start + cellSpans[cIdx].SegEnd
			}

			rc := resolveTableCell(env, cStart, cEnd, segStart, segEnd, base, fontSize)
			grid[rIdx][cIdx] = rc

			l := env.shaper(rc.spans, rowSt, 0)
			lineW := float32(math.Ceil(float64(l.Width)))
			if lineW > 0 {
				lineW += 2
			}
			floor := min(lineW, tableWrapMin)
			minW[cIdx] = max(minW[cIdx], floor+tableCellPadX*2)
			maxW[cIdx] = max(maxW[cIdx], lineW+tableCellPadX*2)
		}
	}
	for c := range numCols {
		minW[c] = max(minW[c], tableMinColW)
		maxW[c] = max(maxW[c], minW[c])
	}

	colWidths, totalW, tableX, viewW, scrollable := placeTableColumns(env, minW, maxW, x, width, depth)

	var (
		shapes []laidShape
		frags  []laidFragment
		curY   float32
	)

	for rIdx, row := range blk.Rows {
		rowSt := bodySt
		if row.Header {
			rowSt = headSt
		}

		rowStartFrag := len(frags)
		rowMaxH := lineH
		cellX := tableX
		for cIdx := range numCols {
			cw := colWidths[cIdx]
			innerW := max(24, cw-tableCellPadX*2)
			align := s.Start
			if cIdx < len(blk.Aligns) {
				switch blk.Aligns[cIdx] {
				case markdown.AlignCenter:
					align = s.Center
				case markdown.AlignRight:
					align = s.End
				}
			}

			rc := grid[rIdx][cIdx]
			l := env.shaperWith(rc.spans, rowSt, ui.TextShape{Width: innerW, Align: align})
			frag := laidFragment{
				x:              cellX + tableCellPadX,
				y:              curY + tableCellPadY,
				w:              innerW,
				h:              max(lineH, l.Height),
				lineHeight:     lineH,
				layout:         l,
				spans:          rc.spans,
				text:           rc.inline.Text,
				srcMap:         rc.inline.Map,
				docStart:       rc.docStart,
				docEnd:         rc.docEnd,
				defColor:       env.pal.Text,
				hasReplacedGap: rc.gapFlag,
				gapOrigStart:   rc.gapOrigS,
				gapOrigEnd:     rc.gapOrigE,
				gapPreeditS:    rc.gapPreS,
				gapPreeditE:    rc.gapPreE,
			}
			frags = append(frags, frag)
			rowMaxH = max(rowMaxH, frag.h)
			cellX += cw
		}

		rowH := rowMaxH + tableCellPadY*2
		if row.Header {
			shapes = append(shapes, laidShape{
				kind:   shapeTopFill,
				rect:   ui.Rect{X: tableX, Y: curY, W: totalW, H: rowH},
				radius: tableRadius,
				color:  env.pal.TableHeaderBg,
			})
		}
		if rIdx > 0 {
			shapes = append(shapes, laidShape{
				kind:  shapeLine,
				x0:    tableX + 1,
				y0:    curY,
				x1:    tableX + totalW - 1,
				y1:    curY,
				width: 1,
				color: env.pal.TableLine,
			})
		}
		for k := rowStartFrag; k < len(frags); k++ {
			frags[k].h = max(frags[k].h, rowMaxH)
		}
		curY += rowH
	}

	// 淡色列间竖线，上下各内缩 1 DIP 贴合圆角外框内缘。
	divX := tableX
	for cIdx := range numCols - 1 {
		divX += colWidths[cIdx]
		shapes = append(shapes, laidShape{
			kind:  shapeLine,
			x0:    divX,
			y0:    1,
			x1:    divX,
			y1:    curY - 1,
			width: 1,
			color: env.pal.TableLine,
		})
	}

	shapes = append(shapes, laidShape{
		kind:   shapeBorder,
		rect:   ui.Rect{X: tableX, Y: 0, W: totalW, H: curY},
		radius: tableRadius,
		width:  1,
		color:  env.pal.TableFrame,
	})

	var scrollers []tableScroller
	totalH := curY
	if scrollable {
		scrollers = []tableScroller{{
			key:        blk.Start,
			viewRect:   ui.Rect{X: tableX, Y: 0, W: viewW, H: curY},
			barRect:    ui.Rect{X: tableX, Y: curY + 3, W: viewW, H: 6},
			contentW:   totalW,
			shapeStart: 0,
			shapeEnd:   len(shapes),
			fragStart:  0,
			fragEnd:    len(frags),
		}}
		totalH = curY + tableScrollBarRoom
	}

	botGap := paraGap
	if depth > 0 {
		botGap = 0
	}
	return &laidBlock{
		height:    totalH,
		topGap:    0,
		botGap:    botGap,
		shapes:    shapes,
		frags:     frags,
		scrollers: scrollers,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func resolveTableCell(
	env *layoutEnv,
	cStart, cEnd, segStart, segEnd int,
	base markdown.Inline,
	fontSize float32,
) resolvedTableCell {
	in := base
	docStart, docEnd := cStart, cEnd
	isActive := env.active && env.caret >= segStart && env.caret <= segEnd
	hasComp := env.composing && env.replaceStart <= segEnd && env.replaceEnd >= segStart

	var gapFlag bool
	var gapOrigS, gapOrigE, gapPreS, gapPreE int

	if isActive || hasComp {
		rawSeg := safeSliceView(env.src, segStart, segEnd)
		targetOff := env.caret
		if hasComp {
			targetOff = env.replaceStart
		}
		vStart, vEnd, empty := markdown.TableCellVisibleRange(rawSeg, targetOff-segStart)
		docStart = segStart + vStart
		docEnd = segStart + vEnd
		if empty && !hasComp {
			var sm markdown.SourceMap
			sm.Push(0, 0, 0)
			in = markdown.Inline{Map: sm}
		} else {
			in, gapFlag, gapOrigS, gapOrigE, gapPreS, gapPreE = revealLeafWithPreedit(env, docStart, docEnd, markdown.LeafProse)
		}
	} else if in.Text == "" && len(in.Map) == 0 {
		var sm markdown.SourceMap
		sm.Push(0, 0, 0)
		in.Map = sm
	}
	spans := inlineToSpans(in, env.pal, env.monoFont, fontSize, env.pal.Text)
	return resolvedTableCell{
		inline:   in,
		spans:    spans,
		docStart: docStart,
		docEnd:   docEnd,
		gapFlag:  gapFlag,
		gapOrigS: gapOrigS,
		gapOrigE: gapOrigE,
		gapPreS:  gapPreS,
		gapPreE:  gapPreE,
	}
}

func layoutDetailsBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	// 先占位背景与边框，避免循环后前插导致子表格 scrollers 的 shape 索引偏移。
	shapes := []laidShape{
		{kind: shapeFill, rect: ui.Rect{X: x, Y: 0, W: width, H: 0}, radius: theme.RadiusRow, color: env.pal.GroupBg},
		{kind: shapeBorder, rect: ui.Rect{X: x, Y: 0, W: width, H: 0}, radius: theme.RadiusRow, width: 1, color: env.pal.Separator},
	}
	var (
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		curY      float32 = 10
	)
	innerX := x + 14
	innerW := max(120, width-28)
	title := "▸ " + cmp.Or(blk.Summary, "详细信息")
	if blk.Open {
		title = "▾ " + cmp.Or(blk.Summary, "详细信息")
	}
	titleSt := env.baseProseStyle(theme.FontUIRegular+1, 1.5, s.Medium, env.pal.Text)
	spans := []ui.Span{{Text: title, Style: s.Of(s.TextColor(env.pal.Text), s.FontWeight(s.Medium))}}
	l := env.shaper(spans, titleSt, innerW)
	var sm markdown.SourceMap
	sm.Push(0, 0, 0)
	frags = append(frags, laidFragment{
		x:          innerX,
		y:          curY,
		w:          innerW,
		h:          l.Height,
		lineHeight: l.Height,
		layout:     l,
		spans:      spans,
		text:       title,
		srcMap:     sm,
		docStart:   blk.Start,
		docEnd:     blk.Start,
		defColor:   env.pal.Text,
	})
	curY += l.Height + 8

	for _, ch := range blk.Children {
		child := layoutTopBlock(env, ch, innerX, innerW, depth+1, textColor)
		appendSubBlock(&shapes, &frags, &tasks, &scrollers, child, curY)
		curY += child.height + 6
	}
	totalH := curY + 6
	shapes[0].rect.H = totalH
	shapes[1].rect.H = totalH
	return &laidBlock{
		height:    totalH,
		topGap:    0,
		botGap:    paraGap,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func layoutFootnoteBlock(env *layoutEnv, blk markdown.Block, x, width float32, depth int, textColor s.Color) *laidBlock {
	labelW := float32(36)
	innerX := x + labelW
	innerW := max(120, width-labelW)
	var (
		shapes    []laidShape
		frags     []laidFragment
		tasks     []taskHitArea
		scrollers []tableScroller
		curY      float32
	)
	shapes = append(shapes, laidShape{
		kind:  shapeBullet,
		rect:  ui.Rect{X: x, Y: 0, W: labelW - 6, H: theme.FontProse * theme.LineProse},
		color: env.pal.TextMuted,
		label: "[" + blk.Label + "]",
	})
	for idx, ch := range blk.Children {
		child := layoutTopBlock(env, ch, innerX, innerW, depth+1, textColor)
		if idx > 0 {
			curY += 4
		}
		appendSubBlock(&shapes, &frags, &tasks, &scrollers, child, curY)
		curY += child.height
	}
	return &laidBlock{
		height:    max(theme.FontProse*theme.LineProse, curY),
		topGap:    0,
		botGap:    8,
		shapes:    shapes,
		frags:     frags,
		tasks:     tasks,
		scrollers: scrollers,
		docStart:  blk.Start,
		docEnd:    blk.End,
	}
}

func layoutLinkDefBlock(env *layoutEnv, blk markdown.Block, x, width float32) *laidBlock {
	isActive := env.active && env.caret >= blk.Start && env.caret <= blk.End
	if env.composing && env.replaceStart <= blk.End && env.replaceEnd >= blk.Start {
		isActive = true
	}
	monoLH := theme.FontUISmall * 1.6
	if !isActive {
		st := env.baseMonoStyle(theme.FontUISmall, 1.5, env.pal.TextDim)
		raw := safeSliceView(env.src, blk.Start, blk.End)
		frag := buildMonoLineFragment(env, blk.Start, blk.End, blk.Start, raw, st, env.pal.TextDim, x, 0, width, monoLH, false)
		return &laidBlock{
			height:   max(monoLH, frag.h),
			topGap:   0,
			botGap:   4,
			frags:    []laidFragment{frag},
			docStart: blk.Start,
			docEnd:   blk.End,
		}
	}
	st := env.baseMonoStyle(theme.FontMono, theme.LineMono, env.pal.TextMuted)
	raw := safeSliceView(env.src, blk.Start, blk.End)
	frag := buildMonoLineFragment(env, blk.Start, blk.End, blk.Start, raw, st, env.pal.TextMuted, x, 0, width, theme.FontMono*theme.LineMono, false)
	return &laidBlock{
		height:   max(theme.FontMono*theme.LineMono, frag.h),
		topGap:   0,
		botGap:   6,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func layoutBlankLineBlock(env *layoutEnv, blk markdown.Block, x, width float32, textColor s.Color) *laidBlock {
	proseLH := theme.FontProse * theme.LineProse
	baseSt := env.baseProseStyle(theme.FontProse, theme.LineProse, s.Regular, textColor)
	frag, _ := buildProseFragment(env, blk.Start, blk.End, markdown.LeafBlankLine, blk.Inline, baseSt, theme.FontProse, proseLH, textColor, x, 0, width)
	return &laidBlock{
		height:   max(proseLH, frag.h),
		topGap:   0,
		botGap:   0,
		frags:    []laidFragment{frag},
		docStart: blk.Start,
		docEnd:   blk.End,
	}
}

func appendSubBlock(shapes *[]laidShape, frags *[]laidFragment, tasks *[]taskHitArea, scrollers *[]tableScroller, child *laidBlock, dy float32) {
	shapeBase := len(*shapes)
	fragBase := len(*frags)
	for _, sh := range child.shapes {
		sh.rect.Y += dy
		sh.y0 += dy
		sh.y1 += dy
		*shapes = append(*shapes, sh)
	}
	for _, fr := range child.frags {
		fr.y += dy
		*frags = append(*frags, fr)
	}
	for _, tk := range child.tasks {
		tk.rect.Y += dy
		*tasks = append(*tasks, tk)
	}
	for _, sc := range child.scrollers {
		sc.viewRect.Y += dy
		sc.barRect.Y += dy
		sc.shapeStart += shapeBase
		sc.shapeEnd += shapeBase
		sc.fragStart += fragBase
		sc.fragEnd += fragBase
		*scrollers = append(*scrollers, sc)
	}
}

// buildProseFragment 将段落/标题叶子转换为预整形片段；活动或组字态执行主线程同步局部 Reveal。
func buildProseFragment(
	env *layoutEnv,
	start, end int,
	kind markdown.LeafKind,
	base markdown.Inline,
	baseSt s.Attr,
	fontSize, lineH float32,
	defCol s.Color,
	x, y, width float32,
) (laidFragment, []laidShape) {
	in := base
	isActive := env.active && env.caret >= start && env.caret <= end
	hasComp := env.composing && env.replaceStart <= end && env.replaceEnd >= start

	var gapFlag bool
	var gapOrigS, gapOrigE, gapPreS, gapPreE int
	if isActive || hasComp {
		in, gapFlag, gapOrigS, gapOrigE, gapPreS, gapPreE = revealLeafWithPreedit(env, start, end, kind)
	}

	spans := inlineToSpans(in, env.pal, env.monoFont, fontSize, defCol)
	// 为行内图片 U+FFFC 预留轻量占位尺寸（完整异步解码在步骤 6 扩展），保证图片 Reveal 下方稳定占位。
	var imgBoxes []laidShape
	for i := range spans {
		if spans[i].Text == markdown.ImageObjectRune {
			objW := min(width, 320)
			spans[i].ObjectWidth = objW
			spans[i].ObjectHeight = imageSlotH
		}
	}

	l := env.shaper(spans, baseSt, width)

	// 定位 U+FFFC 图片占位框以便绘制克制卡片提示。
	for _, r := range in.Runs {
		if !r.Object {
			continue
		}
		rIdx := byteToRuneIndex(in.Text, r.Start)
		cx, cy, ch := l.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: ui.TextDownstream})
		if ch <= 0 {
			ch = imageSlotH
		}
		label := cmp.Or(r.AltText, r.Dest, "图片")
		imgBoxes = append(imgBoxes, laidShape{
			kind:   shapeImageBox,
			rect:   ui.Rect{X: x + cx, Y: y + cy, W: min(width, 320), H: imageSlotH},
			radius: theme.RadiusRow,
			color:  env.pal.GroupBg,
			color2: env.pal.Border,
			label:  label,
		})
	}

	return laidFragment{
		x:              x,
		y:              y,
		w:              width,
		h:              max(lineH, l.Height),
		lineHeight:     lineH,
		layout:         l,
		spans:          spans,
		text:           in.Text,
		srcMap:         in.Map,
		docStart:       start,
		docEnd:         end,
		defColor:       defCol,
		hasReplacedGap: gapFlag,
		gapOrigStart:   gapOrigS,
		gapOrigEnd:     gapOrigE,
		gapPreeditS:    gapPreS,
		gapPreeditE:    gapPreE,
	}, imgBoxes
}

// revealLeafWithPreedit 处理活动正文块的同步局部 Reveal，含替换选区期间的虚拟组字剥离。
func revealLeafWithPreedit(env *layoutEnv, start, end int, kind markdown.LeafKind) (markdown.Inline, bool, int, int, int, int) {
	if !env.composing || env.replaceStart >= env.replaceEnd {
		preedit := ""
		if env.composing && env.replaceStart >= start && env.replaceStart <= end {
			preedit = env.preedit
		}
		in := markdown.RevealProse(env.src, markdown.LeafRange{Kind: kind, Start: start, End: end}, markdown.RevealOptions{
			Caret:    env.caret,
			Preedit:  preedit,
			LinkDefs: env.linkDefs,
			Active:   env.active || preedit != "",
		})
		preS, preE := findPreeditByteRange(in)
		return in, false, 0, 0, preS, preE
	}

	// 替换选区组字态：在叶内虚拟移除被替换的原选区，原地插入 preedit，不触动底层 Buffer。
	ovS := max(start, env.replaceStart)
	ovE := min(end, env.replaceEnd)
	if ovS >= ovE {
		in := markdown.RevealProse(env.src, markdown.LeafRange{Kind: kind, Start: start, End: end}, markdown.RevealOptions{
			Caret:    env.caret,
			LinkDefs: env.linkDefs,
			Active:   env.active,
		})
		return in, false, 0, 0, 0, 0
	}
	virtualLeaf := safeSliceView(env.src, start, ovS) + safeSliceView(env.src, ovE, end)
	preedit := ""
	if env.replaceStart >= start && env.replaceStart <= end {
		preedit = env.preedit
	}
	in := markdown.RevealProse(virtualLeaf, markdown.LeafRange{Kind: kind, Start: 0, End: len(virtualLeaf)}, markdown.RevealOptions{
		Caret:    ovS - start,
		Preedit:  preedit,
		LinkDefs: env.linkDefs,
		Active:   true,
	})
	// 将 virtualLeaf 的块内 SourceMap 映射回原始 leaf 偏移（跳过 [ovS, ovE)）。
	preS, preE := findPreeditByteRange(in)
	removedLen := uint32(ovE - ovS)
	relCut := uint32(ovS - start)
	if preE > preS {
		for i := range in.Map {
			if int(in.Map[i].Text) >= preE && in.Map[i].Source >= relCut {
				in.Map[i].Source += removedLen
			}
		}
	} else {
		shifted := make(markdown.SourceMap, 0, len(in.Map)+1)
		for _, a := range in.Map {
			switch {
			case a.Source >= relCut:
				a.Source += removedLen
				shifted = append(shifted, a)
			case a.Len > 0 && a.Source+a.Len > relCut:
				leftLen := relCut - a.Source
				shifted = append(shifted, markdown.Anchor{Text: a.Text, Source: a.Source, Len: leftLen})
				shifted = append(shifted, markdown.Anchor{Text: a.Text + leftLen, Source: relCut + removedLen, Len: a.Len - leftLen})
			default:
				shifted = append(shifted, a)
			}
		}
		in.Map = shifted
	}
	return in, true, ovS, ovE, preS, preE
}

func findPreeditByteRange(in markdown.Inline) (int, int) {
	for _, r := range in.Runs {
		if r.Style&markdown.StylePreedit != 0 {
			return r.Start, r.End
		}
	}
	return 0, 0
}

// buildMonoLineFragment 构建代码块、Frontmatter、HTML 与纯源码视图单行片段（内联支持 IME 组字）。
func buildMonoLineFragment(
	env *layoutEnv,
	lineStart, lineEnd, contentOff int,
	rawLine string,
	baseSt s.Attr,
	defCol s.Color,
	x, y, width, lineH float32,
	isFence bool,
) laidFragment {
	prefixLen := max(0, contentOff-lineStart)
	var (
		txt        = rawLine
		spans      []ui.Span
		sm         markdown.SourceMap
		gapFlag    bool
		gapOrigS   int
		gapOrigE   int
		gapPreS    int
		gapPreE    int
		hasPreedit bool
	)

	if env.composing && env.replaceStart <= lineEnd && env.replaceEnd >= lineStart {
		ovS := max(contentOff, env.replaceStart)
		ovE := min(lineEnd, env.replaceEnd)
		relS := max(0, min(ovS-contentOff, len(rawLine)))
		relE := max(relS, min(ovE-contentOff, len(rawLine)))
		pre := ""
		if env.replaceStart >= lineStart && env.replaceStart <= lineEnd {
			pre = env.preedit
			hasPreedit = true
		}
		var b strings.Builder
		b.WriteString(rawLine[:relS])
		if relS > 0 {
			spans = append(spans, ui.Span{Text: rawLine[:relS], Style: s.TextColor(defCol)})
			sm.Push(0, uint32(prefixLen), uint32(relS))
		}
		gapPreS = b.Len()
		if pre != "" {
			b.WriteString(pre)
			spans = append(spans, ui.Span{
				Text: pre,
				Style: s.Of(
					s.TextColor(env.pal.Text),
					s.Underline(true),
					s.DecorationColor(env.pal.Accent),
				),
			})
			sm.Push(uint32(gapPreS), uint32(prefixLen+relS), 0)
		}
		gapPreE = b.Len()
		if relE < len(rawLine) {
			tail := rawLine[relE:]
			tStart := b.Len()
			b.WriteString(tail)
			spans = append(spans, ui.Span{Text: tail, Style: s.TextColor(defCol)})
			sm.Push(uint32(tStart), uint32(prefixLen+relE), uint32(len(tail)))
		}
		if len(sm) == 0 {
			sm.Push(0, uint32(prefixLen), 0)
		}
		txt = b.String()
		if ovS < ovE {
			gapFlag = true
			gapOrigS = ovS
			gapOrigE = ovE
		}
	} else {
		if rawLine != "" {
			spans = []ui.Span{{Text: rawLine, Style: s.TextColor(defCol)}}
		}
		sm.Push(0, uint32(prefixLen), uint32(len(rawLine)))
	}

	l := env.shaper(spans, baseSt, width)
	return laidFragment{
		x:              x,
		y:              y,
		w:              width,
		h:              max(lineH, l.Height),
		lineHeight:     lineH,
		layout:         l,
		spans:          spans,
		text:           txt,
		srcMap:         sm,
		docStart:       lineStart,
		docEnd:         lineEnd,
		defColor:       defCol,
		isFence:        isFence,
		isPreedit:      hasPreedit,
		hasReplacedGap: gapFlag,
		gapOrigStart:   gapOrigS,
		gapOrigEnd:     gapOrigE,
		gapPreeditS:    gapPreS,
		gapPreeditE:    gapPreE,
	}
}

// inlineToSpans 将 markdown.Inline 转换为只含常量 style.Attr 的 []ui.Span（严格遵守 MyGo 1.0 规范与 Winc 视觉层次）。
func inlineToSpans(in markdown.Inline, pal theme.Palette, monoFont string, baseSize float32, defCol s.Color) []ui.Span {
	if len(in.Runs) == 0 {
		if in.Text == "" {
			return nil
		}
		return []ui.Span{{Text: in.Text, Style: s.TextColor(defCol)}}
	}
	mono := cmp.Or(monoFont, "monospace")
	codeSize := max(12, baseSize*0.85)

	spans := make([]ui.Span, 0, len(in.Runs))
	for _, run := range in.Runs {
		if run.Start >= run.End || run.End > len(in.Text) {
			continue
		}
		seg := in.Text[run.Start:run.End]
		st := run.Style
		var attrs []s.Attr

		// 对齐 Winc：语法记号采用比例字体 + TextMuted；链接与双链常态无常驻下划线，干净克制。
		switch {
		case st&markdown.StyleSyntax != 0:
			attrs = append(attrs, s.TextColor(pal.TextMuted))
		case st&(markdown.StyleLink|markdown.StyleWikiLink|markdown.StyleEmbed) != 0:
			attrs = append(attrs, s.TextColor(pal.Accent))
		case st&markdown.StyleFootnoteRef != 0:
			attrs = append(attrs, s.TextColor(pal.Accent))
		default:
			attrs = append(attrs, s.TextColor(defCol))
		}

		if st&markdown.StyleStrong != 0 {
			attrs = append(attrs, s.FontWeight(s.Semibold))
		}
		if st&markdown.StyleEmphasis != 0 {
			attrs = append(attrs, s.Italic(true))
		}
		if st&markdown.StyleStrike != 0 {
			attrs = append(attrs, s.Strikethrough(true))
		}
		if st&markdown.StylePreedit != 0 {
			attrs = append(attrs, s.Underline(true), s.DecorationColor(pal.Accent))
		}
		if st&markdown.StyleSup != 0 {
			attrs = append(attrs, s.FontSize(max(10, baseSize*0.72)), s.BaselineShift(baseSize*0.26))
		}
		if st&(markdown.StyleCode|markdown.StyleMath) != 0 {
			attrs = append(attrs,
				s.Font(mono),
				s.FontSize(codeSize),
				s.Background(pal.CodeInlineBg),
				s.Radius(4),
				s.Padding(1, 4, 1, 4),
			)
		}

		sp := ui.Span{
			Text:  seg,
			Style: s.Of(attrs...),
			Box:   run.Box,
		}
		spans = append(spans, sp)
	}
	return spans
}

func safeSliceView(src string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(src) {
		end = len(src)
	}
	if start >= end {
		return ""
	}
	return src[start:end]
}

// ---- 坐标与命中辅助 ----

// visibleEntryRange 二分查找与视口 [scrollY-pad, scrollY+viewportH+pad] 相交的顶层块切片范围。
func (st *editorSession) visibleEntryRange(pad float32) (int, int) {
	n := len(st.laid)
	if n == 0 {
		return 0, 0
	}
	top := st.scrollY - pad
	bot := st.scrollY + st.viewportH + pad

	first, _ := slices.BinarySearchFunc(st.laid, top, func(e laidEntry, target float32) int {
		if e.y+e.block.height < target {
			return -1
		}
		return 1
	})
	last := first
	for last < n && st.laid[last].y <= bot {
		last++
	}
	return first, last
}

// fragmentDocByteToRune 将绝对 Buffer 字节偏移映射为片段内的 rune 索引。
func (fr *laidFragment) docByteToRune(docByte int, composing bool, preeditSelEnd int) int {
	if composing && fr.gapPreeditE > fr.gapPreeditS && docByte == fr.docStart+fr.srcMap.SourceAt(fr.gapPreeditS) {
		return byteToRuneIndex(fr.text, min(fr.gapPreeditS+preeditSelEnd, fr.gapPreeditE))
	}
	rel := max(0, min(docByte-fr.docStart, fr.docEnd-fr.docStart))
	tByte := fr.srcMap.TextAt(rel, len(fr.text))
	return byteToRuneIndex(fr.text, tByte)
}

// fragmentRuneToDocByte 将片段内 rune 索引反向映射为绝对 Buffer 字节偏移。
func (fr *laidFragment) runeToDocByte(runeIdx int) int {
	tByte := runeToByteIndex(fr.text, runeIdx)
	rel := fr.srcMap.SourceAt(tByte)
	return max(fr.docStart, min(fr.docStart+rel, fr.docEnd))
}

// findFragmentForDocByte 返回包含或最接近给定 Buffer 字节偏移的顶层块索引与片段指针。
func (st *editorSession) findFragmentForDocByte(docByte int) (entryIdx int, frag *laidFragment) {
	ei, _, fr := st.findFragmentForDocByteIdx(docByte)
	return ei, fr
}

func (st *editorSession) findFragmentForDocByteIdx(docByte int) (entryIdx, fragIdx int, frag *laidFragment) {
	if len(st.laid) == 0 {
		return -1, -1, nil
	}
	bestEntry := -1
	bestFragIdx := -1
	bestDist := int(^uint(0) >> 1)
	var bestFrag *laidFragment

	for i, ent := range st.laid {
		if docByte >= ent.block.docStart && docByte <= ent.block.docEnd {
			for k := range ent.block.frags {
				fr := &ent.block.frags[k]
				if docByte >= fr.docStart && docByte <= fr.docEnd {
					return i, k, fr
				}
				d := distToRange(docByte, fr.docStart, fr.docEnd)
				if d < bestDist {
					bestDist = d
					bestEntry = i
					bestFragIdx = k
					bestFrag = fr
				}
			}
		}
		if len(ent.block.frags) > 0 {
			d := distToRange(docByte, ent.block.docStart, ent.block.docEnd)
			if d < bestDist {
				bestDist = d
				bestEntry = i
				if docByte < ent.block.docStart {
					bestFragIdx = 0
					bestFrag = &ent.block.frags[0]
				} else {
					bestFragIdx = len(ent.block.frags) - 1
					bestFrag = &ent.block.frags[bestFragIdx]
				}
			}
		}
	}
	return bestEntry, bestFragIdx, bestFrag
}

func distToRange(v, lo, hi int) int {
	if v < lo {
		return lo - v
	}
	if v > hi {
		return v - hi
	}
	return 0
}

// caretDocRect 计算当前光标（或 IME 组字内部光标）在文档坐标系下的矩形（已扣减所属宽表的水平滚动量）。
func (st *editorSession) caretDocRect() (ui.Rect, bool) {
	r, _, _, ok := st.caretDocRectWithClip()
	return r, ok
}

func (st *editorSession) caretDocRectWithClip() (rect ui.Rect, hasClip bool, clipRect ui.Rect, ok bool) {
	targetByte := st.sel.Head
	if st.composing {
		targetByte = st.replaceOriginSel.Min()
	}
	ei, fi, fr := st.findFragmentForDocByteIdx(targetByte)
	if ei < 0 || fr == nil || fr.layout == nil {
		return ui.Rect{}, false, ui.Rect{}, false
	}
	rIdx := fr.docByteToRune(targetByte, st.composing, st.preeditSel[1])
	cx, cy, ch := fr.layout.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
	if ch <= 0 {
		// MyGo 空布局 CaretAt 返回 (0,0,0)，按规范回退到片段行高。
		ch = fr.lineHeight
	}
	ent := st.laid[ei]
	var sx float32
	if sc, inSc := ent.block.scrollerForFrag(fi); inSc {
		sx = st.tableScrollOffset(sc)
		hasClip = true
		clipRect = ui.Rect{
			X: sc.viewRect.X,
			Y: ent.y + sc.viewRect.Y,
			W: sc.viewRect.W,
			H: sc.viewRect.H,
		}
	}
	return ui.Rect{
		X: fr.x + cx - sx,
		Y: ent.y + fr.y + cy,
		W: 2.0,
		H: ch,
	}, hasClip, clipRect, true
}

// hitTestPoint 将视口相对坐标 (vx, vy) 命中为精确的 Buffer 字节偏移与视觉亲和边 Affinity。
func (st *editorSession) hitTestPoint(vx, vy float32) (docByte int, aff ui.TextAffinity, ok bool) {
	if len(st.laid) == 0 {
		return 0, ui.TextDownstream, false
	}
	docY := vy + st.scrollY

	// 定位最接近 docY 的顶层块。
	idx, _ := slices.BinarySearchFunc(st.laid, docY, func(e laidEntry, target float32) int {
		if e.y+e.block.height < target {
			return -1
		}
		return 1
	})
	if idx >= len(st.laid) {
		idx = len(st.laid) - 1
	}
	if idx > 0 && docY < st.laid[idx].y {
		prev := st.laid[idx-1]
		if docY-(prev.y+prev.block.height) < st.laid[idx].y-docY {
			idx--
		}
	}

	ent := st.laid[idx]
	if len(ent.block.frags) == 0 {
		return ent.block.docStart, ui.TextDownstream, true
	}

	// 在块内寻找最接近 (vx, docY - ent.y) 的片段（兼顾多列单元格、宽表水平滚动与多行代码）。
	localY := docY - ent.y
	bestIdx := 0
	bestScore := float32(1e30)
	var bestAdjX float32
	for i := range ent.block.frags {
		fr := &ent.block.frags[i]
		adjX := vx
		if sc, inSc := ent.block.scrollerForFrag(i); inSc {
			clampedVX := clampF32(vx, sc.viewRect.X, sc.viewRect.X+sc.viewRect.W)
			adjX = clampedVX + st.tableScrollOffset(sc)
		}
		dy := float32(0)
		if localY < fr.y {
			dy = fr.y - localY
		} else if localY > fr.y+fr.h {
			dy = localY - (fr.y + fr.h)
		}
		dx := float32(0)
		if adjX < fr.x {
			dx = fr.x - adjX
		} else if adjX > fr.x+fr.w {
			dx = adjX - (fr.x + fr.w)
		}
		score := dy*1000 + dx
		if score < bestScore {
			bestScore = score
			bestIdx = i
			bestAdjX = adjX
		}
	}

	fr := &ent.block.frags[bestIdx]
	if fr.layout == nil {
		return fr.docStart, ui.TextDownstream, true
	}
	pos := fr.layout.PositionAt(bestAdjX-fr.x, localY-fr.y)
	return fr.runeToDocByte(pos.Index), pos.Affinity, true
}

// hitTestTableScroller 返回视口坐标 (vx, vy) 命中的可横向滚动表格（含其底部滚动条区域）。
func (st *editorSession) hitTestTableScroller(vx, vy float32) (tableScroller, bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return tableScroller{}, false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, sc := range ent.block.scrollers {
			top := ent.y + sc.viewRect.Y
			bot := ent.y + sc.barRect.Y + sc.barRect.H + 4
			if vx >= sc.viewRect.X && vx <= sc.viewRect.X+sc.viewRect.W && docY >= top && docY <= bot {
				return sc, true
			}
		}
	}
	return tableScroller{}, false
}

// hitTestTableBar 检查视口坐标是否命中任意可见宽表的底部水平滚动条轨道。
func (st *editorSession) hitTestTableBar(vx, vy float32) (sc tableScroller, thumb ui.Rect, trackSpan float32, ok bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return tableScroller{}, ui.Rect{}, 0, false
	}
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		blkY := ent.y - st.scrollY
		for _, cand := range ent.block.scrollers {
			barTop := blkY + cand.barRect.Y - 3
			barBot := blkY + cand.barRect.Y + cand.barRect.H + 3
			if vx >= cand.barRect.X && vx <= cand.barRect.X+cand.barRect.W && vy >= barTop && vy <= barBot {
				th, span, vis := st.tableThumbRect(cand, blkY)
				if vis {
					return cand, th, span, true
				}
			}
		}
	}
	return tableScroller{}, ui.Rect{}, 0, false
}

// hitTestFrontmatterToggle 检查视口坐标是否命中文档顶部属性区的折叠/展开标题行。
func (st *editorSession) hitTestFrontmatterToggle(vx, vy float32) bool {
	if st.sourceMode || len(st.laid) == 0 {
		return false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		if !ent.block.hasFMToggle {
			continue
		}
		r := ent.block.fmToggle
		r.Y += ent.y
		if vx >= r.X && vx <= r.X+r.W && docY >= r.Y && docY <= r.Y+r.H {
			return true
		}
	}
	return false
}

// hitTestCodeCard 报告视口坐标是否悬停在任意可见代码块卡片上（供语言角标仅悬停显现）。
func (st *editorSession) hitTestCodeCard(vx, vy float32) bool {
	if st.sourceMode || len(st.laid) == 0 {
		return false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, sh := range ent.block.shapes {
			if sh.kind != shapeCodeCard || sh.label == "" {
				continue
			}
			r := sh.rect
			r.Y += ent.y
			if vx >= r.X && vx <= r.X+r.W && docY >= r.Y && docY <= r.Y+r.H {
				return true
			}
		}
	}
	return false
}

// hitTestTaskCheckbox 检查视口坐标是否命中任意可见任务复选框。
func (st *editorSession) hitTestTaskCheckbox(vx, vy float32) (taskHitArea, bool) {
	if st.sourceMode || len(st.laid) == 0 {
		return taskHitArea{}, false
	}
	docY := vy + st.scrollY
	first, last := st.visibleEntryRange(32)
	for i := first; i < last; i++ {
		ent := st.laid[i]
		for _, tk := range ent.block.tasks {
			r := tk.rect
			r.Y += ent.y
			// 扩大 3 DIP 触控舒适热区。
			if vx >= r.X-3 && vx <= r.X+r.W+3 && docY >= r.Y-3 && docY <= r.Y+r.H+3 {
				return tk, true
			}
		}
	}
	return taskHitArea{}, false
}

// scrollCaretIntoView 在键盘导航或输入后确保光标位于可视区域内（含宽表水平滚入可视区）。
func (st *editorSession) scrollCaretIntoView() {
	// 1. 若光标位于可横向滚动的宽表内，先将活动单元格平滑滚入表格可视区。
	targetByte := st.sel.Head
	if st.composing {
		targetByte = st.replaceOriginSel.Min()
	}
	if ei, fi, fr := st.findFragmentForDocByteIdx(targetByte); ei >= 0 && fr != nil && fr.layout != nil {
		if sc, inSc := st.laid[ei].block.scrollerForFrag(fi); inSc {
			rIdx := fr.docByteToRune(targetByte, st.composing, st.preeditSel[1])
			cx, _, _ := fr.layout.CaretAt(ui.TextCaretPosition{Index: rIdx, Affinity: st.affinity})
			rawX := fr.x + cx
			sx := st.tableScrollOffset(sc)
			pad := float32(28)
			if rawX < sc.viewRect.X+sx+pad {
				st.setTableScrollOffset(sc, rawX-sc.viewRect.X-pad)
			} else if rawX+2 > sc.viewRect.X+sx+sc.viewRect.W-pad {
				st.setTableScrollOffset(sc, rawX+2-sc.viewRect.X-sc.viewRect.W+pad)
			}
		}
	}

	// 2. 纵向滚入编辑器可视区。
	r, ok := st.caretDocRect()
	if !ok || st.viewportH <= 0 {
		return
	}
	margin := float32(48)
	if r.Y < st.scrollY+margin {
		st.scrollY = clampF32(r.Y-margin, 0, st.maxScrollY())
	} else if r.Y+r.H > st.scrollY+st.viewportH-margin {
		st.scrollY = clampF32(r.Y+r.H-st.viewportH+margin, 0, st.maxScrollY())
	}
}
