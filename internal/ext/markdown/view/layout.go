package view

import (
	"cmp"
	"fmt"
	"strings"
	"unicode/utf8"

	"cella/internal/app"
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
	kind       shapeKind
	rect       ui.Rect // 相对顶层块左上角坐标
	x0, y0     float32
	x1, y1     float32
	radius     float32
	width      float32
	color      s.Color
	color2     s.Color
	flag       bool           // checked 状态（Checkbox）或 collapsed 状态（Chevron）
	label      string         // 图标文字 / 图片替代文字 / 语言徽标
	subLabel   string         // 图片路径与错误提示
	relPath    string         // 本地图片 Vault 相对路径（位图所有权归 imageStore，排版缓存绝不强引用像素）
	imgState   imageLoadState // 图片加载状态
	imgMetaGen uint64         // 排版瞬间对应的槽位状态/尺寸代际，用于跨窗格滚动入视口时检出过期缓存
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
	links      []fragLink // 仅含链接/双链的片段分配，支撑 ⌘+单击、⌘↩ 与悬停光标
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

// laidTableBar 描述活动表格顶部悬浮轻操作条的锚定位置与列上下文（对齐 Winc table_toolbar）。
type laidTableBar struct {
	rect       ui.Rect // 相对顶层块左上角：X 固定在表格视口左缘（不随宽表横滚），Y 为表格顶缘
	row        int
	col        int
	cols       int
	align      markdown.Align
	tableStart int
	tableEnd   int
}

// laidBlock 保存一个顶层块的预整形文本片段、装饰几何、宽表滚动视口与交互热区。
type laidBlock struct {
	colX        float32 // 本块排版时对应的阅读列左缘 X，用于视口宽度变化而列宽不变时 O(1) 横向平移复用
	height      float32
	topGap      float32
	botGap      float32
	shapes      []laidShape
	frags       []laidFragment
	tasks       []taskHitArea
	fmLinks     []fmLinkHitArea
	scrollers   []tableScroller
	tableBar    *laidTableBar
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
	docPath      string
	ctrl         *app.Controller
	session      *editorSession
	images       *imageStore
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
		docPath:      st.docPath,
		ctrl:         st.ctrl,
		session:      st,
		images:       st.images,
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

	// 滚动稳定补偿（优先按大文档异步解析后的待执行跳转定位，其次按光标锚定，最后按异步图片加载顶块锚定）。
	if st.pendingJumpActive && st.doc != nil && !st.sourceMode {
		st.pendingJumpActive = false
		st.pendingImgAnchorValid = false
		st.scrollCaretToBand(0.22)
	} else if hasAnchor && oldCaretDoc == st.sel.Head {
		if r, ok := st.caretDocRect(); ok {
			dy := r.Y - (oldScreenY + st.scrollY)
			if dy > 0.5 || dy < -0.5 {
				st.scrollY = clampF32(st.scrollY+dy, 0, st.maxScrollY())
			}
		}
		st.pendingImgAnchorValid = false
	} else if st.pendingImgAnchorValid {
		st.applyPendingImageAnchor()
	}
	st.scrollY = clampF32(st.scrollY, 0, st.maxScrollY())
}

func (st *editorSession) applyPendingImageAnchor() {
	anchorStart := st.pendingImgAnchorDocStart
	oldScreenY := st.pendingImgAnchorScreenY
	st.pendingImgAnchorValid = false
	if len(st.laid) == 0 || st.sourceMode {
		return
	}
	bestIdx := -1
	for i, ent := range st.laid {
		if ent.block.docStart >= anchorStart {
			bestIdx = i
			break
		}
	}
	if bestIdx < 0 {
		return
	}
	dy := (st.laid[bestIdx].y - st.scrollY) - oldScreenY
	if dy > 0.5 || dy < -0.5 {
		st.scrollY = clampF32(st.scrollY+dy, 0, st.maxScrollY())
	}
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
				viewportW:  0,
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
			// 仅含表格的块依赖视口宽（宽表左右溢白计算）；其余块仅依赖正文栏宽 colW，
			// 侧栏滑动或窗口缩放且居中栏宽不变时可直接平移 colX 复用预整形文本，零重新整形。
			vpKey := int32(0)
			if blockHasTable(blk) {
				vpKey = viewportWKey
			}
			assetKey := uint64(0)
			if blockHasImage(blk) {
				assetKey = st.assetGen
			}
			resKey := uint64(0)
			if blockHasLink(blk) {
				resKey = st.resolveGen
			}
			ck = cacheKey{
				blockHash:  blockHash,
				layoutW:    layoutWKey,
				viewportW:  vpKey,
				themeGen:   st.themeGen,
				fontGen:    st.fontGen,
				assetGen:   assetKey,
				resolveGen: resKey,
			}
			usedKeys[ck] = struct{}{}
			if cached, ok := st.cache[ck]; ok {
				exactRange := cached.docStart == blkStart && cached.docEnd == blkEnd
				if exactRange {
					lb = cached
				} else if hasDrift && cached.docStart == blk.Start && cached.docEnd == blk.End && (blkEnd-blkStart) == (blk.End-blk.Start) {
					lb = cloneShiftedBlock(cached, blkStart-blk.Start, blkStart, blkEnd)
				}
				if lb != nil && lb.colX != env.colX {
					lb = cloneShiftedBlockX(lb, env.colX-lb.colX)
					if exactRange {
						st.cache[ck] = lb
					}
				}
			}
		}

		if lb == nil {
			if hasDrift {
				lb = layoutDriftedBlock(env, blk, blkStart, blkEnd, isActiveBlock, sp.merged)
			} else {
				lb = layoutTopBlock(env, blk, env.colX, env.colW, 0, env.pal.Text)
				lb.colX = env.colX
				if !isActiveBlock && ck.blockHash != 0 {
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
			if len(fr.links) > 0 {
				lks := make([]fragLink, len(fr.links))
				for j, lk := range fr.links {
					lk.docStart += delta
					lk.docEnd += delta
					lks[j] = lk
				}
				fr.links = lks
			}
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
	if src.tableBar != nil {
		tb := *src.tableBar
		tb.tableStart += delta
		tb.tableEnd += delta
		cp.tableBar = &tb
	}
	return &cp
}

func blockHasTable(blk markdown.Block) bool {
	if blk.Kind == markdown.BlockTable {
		return true
	}
	for _, ch := range blk.Children {
		if blockHasTable(ch) {
			return true
		}
	}
	for _, item := range blk.Items {
		for _, sub := range item.Blocks {
			if blockHasTable(sub) {
				return true
			}
		}
	}
	return false
}

func blockHasImage(blk markdown.Block) bool {
	for _, r := range blk.Inline.Runs {
		if r.Object {
			return true
		}
	}
	for _, row := range blk.Rows {
		for _, cell := range row.Cells {
			for _, r := range cell.Runs {
				if r.Object {
					return true
				}
			}
		}
	}
	for _, ch := range blk.Children {
		if blockHasImage(ch) {
			return true
		}
	}
	for _, item := range blk.Items {
		for _, sub := range item.Blocks {
			if blockHasImage(sub) {
				return true
			}
		}
	}
	return false
}

// blockHasLink 递归判定顶层块是否包含普通链接、Wiki 双链、嵌入或引用式链接定义，
// 使 ResolveGen 变化仅失效真正依赖解析表的块，避免文件增删触发全文档重排。
func blockHasLink(blk markdown.Block) bool {
	if blk.Kind == markdown.BlockLinkDef || blk.Kind == markdown.BlockFrontmatter {
		return true
	}
	const linkMask = markdown.StyleLink | markdown.StyleWikiLink | markdown.StyleEmbed | markdown.StyleImage
	for _, r := range blk.Inline.Runs {
		if r.Style&linkMask != 0 {
			return true
		}
	}
	for _, row := range blk.Rows {
		for _, cell := range row.Cells {
			for _, r := range cell.Runs {
				if r.Style&linkMask != 0 {
					return true
				}
			}
		}
	}
	for _, ch := range blk.Children {
		if blockHasLink(ch) {
			return true
		}
	}
	for _, item := range blk.Items {
		for _, sub := range item.Blocks {
			if blockHasLink(sub) {
				return true
			}
		}
	}
	return false
}

func cloneShiftedBlockX(src *laidBlock, dx float32) *laidBlock {
	if dx == 0 {
		return src
	}
	cp := *src
	cp.colX += dx
	if cp.hasFMToggle {
		cp.fmToggle.X += dx
	}
	if src.tableBar != nil {
		tb := *src.tableBar
		tb.rect.X += dx
		cp.tableBar = &tb
	}
	if len(src.shapes) > 0 {
		shapes := make([]laidShape, len(src.shapes))
		for i, sh := range src.shapes {
			sh.rect.X += dx
			sh.x0 += dx
			sh.x1 += dx
			shapes[i] = sh
		}
		cp.shapes = shapes
	}
	if len(src.frags) > 0 {
		frags := make([]laidFragment, len(src.frags))
		for i, fr := range src.frags {
			fr.x += dx
			frags[i] = fr
		}
		cp.frags = frags
	}
	if len(src.tasks) > 0 {
		tasks := make([]taskHitArea, len(src.tasks))
		for i, tk := range src.tasks {
			tk.rect.X += dx
			tasks[i] = tk
		}
		cp.tasks = tasks
	}
	if len(src.fmLinks) > 0 {
		fms := make([]fmLinkHitArea, len(src.fmLinks))
		for i, fl := range src.fmLinks {
			fl.rect.X += dx
			fms[i] = fl
		}
		cp.fmLinks = fms
	}
	if len(src.scrollers) > 0 {
		scrollers := make([]tableScroller, len(src.scrollers))
		for i, sc := range src.scrollers {
			sc.viewRect.X += dx
			sc.barRect.X += dx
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
