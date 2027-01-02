// Package view 实现 Cella 自研 Markdown 所见即所得编辑器的 MyGo 1.0 原生渲染与交互适配层。
// 本包直接基于 MyGo 的 ShapeRichText、Painter.TextSpans 与 Element.TextInputClient 构建，
// 共享 internal/core/text.Buffer 与 History，不直接执行文件 I/O，所有编辑经 app.Controller 派发。
package view

import (
	"hash/fnv"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"cella/internal/app"
	"cella/internal/core/text"
	"cella/internal/core/workspace"
	"cella/internal/ext/markdown"
	cellaUI "cella/internal/ui"
	"github.com/egoist/mygo/ui"
)

// asyncParseThreshold 基于实测基准（100 KB 全量解析约 4 ms，250 KB 约 8.4 ms，500 KB 约 17.2 ms）：
// 超过 128 KB 的文档冷打开或编辑时交由后台独立 Engine 解析，避免阻塞主线程帧率；
// 常规中小文档继续主线程同步增量解析，保持零帧延迟。
const asyncParseThreshold = 128 * 1024

type sessionKey struct {
	paneID workspace.PaneID
	sessID app.SessionID
}

// cacheKey 唯一标识一个非活动顶层块的排版缓存条目（docs/modules/01-markdown-editor.md §7.1）。
type cacheKey struct {
	blockHash  uint64
	layoutW    int32 // 精确到 0.5 DIP（乘 2 取整）
	viewportW  int32 // 仅含表格的块纳入视口宽，保障宽表溢白同步，其余块按列宽复用并平移 colX
	themeGen   uint64
	fontGen    uint64
	assetGen   uint64
	resolveGen uint64
}

// editorSession 保存单个打开 Markdown 文档会话的解析状态、排版缓存、光标选区、
// 滚动位置与 IME 组字状态；按 (PaneID, SessionID) 保活以便切换标签后无缝恢复。
type editorSession struct {
	vaultGen uint64
	paneID   workspace.PaneID
	sessID   app.SessionID
	docPath  string
	ctrl     *app.Controller
	images   *imageStore

	buf        *text.Buffer
	lastBufRev uint64
	lastTxSeq  uint64
	engine     *markdown.Engine
	doc        *markdown.Document
	drift      markdown.Drift
	linkDefs   string

	// 光标、选区与 Winc 交互状态
	sel             text.Selection
	affinity        ui.TextAffinity
	active          bool // Winc 只读休眠态：打开文档默认 false，直至点击、按键或输入才显现光标与 Reveal
	dragging        bool
	dragFrozenCaret int // 鼠标拖选期间冻结 Reveal 位置，松手后再按落点局部揭露
	goalX           float32
	hasGoalX        bool
	focused         bool
	locked          bool
	sourceMode      bool

	// 视口与滚动状态（自管虚拟视口，避免外层 ScrollView 延迟 1 帧导致 Reveal 跳动）
	scrollY      float32
	viewportW    float32
	viewportH    float32
	bodyContentH float32 // 不含底部过滚留白的文档主体高度，供纯纵向 Resize O(1) 刷新 contentH
	contentH     float32
	scrollDrag   bool
	scrollDragY0 float32
	scrollDragS0 float32
	lastHoverPt  ui.Point
	pointerIn    bool
	lastInputAt  time.Time

	// 最近一次 Shift+Enter 记录，用于区分段内软换行与段落间空行（对齐 Winc soft_break）
	softBreakRev uint64
	softBreakPos int

	// 悬停状态追踪：用于代码块语言角标与属性折叠行仅在悬停时浮现，避免普通鼠标移动频繁重绘
	hoverOnCodeCard  bool
	hoverOnScrollbar bool
	hoverOnFMToggle  bool
	hoverTableKey    int

	// 文档顶部属性区折叠状态（会话内保持，切换文档或重新加载时重置为展开）
	frontmatterCollapsed bool

	// 宽表独立水平滚动状态（按表格起始字节偏移索引，并在增量编辑时经 Transaction.MapOffset 追踪迁移）
	tableScrollX     map[int]float32
	tableBarDrag     bool
	tableBarDragKey  int
	tableBarDragX0   float32
	tableBarDragS0   float32
	tableBarDragMax  float32
	tableBarDragSpan float32

	// IME 组字状态（逻辑文档 = buf[:origMin] + preedit + buf[origMax:]）
	composing        bool
	preedit          string
	preeditSel       [2]int // UTF-8 字节相对 preedit
	replaceOriginSel text.Selection
	unmarkCoalesce   bool
	unmarkRev        uint64
	unmarkRange      [2]int // UnmarkText 提交后的字节范围，供 GTK/IMM32 紧随的 ReplaceText 合并单步撤销

	// 页内查找高亮快照（仅绘制层叠加，不失效块级文本整形缓存）
	findMatches       []cellaUI.FindMatch
	findCurrent       int
	lastJumpSeq       uint64
	pendingJumpActive bool
	pendingJump       cellaUI.DocJumpTarget

	// 会话级排版缓存与失效代际
	cache               map[cacheKey]*laidBlock
	themeGen            uint64
	themeSig            string
	fontGen             uint64
	fontSig             string
	assetGen            uint64
	resolveGen          uint64
	lastIndexResolveGen uint64
	wikiDismissedAt     int

	// 大文档后台快照解析协调（仅主线程读写；后台协程仅持只读 *text.Snapshot 与独立 Engine）
	postFn        func(func())
	repaintFn     func()
	parseInFlight bool
	parseNeedNext bool
	closed        bool

	// 当前帧顶层块排版结果与布局参数签名
	laid            []laidEntry
	laidValid       bool
	lastLayoutW     float32
	lastLayoutH     float32
	lastLayoutRev   uint64
	lastReadW       int
	lastCaret       int
	lastActive      bool
	lastSource      bool
	lastPreedit     string
	lastFMCollapsed bool

	// 异步图片加载完成触发重排时的视口顶块锚点，防止上方图片撑开导致正在阅读的段落跳动。
	pendingImgAnchorValid    bool
	pendingImgAnchorDocStart int
	pendingImgAnchorScreenY  float32
}

func newEditorSession(paneID workspace.PaneID, vaultGen uint64, ctrl *app.Controller, images *imageStore, sess *app.DocSession, postFn func(func())) *editorSession {
	st := &editorSession{
		vaultGen:            vaultGen,
		paneID:              paneID,
		sessID:              sess.ID,
		docPath:             sess.DocPath,
		ctrl:                ctrl,
		images:              images,
		engine:              markdown.NewEngine(),
		cache:               make(map[cacheKey]*laidBlock),
		tableScrollX:        make(map[int]float32),
		hoverTableKey:       -1,
		wikiDismissedAt:     -1,
		postFn:              postFn,
		resolveGen:          1,
		lastIndexResolveGen: ctrl.IndexResolveGen(),
		themeGen:            1,
		fontGen:             1,
		assetGen:            1,
	}
	st.syncFromSession(sess, vaultGen)
	return st
}

// close 标记会话已关闭，使仍在途的大文档后台解析结果与图片通知在回主线程时立即丢弃。
func (st *editorSession) close() {
	st.closed = true
	st.repaintFn = nil
	st.parseInFlight = false
	st.parseNeedNext = false
	if st.images != nil {
		st.images.detachSession(st)
	}
}

// onImageAssetUpdated 在本地图片解码完成或失败状态变更时按需失效图片块缓存或仅触发重绘；
// 当图片曾被 LRU 淘汰后以相同尺寸重新加载时（dimsChanged == false），仅重绘而不失效缓存。
func (st *editorSession) onImageAssetUpdated(dimsChanged bool) {
	if st.closed {
		return
	}
	if dimsChanged {
		st.assetGen++
		if st.laidValid && !st.sourceMode && st.scrollY > 4 && len(st.laid) > 0 && !st.pendingImgAnchorValid {
			for _, ent := range st.laid {
				if ent.y+ent.block.height > st.scrollY {
					st.pendingImgAnchorValid = true
					st.pendingImgAnchorDocStart = ent.block.docStart
					st.pendingImgAnchorScreenY = ent.y - st.scrollY
					break
				}
			}
		}
		st.laidValid = false
	}
	if st.repaintFn != nil {
		st.repaintFn()
	}
}

// visibleImages 返回当前视口（含上下 200 DIP 预加载缓冲）内所有本地图片形状的去重状态快照。
func (st *editorSession) visibleImages() []visibleImageRef {
	if st.sourceMode || len(st.laid) == 0 {
		return nil
	}
	first, last := st.visibleEntryRange(200)
	var out []visibleImageRef
	var seen map[string]int
	for i := first; i < last; i++ {
		for _, sh := range st.laid[i].block.shapes {
			if sh.kind != shapeImageBox || sh.relPath == "" {
				continue
			}
			if seen == nil {
				seen = make(map[string]int, 4)
			}
			if idx, dup := seen[sh.relPath]; dup {
				// 同一相对路径在当前视口出现多次时，若其中任意实例仍停留在较旧状态/代际，保留较旧者以触发刷新。
				if sh.imgMetaGen < out[idx].metaGen || sh.imgState != out[idx].state {
					out[idx] = visibleImageRef{relPath: sh.relPath, state: sh.imgState, metaGen: sh.imgMetaGen}
				}
				continue
			}
			seen[sh.relPath] = len(out)
			out = append(out, visibleImageRef{
				relPath: sh.relPath,
				state:   sh.imgState,
				metaGen: sh.imgMetaGen,
			})
		}
	}
	return out
}

// isParsePending 报告大文档后台解析是否尚未追上最新 Buffer 修订；
// 在此短暂窗口内结构化按键按规范安全降级为普通文本编辑，不做猜测性补全。
func (st *editorSession) isParsePending() bool {
	return st.parseInFlight || !st.drift.Empty() || (st.doc == nil && st.buf != nil && st.buf.Len() > 0)
}

func (st *editorSession) scheduleAsyncParse(snap *text.Snapshot) {
	if st.closed || st.postFn == nil || snap == nil {
		return
	}
	if st.parseInFlight {
		st.parseNeedNext = true
		return
	}
	st.parseInFlight = true
	st.parseNeedNext = false
	post := st.postFn
	vaultGen := st.vaultGen
	sessID := st.sessID
	bufPtr := st.buf
	targetRev := snap.Revision

	go func() {
		// 后台使用独立无状态 Engine 解析只读不可变 Snapshot，绝不触碰主线程会话状态。
		eng := markdown.NewEngine()
		doc := eng.Parse(snap)
		post(func() {
			st.applyAsyncParseResult(vaultGen, sessID, bufPtr, targetRev, doc)
		})
	}()
}

func (st *editorSession) applyAsyncParseResult(vaultGen uint64, sessID app.SessionID, bufPtr *text.Buffer, rev uint64, doc *markdown.Document) {
	if st.closed || st.vaultGen != vaultGen || st.sessID != sessID || st.buf != bufPtr {
		return
	}
	st.parseInFlight = false

	// 若后台解析在途期间 Buffer 已前进到更新修订，严格丢弃过期结果并立即按最新快照补排一次。
	if rev != st.lastBufRev {
		st.parseNeedNext = false
		if st.buf != nil {
			st.scheduleAsyncParse(st.buf.Snapshot())
		}
		return
	}

	st.doc = doc
	if doc != nil {
		if doc.LinkDefs != st.linkDefs {
			st.linkDefs = doc.LinkDefs
			st.resolveGen++
		}
		st.drift.Reset(doc.Revision)
		if st.pendingJumpActive && st.buf != nil {
			target := resolveJumpOffset(st, st.pendingJump)
			st.sel = text.Caret(target)
			st.active = true
		}
	}
	st.laidValid = false
	if st.parseNeedNext {
		st.parseNeedNext = false
		if st.buf != nil && st.buf.Revision() != rev {
			st.scheduleAsyncParse(st.buf.Snapshot())
		}
	}
	if st.repaintFn != nil {
		st.repaintFn()
	}
}

// syncFromSession 将主线程 app.DocSession 的共享 Buffer 与最新事务同步到编辑器状态。
// 返回（状态是否有变化, 是否包含当前窗格自身发起的事务），供视图在异步编辑回执后及时将光标滚入可视区。
func (st *editorSession) syncFromSession(sess *app.DocSession, vaultGen uint64) (changed bool, localEdited bool) {
	if sess == nil || sess.Buf == nil {
		return false, false
	}
	if st.docPath != sess.DocPath {
		st.docPath = sess.DocPath
		st.resolveGen++
		st.laidValid = false
		changed = true
	}
	if st.locked != sess.FileOpLocked {
		st.locked = sess.FileOpLocked
		changed = true
	}

	snap := sess.Buf.Snapshot()
	if st.buf != sess.Buf || st.vaultGen != vaultGen {
		// 新会话或外部重载：重置解析器、清空缓存并回到 Winc 只读休眠态。
		st.vaultGen = vaultGen
		st.buf = sess.Buf
		st.lastBufRev = snap.Revision
		st.lastTxSeq = sess.LastTxSeq
		st.parseInFlight = false
		st.parseNeedNext = false
		st.drift = markdown.Drift{}
		clear(st.cache)
		clear(st.tableScrollX)
		st.tableBarDrag = false
		st.hoverTableKey = -1
		st.hoverOnFMToggle = false
		st.frontmatterCollapsed = false
		st.pendingJumpActive = false
		st.clearComposingLocal()
		st.sel = text.Caret(0)
		st.affinity = ui.TextDownstream
		st.active = false
		st.dragging = false
		st.hasGoalX = false
		st.laidValid = false

		if len(snap.Text) >= asyncParseThreshold && st.postFn != nil {
			st.engine = nil
			st.doc = nil
			st.linkDefs = ""
			st.scheduleAsyncParse(snap)
		} else {
			st.engine = markdown.NewEngine()
			st.doc = st.engine.Parse(snap)
			st.linkDefs = st.doc.LinkDefs
		}
		return true, false
	}

	if snap.Revision != st.lastBufRev || sess.LastTxSeq != st.lastTxSeq {
		useAsync := (len(snap.Text) >= asyncParseThreshold || st.parseInFlight) && st.postFn != nil
		txs, contiguous := sess.TxsSince(st.lastTxSeq)
		if contiguous && len(txs) > 0 {
			for _, ent := range txs {
				if len(ent.Tx.Changes) == 0 {
					continue
				}
				if !ent.MapAllPanes && (ent.OriginPaneID == 0 || ent.OriginPaneID == st.paneID) {
					// 本窗格发起的编辑/撤销/重做直接采纳目标选区；系统级全窗格改写（MapAllPanes=true）始终走偏移映射。
					st.sel = ent.Tx.AfterSel
					localEdited = true
				} else {
					// 同文档另一窗格连续编辑时先跨全部事务串联映射，循环结束再统一按最终 Buffer 钳制：
					// 非空选区采用起点右偏、终点左偏，避免紧贴选区边界补齐竖线或插入前缀时把新增符号吞入选区。
					if st.sel.Empty() {
						st.sel = text.Caret(ent.Tx.MapOffset(st.sel.Head, false))
					} else {
						rev := st.sel.Reversed()
						s0 := ent.Tx.MapOffset(st.sel.Min(), true)
						s1 := ent.Tx.MapOffset(st.sel.Max(), false)
						if s1 < s0 {
							s1 = s0
						}
						if rev {
							st.sel = text.Selection{Anchor: s1, Head: s0}
						} else {
							st.sel = text.Selection{Anchor: s0, Head: s1}
						}
					}
				}
				if len(st.tableScrollX) > 0 {
					remapped := make(map[int]float32, len(st.tableScrollX))
					for k, v := range st.tableScrollX {
						remapped[ent.Tx.MapOffset(k, false)] = v
					}
					st.tableScrollX = remapped
				}
				if useAsync && st.doc != nil {
					st.drift.Push(ent.Tx)
				}
			}
			st.sel = clampSelection(st.sel, st.buf)
			if useAsync {
				st.engine = nil
			} else {
				if st.engine == nil {
					st.engine = markdown.NewEngine()
				}
				if len(txs) == 1 && st.doc != nil && len(txs[0].Tx.Changes) > 0 {
					st.doc = st.engine.ApplyEdit(snap, txs[0].Tx)
				} else {
					st.doc = st.engine.Parse(snap)
				}
				st.drift = markdown.Drift{}
			}
		} else {
			st.sel = clampSelection(st.sel, st.buf)
			if useAsync {
				st.doc = nil
				st.engine = nil
				st.drift = markdown.Drift{}
			} else {
				if st.engine == nil {
					st.engine = markdown.NewEngine()
				}
				st.doc = st.engine.Parse(snap)
				st.drift = markdown.Drift{}
			}
		}
		st.lastBufRev = snap.Revision
		st.lastTxSeq = sess.LastTxSeq
		st.laidValid = false
		if useAsync {
			st.scheduleAsyncParse(snap)
		} else if st.doc != nil && st.doc.LinkDefs != st.linkDefs {
			st.linkDefs = st.doc.LinkDefs
			st.resolveGen++
		}
		changed = true
	}
	return changed, localEdited
}

func (st *editorSession) tableScrollOffset(sc tableScroller) float32 {
	maxSX := max(0, sc.contentW-sc.viewRect.W)
	if maxSX <= 0.5 || st.tableScrollX == nil {
		return 0
	}
	return clampF32(st.tableScrollX[sc.key], 0, maxSX)
}

func (st *editorSession) setTableScrollOffset(sc tableScroller, v float32) float32 {
	maxSX := max(0, sc.contentW-sc.viewRect.W)
	clamped := clampF32(v, 0, maxSX)
	if st.tableScrollX == nil {
		st.tableScrollX = make(map[int]float32)
	}
	if clamped <= 0.5 {
		delete(st.tableScrollX, sc.key)
		return 0
	}
	st.tableScrollX[sc.key] = clamped
	return clamped
}

func (st *editorSession) tableThumbRect(sc tableScroller, blkY float32) (thumb ui.Rect, trackSpan float32, ok bool) {
	maxSX := sc.contentW - sc.viewRect.W
	if maxSX <= 0.5 || sc.barRect.W <= 32 {
		return ui.Rect{}, 0, false
	}
	ratio := sc.viewRect.W / sc.contentW
	thumbW := max(28, min(sc.barRect.W, sc.barRect.W*ratio))
	trackSpan = max(1, sc.barRect.W-thumbW)
	frac := st.tableScrollOffset(sc) / maxSX
	return ui.Rect{
		X: sc.barRect.X + frac*trackSpan,
		Y: blkY + sc.barRect.Y,
		W: thumbW,
		H: sc.barRect.H,
	}, trackSpan, true
}

func (st *editorSession) isSoftBreakAt(pos int) bool {
	return st.buf != nil && st.softBreakRev != 0 && st.buf.Revision() == st.softBreakRev && st.softBreakPos == pos
}

func (st *editorSession) recordSoftBreak(pos int) {
	if st.buf == nil {
		return
	}
	st.softBreakRev = st.buf.Revision()
	st.softBreakPos = pos
}

func (st *editorSession) clearSoftBreak() {
	st.softBreakRev = 0
	st.softBreakPos = 0
}

func (st *editorSession) clearComposingLocal() {
	st.composing = false
	st.preedit = ""
	st.preeditSel = [2]int{0, 0}
	st.replaceOriginSel = text.Selection{}
	st.unmarkCoalesce = false
	st.unmarkRev = 0
	st.unmarkRange = [2]int{0, 0}
}

func (st *editorSession) revealCaret() int {
	if st.dragging {
		return st.dragFrozenCaret
	}
	if st.composing {
		return st.replaceOriginSel.Min()
	}
	return st.sel.Head
}

func (st *editorSession) isRevealActive() bool {
	return st.active || st.composing
}

func (st *editorSession) snapText() string {
	if st.buf == nil {
		return ""
	}
	return st.buf.Snapshot().Text
}

// ---- 逻辑文档（含未上屏 IME 组字）UTF-8 / UTF-16 换算 ----

func (st *editorSession) logicalUTF16Len() int {
	if st.buf == nil {
		return 0
	}
	total := st.buf.UTF16Len()
	if !st.composing {
		return total
	}
	origS, origE := st.replaceOriginSel.Min(), st.replaceOriginSel.Max()
	removedU16 := st.buf.ByteToUTF16(origE) - st.buf.ByteToUTF16(origS)
	return total - removedU16 + ui.UTF16Len(st.preedit)
}

// logicalTextForRange 读取逻辑文档在 UTF-16 区间 r 内的文本，安全钳制 math.MaxInt 并返回实际读取范围。
func (st *editorSession) logicalTextForRange(r ui.TextInputRange) (string, ui.TextInputRange) {
	if st.buf == nil {
		return "", ui.TextInputRange{}
	}
	r = normalizeRange(r)
	total := st.logicalUTF16Len()
	start := min(r.Start, total)
	end := min(r.End, total)
	if start > end {
		start = end
	}

	if !st.composing {
		bStart := st.buf.UTF16ToByte(start)
		bEnd := st.buf.UTF16ToByte(end)
		actual := ui.TextInputRange{
			Start: st.buf.ByteToUTF16(bStart),
			End:   st.buf.ByteToUTF16(bEnd),
		}
		return st.buf.Slice(bStart, bEnd), actual
	}

	origS, origE := st.replaceOriginSel.Min(), st.replaceOriginSel.Max()
	compStartU16 := st.buf.ByteToUTF16(origS)
	compLenU16 := ui.UTF16Len(st.preedit)
	compEndU16 := compStartU16 + compLenU16
	origEndU16 := st.buf.ByteToUTF16(origE)

	snapU16 := func(u int) int {
		switch {
		case u <= compStartU16:
			return st.buf.ByteToUTF16(st.buf.UTF16ToByte(u))
		case u <= compEndU16:
			return compStartU16 + ui.UTF16Len(st.preedit[:ui.UTF16ByteOffset(st.preedit, u-compStartU16)])
		default:
			bufU := origEndU16 + (u - compEndU16)
			return compEndU16 + (st.buf.ByteToUTF16(st.buf.UTF16ToByte(bufU)) - origEndU16)
		}
	}
	aStart := snapU16(start)
	aEnd := snapU16(end)
	if aStart > aEnd {
		aStart = aEnd
	}

	var out strings.Builder
	// 1. 组字前正文段
	if aStart < compStartU16 {
		segEnd := min(aEnd, compStartU16)
		out.WriteString(st.buf.Slice(st.buf.UTF16ToByte(aStart), st.buf.UTF16ToByte(segEnd)))
	}
	// 2. 组字中段
	if aStart < compEndU16 && aEnd > compStartU16 {
		p0 := ui.UTF16ByteOffset(st.preedit, max(0, aStart-compStartU16))
		p1 := ui.UTF16ByteOffset(st.preedit, min(compLenU16, aEnd-compStartU16))
		if p0 < p1 {
			out.WriteString(st.preedit[p0:p1])
		}
	}
	// 3. 组字后正文段
	if aEnd > compEndU16 {
		segStart := max(aStart, compEndU16)
		b0 := st.buf.UTF16ToByte(origEndU16 + (segStart - compEndU16))
		b1 := st.buf.UTF16ToByte(origEndU16 + (aEnd - compEndU16))
		out.WriteString(st.buf.Slice(b0, b1))
	}
	return out.String(), ui.TextInputRange{Start: aStart, End: aEnd}
}

// resolveLogicalRangeToBuffer 将逻辑文档 UTF-16 范围 r 映射为底层 Buffer 字节区间及需保留的组字前后缀。
func (st *editorSession) resolveLogicalRangeToBuffer(r ui.TextInputRange) (bufStart, bufEnd int, keepBefore, keepAfter string, touchesPreedit bool) {
	if st.buf == nil {
		return 0, 0, "", "", false
	}
	r = normalizeRange(r)
	total := st.logicalUTF16Len()
	start := min(r.Start, total)
	end := min(r.End, total)
	if start > end {
		start = end
	}
	if !st.composing {
		return st.buf.UTF16ToByte(start), st.buf.UTF16ToByte(end), "", "", false
	}

	origS, origE := st.replaceOriginSel.Min(), st.replaceOriginSel.Max()
	compStartU16 := st.buf.ByteToUTF16(origS)
	compLenU16 := ui.UTF16Len(st.preedit)
	compEndU16 := compStartU16 + compLenU16
	origEndU16 := st.buf.ByteToUTF16(origE)

	switch {
	case end < compStartU16:
		return st.buf.UTF16ToByte(start), st.buf.UTF16ToByte(end), "", "", false
	case start > compEndU16:
		b0 := st.buf.UTF16ToByte(origEndU16 + (start - compEndU16))
		b1 := st.buf.UTF16ToByte(origEndU16 + (end - compEndU16))
		return b0, b1, "", "", false
	default:
		// 与组字区相交或相邻：保留组字区未被覆盖的前后片段。
		if start < compStartU16 {
			bufStart = st.buf.UTF16ToByte(start)
		} else {
			bufStart = origS
			p0 := ui.UTF16ByteOffset(st.preedit, start-compStartU16)
			keepBefore = st.preedit[:p0]
		}
		if end > compEndU16 {
			bufEnd = st.buf.UTF16ToByte(origEndU16 + (end - compEndU16))
		} else {
			bufEnd = origE
			p1 := ui.UTF16ByteOffset(st.preedit, end-compStartU16)
			keepAfter = st.preedit[p1:]
		}
		return bufStart, bufEnd, keepBefore, keepAfter, true
	}
}

func normalizeRange(r ui.TextInputRange) ui.TextInputRange {
	s, e := r.Start, r.End
	if s < 0 {
		s = 0
	}
	if e < 0 {
		e = 0
	}
	if s > e {
		s, e = e, s
	}
	return ui.TextInputRange{Start: s, End: e}
}

func clampSelection(sel text.Selection, buf *text.Buffer) text.Selection {
	if buf == nil {
		return text.Caret(0)
	}
	n := buf.Len()
	a := buf.SnapToRuneBoundary(max(0, min(sel.Anchor, n)), false)
	h := buf.SnapToRuneBoundary(max(0, min(sel.Head, n)), false)
	return text.Selection{Anchor: a, Head: h}
}

func hashString64(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

func byteToRuneIndex(s string, byteOff int) int {
	byteOff = max(0, min(byteOff, len(s)))
	return utf8.RuneCountInString(s[:byteOff])
}

func runeToByteIndex(s string, runeIdx int) int {
	if runeIdx <= 0 {
		return 0
	}
	count := 0
	for i := range s {
		if count == runeIdx {
			return i
		}
		count++
	}
	return len(s)
}

func clampF32(v, lo, hi float32) float32 {
	if math.IsNaN(float64(lo)) || math.IsInf(float64(lo), 0) {
		lo = 0
	}
	if math.IsNaN(float64(hi)) || math.IsInf(float64(hi), 0) || hi < lo {
		return lo
	}
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), -1) {
		return lo
	}
	if math.IsInf(float64(v), 1) {
		return hi
	}
	return max(lo, min(v, hi))
}
