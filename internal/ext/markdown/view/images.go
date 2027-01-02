package view

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"math"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/vault"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp" // 启用静态 WebP 本地图片解码
)

const (
	maxImageFileBytes     = vault.MaxBinarySize
	maxSVGFileBytes       = 2 << 20
	maxImageDecodeSide    = 2560
	maxTallImageSide      = 4096
	maxImageHeaderSide    = 16384
	maxImageHeaderPixels  = uint64(32 << 20)
	maxImageBoxHeight     = float32(4096)
	imageCacheBudgetBytes = 64 << 20
	minSVGCacheWeight     = int64(64 << 10)
	imageCornerRadius     = float32(6)
)

type imageLoadState uint8

const (
	imageLoading imageLoadState = iota
	imageReady
	imageFailed
)

type imageSlot struct {
	relPath    string
	state      imageLoadState
	metaGen    uint64         // 仅在状态、逻辑宽高或错误原因变化时递增，供其他窗格滚动入视口时检测过期排版缓存
	src        ui.ImageSource // *ui.Bitmap 或 *ui.SVG；仅由 imageStore 独占持有，LRU 淘汰时释放像素但保留逻辑宽高
	intrinsicW float32        // 已除以 density 的逻辑宽（DIP）
	intrinsicH float32        // 已除以 density 的逻辑高（DIP）
	pixelBytes int64          // 常驻位图或 SVG 估算字节（参与 64 MiB LRU 预算）
	lastUse    uint64
	inFlight   bool
	cancel     context.CancelFunc
	errReason  string
}

type imageLookup struct {
	state     imageLoadState
	metaGen   uint64
	dispW     float32
	dispH     float32
	relPath   string
	errReason string
}

type visibleImageRef struct {
	relPath string
	state   imageLoadState
	metaGen uint64
}

// imageStore 管理单个 Vault 作用域内的本地图片异步解码、唯一共享位图实例与内存预算 LRU 淘汰。
// 所有方法仅在主线程调用：排版阶段只读 peekLayout、绘制阶段只读 resident、帧后由 scheduleVisibleImages 按需加载视口内图片。
type imageStore struct {
	vaultGen         uint64
	treeVersion      uint64
	assetChangeSeq   uint64
	invalidationGen  uint64
	slots            map[string]*imageSlot
	waiters          map[string]map[*editorSession]struct{}
	visibleBySession map[*editorSession]map[string]struct{}
	useSeq           uint64
	totalBytes       int64
}

func newImageStore() *imageStore {
	return &imageStore{
		slots:            make(map[string]*imageSlot),
		waiters:          make(map[string]map[*editorSession]struct{}),
		visibleBySession: make(map[*editorSession]map[string]struct{}),
	}
}

func (s *imageStore) reset(vaultGen, treeVersion, assetChangeSeq uint64) {
	for _, sl := range s.slots {
		if sl.cancel != nil {
			sl.cancel()
		}
	}
	s.vaultGen = vaultGen
	s.treeVersion = treeVersion
	s.assetChangeSeq = assetChangeSeq
	s.invalidationGen++
	clear(s.slots)
	clear(s.waiters)
	clear(s.visibleBySession)
	s.totalBytes = 0
}

func (s *imageStore) syncAssetChanges(ctrl *app.Controller, sessions map[sessionKey]*editorSession) {
	if ctrl == nil {
		return
	}
	nextSeq, paths, fullReset := ctrl.AssetChangesSince(s.assetChangeSeq)
	changed := false
	if nextSeq != s.assetChangeSeq {
		s.assetChangeSeq = nextSeq
		if fullReset {
			for k, sl := range s.slots {
				if sl.cancel != nil {
					sl.cancel()
				}
				if sl.pixelBytes > 0 {
					s.totalBytes -= sl.pixelBytes
				}
				delete(s.slots, k)
				delete(s.waiters, k)
				changed = true
			}
			s.totalBytes = 0
		} else {
			for _, p := range paths {
				for k, sl := range s.slots {
					if k == p || strings.HasPrefix(k, p+"/") {
						if sl.cancel != nil {
							sl.cancel()
						}
						if sl.pixelBytes > 0 {
							s.totalBytes -= sl.pixelBytes
						}
						sl.src = nil
						sl.pixelBytes = 0
						delete(s.slots, k)
						delete(s.waiters, k)
						changed = true
					}
				}
			}
		}
	}

	treeVer := ctrl.TreeVersion()
	if treeVer != s.treeVersion {
		s.treeVersion = treeVer
		for k, sl := range s.slots {
			if sl.state == imageFailed && !sl.inFlight {
				delete(s.slots, k)
				changed = true
			}
		}
	}

	if changed {
		s.invalidationGen++
		for _, st := range sessions {
			if !st.closed {
				st.onImageAssetUpdated(true)
			}
		}
	}
}

func (s *imageStore) detachSession(st *editorSession) {
	delete(s.visibleBySession, st)
	for rel, set := range s.waiters {
		delete(set, st)
		if len(set) == 0 {
			delete(s.waiters, rel)
			if sl := s.slots[rel]; sl != nil && sl.inFlight {
				if sl.cancel != nil {
					sl.cancel()
					sl.cancel = nil
				}
				sl.inFlight = false
			}
		}
	}
}

func (s *imageStore) clearSessionVisible(st *editorSession) {
	delete(s.visibleBySession, st)
}

func (s *imageStore) setSessionVisible(st *editorSession, relPaths []string) {
	if st == nil || st.closed {
		return
	}
	if len(relPaths) == 0 {
		delete(s.visibleBySession, st)
		return
	}
	set := s.visibleBySession[st]
	if set == nil {
		set = make(map[string]struct{}, len(relPaths))
		s.visibleBySession[st] = set
	} else {
		clear(set)
	}
	for _, p := range relPaths {
		if p != "" {
			set[p] = struct{}{}
		}
	}
}

// needsLayoutRefresh 检查某窗格当前视口内已排版的图片形状是否落后于共享槽位的最新状态/尺寸代际，
// 解决多窗格共享缓存时，未注册为 waiter 的另一窗格滚入图片后仍停留在旧 imageLoading 缓存的问题。
func (s *imageStore) needsLayoutRefresh(refs []visibleImageRef) bool {
	for _, ref := range refs {
		if ref.relPath == "" {
			continue
		}
		if sl := s.slots[ref.relPath]; sl != nil {
			if sl.state != ref.state || sl.metaGen != ref.metaGen {
				return true
			}
		}
	}
	return false
}

// peekLayout 纯只读查询本地图片解析路径与已缓存逻辑尺寸（绝不修改状态或发起 I/O，可安全在排版与 Draw 期间调用）。
func (s *imageStore) peekLayout(docPath, rawDest string) imageLookup {
	relPath, errReason, ok := resolveLocalImageDest(docPath, rawDest)
	if !ok {
		return imageLookup{
			state:     imageFailed,
			relPath:   strings.TrimSpace(rawDest),
			errReason: errReason,
		}
	}
	sl, exists := s.slots[relPath]
	if !exists {
		return imageLookup{
			state:   imageLoading,
			relPath: relPath,
		}
	}
	return imageLookup{
		state:     sl.state,
		metaGen:   sl.metaGen,
		dispW:     sl.intrinsicW,
		dispH:     sl.intrinsicH,
		relPath:   relPath,
		errReason: sl.errReason,
	}
}

// resident 纯只读返回常驻位图/SVG 实例（若已被 LRU 淘汰或尚未就绪则返回 nil），仅供 Draw 期间 O(1) 绘制查询。
func (s *imageStore) resident(relPath string) ui.ImageSource {
	sl := s.slots[relPath]
	if sl == nil || sl.state != imageReady {
		return nil
	}
	return sl.src
}

// requestVisible 仅在非 Draw 阶段（AfterFrame / 滚动后）按需触发当前视口附近图片的解码或重解码，
// 彻底杜绝离屏图片被提前加载以及超过 64 MiB 预算后的无限淘汰-重排抖动循环。
func (s *imageStore) requestVisible(ctrl *app.Controller, st *editorSession, relPaths []string) {
	if ctrl == nil || st == nil || st.closed || len(relPaths) == 0 {
		return
	}
	// 先整体刷新视口内全部图片的 LRU 时间戳，保证本次触发的淘汰优先清理离屏图片。
	for _, relPath := range relPaths {
		if relPath == "" {
			continue
		}
		s.useSeq++
		if sl := s.slots[relPath]; sl != nil {
			sl.lastUse = s.useSeq
		}
	}
	for _, relPath := range relPaths {
		if relPath == "" {
			continue
		}
		sl, exists := s.slots[relPath]
		if !exists {
			s.useSeq++
			sl = &imageSlot{
				relPath: relPath,
				state:   imageLoading,
				lastUse: s.useSeq,
			}
			s.slots[relPath] = sl
		}
		if (sl.state == imageLoading || (sl.state == imageReady && sl.src == nil)) && !sl.inFlight {
			s.startLoad(ctrl, st, sl)
		} else if sl.inFlight {
			s.addWaiter(relPath, st)
		}
	}
}

func (s *imageStore) addWaiter(relPath string, st *editorSession) {
	if st == nil || st.closed {
		return
	}
	set := s.waiters[relPath]
	if set == nil {
		set = make(map[*editorSession]struct{})
		s.waiters[relPath] = set
	}
	set[st] = struct{}{}
}

func (s *imageStore) startLoad(ctrl *app.Controller, st *editorSession, sl *imageSlot) {
	if ctrl == nil || st == nil || st.postFn == nil {
		sl.state = imageFailed
		sl.errReason = "当前无法访问知识库附件"
		return
	}
	relPath := sl.relPath
	post := st.postFn
	reqCtx, cancel := context.WithCancel(context.Background())
	sl.inFlight = true
	sl.cancel = cancel
	s.addWaiter(relPath, st)

	started := ctrl.RunVaultBinaryTask(reqCtx, relPath, maxImageFileBytes, func(vaultGen uint64, data []byte, readErr error) {
		if reqCtx.Err() != nil {
			return
		}
		var (
			src        ui.ImageSource
			natW, natH float32
			pixelBytes int64
			errReason  string
		)
		if readErr != nil {
			errReason = describeImageReadError(readErr)
		} else {
			var decErr error
			src, natW, natH, pixelBytes, decErr = decodeImageSource(relPath, data)
			if decErr != nil {
				errReason = describeImageDecodeError(decErr)
			}
		}
		if reqCtx.Err() != nil {
			return
		}

		post(func() {
			s.finishLoad(vaultGen, relPath, sl, src, natW, natH, pixelBytes, errReason)
		})
	})
	if !started {
		cancel()
		sl.cancel = nil
		sl.inFlight = false
		sl.intrinsicW = 0
		sl.intrinsicH = 0
		sl.state = imageFailed
		sl.errReason = "路径超出知识库安全范围"
		delete(s.waiters, relPath)
	}
}

func (s *imageStore) finishLoad(
	vaultGen uint64,
	relPath string,
	expectedSlot *imageSlot,
	src ui.ImageSource,
	natW, natH float32,
	pixelBytes int64,
	errReason string,
) {
	if vaultGen != s.vaultGen {
		return
	}
	sl, ok := s.slots[relPath]
	if !ok || sl != expectedSlot {
		return
	}
	if sl.cancel != nil {
		sl.cancel()
		sl.cancel = nil
	}
	sl.inFlight = false
	s.useSeq++
	sl.lastUse = s.useSeq

	prevState := sl.state
	prevW, prevH := sl.intrinsicW, sl.intrinsicH
	prevErr := sl.errReason

	if errReason != "" || src == nil || !isFinitePositive(natW) || !isFinitePositive(natH) {
		if sl.pixelBytes > 0 {
			s.totalBytes -= sl.pixelBytes
			sl.pixelBytes = 0
		}
		sl.src = nil
		sl.intrinsicW = 0
		sl.intrinsicH = 0
		sl.state = imageFailed
		sl.errReason = cmp.Or(errReason, "图片解码失败")
	} else {
		if sl.pixelBytes > 0 {
			s.totalBytes -= sl.pixelBytes
		}
		sl.src = src
		sl.intrinsicW = natW
		sl.intrinsicH = natH
		sl.pixelBytes = pixelBytes
		sl.state = imageReady
		sl.errReason = ""
		s.totalBytes += pixelBytes
		s.evictOverBudget(relPath)
	}

	// 仅当状态或布局几何发生真实变化时才失效排版缓存并递增 metaGen；纯像素重载（同尺寸回填）只需重绘，绝不触发重排与循环。
	dimsChanged := prevState != sl.state ||
		prevW != sl.intrinsicW ||
		prevH != sl.intrinsicH ||
		(sl.state == imageFailed && prevErr != sl.errReason)
	if dimsChanged {
		sl.metaGen++
	}

	waiters := s.waiters[relPath]
	delete(s.waiters, relPath)
	for st := range waiters {
		if !st.closed && st.vaultGen == vaultGen {
			st.onImageAssetUpdated(dimsChanged)
		}
	}
}

// evictOverBudget 按两趟 LRU 释放超出内存预算的位图/SVG 实例（保留逻辑尺寸防跳动）：
// 第一趟优先淘汰所有已挂载窗格当前视口之外的离屏图片；仅当全部可见图片本身超出 64 MiB 硬上限时，
// 第二趟才按 LRU 回收其余可见槽位，兼顾多窗格体验与内存上限红线。
func (s *imageStore) evictOverBudget(keepPath string) {
	if s.totalBytes <= imageCacheBudgetBytes {
		return
	}
	visible := make(map[string]struct{}, 8)
	for st, set := range s.visibleBySession {
		if st == nil || st.closed {
			continue
		}
		for p := range set {
			visible[p] = struct{}{}
		}
	}
	var offscreen, onscreen []*imageSlot
	for k, sl := range s.slots {
		if k == keepPath || sl.src == nil || sl.pixelBytes <= 0 {
			continue
		}
		if _, isVis := visible[k]; isVis {
			onscreen = append(onscreen, sl)
		} else {
			offscreen = append(offscreen, sl)
		}
	}
	evictPass := func(cands []*imageSlot) {
		slices.SortFunc(cands, func(a, b *imageSlot) int {
			return cmp.Compare(a.lastUse, b.lastUse)
		})
		for _, sl := range cands {
			if s.totalBytes <= imageCacheBudgetBytes {
				break
			}
			sl.src = nil
			s.totalBytes -= sl.pixelBytes
			sl.pixelBytes = 0
		}
	}
	evictPass(offscreen)
	if s.totalBytes > imageCacheBudgetBytes {
		evictPass(onscreen)
	}
}

// resolveLocalImageDest 将 Markdown 图片目标解析为 Vault 内安全相对路径，明确拒绝外链与越界路径。
func resolveLocalImageDest(docPath, rawDest string) (relPath, reason string, ok bool) {
	dest := strings.TrimSpace(rawDest)
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") && len(dest) >= 2 {
		dest = strings.TrimSpace(dest[1 : len(dest)-1])
	}
	if dest == "" {
		return "", "图片路径为空", false
	}
	if hasURLScheme(dest) {
		return "", "仅支持加载知识库内本地图片", false
	}
	if before, _, found := strings.Cut(dest, "#"); found {
		dest = before
	}
	if before, _, found := strings.Cut(dest, "?"); found {
		dest = before
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", "图片路径为空", false
	}
	if unescaped, err := url.PathUnescape(dest); err == nil {
		dest = unescaped
	}
	dest = strings.ReplaceAll(dest, "\\", "/")

	var joined string
	if strings.HasPrefix(dest, "/") {
		joined = strings.TrimPrefix(dest, "/")
	} else {
		baseDir := path.Dir(path.Clean(docPath))
		if baseDir == "." || baseDir == "" || baseDir == "/" {
			joined = dest
		} else {
			joined = baseDir + "/" + dest
		}
	}
	cleaned, err := vault.CleanDocPath(path.Clean(joined))
	if err != nil {
		return "", "图片路径超出知识库范围", false
	}
	return cleaned, "", true
}

func hasURLScheme(raw string) bool {
	scheme, _, found := strings.Cut(raw, ":")
	if !found || scheme == "" {
		return false
	}
	for i := range len(scheme) {
		ch := scheme[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isRest := isAlpha || (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.'
		if (i == 0 && !isAlpha) || (i > 0 && !isRest) {
			return false
		}
	}
	return true
}

func describeImageReadError(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "文件不存在"
	case errors.Is(err, vault.ErrTooLarge):
		return "图片超过 32 MiB 上限"
	case errors.Is(err, vault.ErrSymlinkEscape), errors.Is(err, vault.ErrInvalidPath):
		return "路径超出知识库安全范围"
	default:
		return "无法读取图片文件"
	}
}

var (
	errImageTooLargeDims = errors.New("image dimensions exceed safe cap")
	errSVGTooLarge       = errors.New("svg file exceeds safe cap")
)

func describeImageDecodeError(err error) string {
	switch {
	case errors.Is(err, errSVGTooLarge):
		return "SVG 文件超过 2 MiB 安全上限"
	case errors.Is(err, errImageTooLargeDims):
		return "图片尺寸超过安全上限"
	default:
		return "不支持的图片格式或文件已损坏"
	}
}

func isFinitePositive(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v > 0
}

func decodeImageSource(relPath string, data []byte) (ui.ImageSource, float32, float32, int64, error) {
	if isSVGPayload(relPath, data) {
		if len(data) > maxSVGFileBytes {
			return nil, 0, 0, 0, errSVGTooLarge
		}
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		w, h := ui.ImageSize(svg)
		if !isFinitePositive(w) || !isFinitePositive(h) || w > maxImageHeaderSide || h > maxImageHeaderSide {
			return nil, 0, 0, 0, errImageTooLargeDims
		}
		memBytes := max(int64(len(data))*4, minSVGCacheWeight)
		return svg, w, h, memBytes, nil
	}

	// 解码位图前先以 DecodeConfig 严格校验宽高与像素总数，防止高压缩比解压缩炸弹耗尽内存。
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, 0, errors.New("无法读取图片尺寸")
	}
	if cfg.Width > maxImageHeaderSide || cfg.Height > maxImageHeaderSide ||
		uint64(cfg.Width)*uint64(cfg.Height) > maxImageHeaderPixels {
		return nil, 0, 0, 0, errImageTooLargeDims
	}

	maxSide := maxImageDecodeSide
	// 手机/网页长截图纵横比悬殊，放宽纵边解码上限避免横向被压糊。
	if cfg.Height > cfg.Width*3 && cfg.Width <= 2048 {
		maxSide = min(cfg.Height, maxTallImageSide)
	}
	bmp, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	bw, bh := bmp.Size()
	if bw <= 0 || bh <= 0 {
		return nil, 0, 0, 0, errors.New("位图尺寸为空")
	}
	density := detectImageDensity(relPath, data)
	scaleUp := float32(1)
	origLong := max(cfg.Width, cfg.Height)
	decLong := max(bw, bh)
	if origLong > decLong && decLong > 0 {
		scaleUp = float32(origLong) / float32(decLong)
	}
	natW := max(16, float32(bw)*scaleUp/density)
	natH := max(16, float32(bh)*scaleUp/density)
	if !isFinitePositive(natW) || !isFinitePositive(natH) {
		return nil, 0, 0, 0, errImageTooLargeDims
	}
	return bmp, natW, natH, int64(bw) * int64(bh) * 4, nil
}

func isSVGPayload(relPath string, data []byte) bool {
	if strings.HasSuffix(strings.ToLower(relPath), ".svg") {
		return true
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 256 {
		trimmed = trimmed[:256]
	}
	lower := bytes.ToLower(trimmed)
	return bytes.HasPrefix(lower, []byte("<svg")) ||
		(bytes.HasPrefix(lower, []byte("<?xml")) && bytes.Contains(lower, []byte("<svg")))
}

// detectImageDensity 识别文件名 @2x/@3x 后缀与 PNG pHYs 分辨率（对齐 Winc），
// 使 macOS Retina 截图等高分图片在阅读列内按 1:1 清晰显示而非放大两倍发虚。
func detectImageDensity(relPath string, data []byte) float32 {
	lower := strings.ToLower(relPath)
	stem := lower
	if base, _, ok := strings.CutLast(lower, "."); ok {
		stem = base
	}
	switch {
	case strings.HasSuffix(stem, "@3x"):
		return 3
	case strings.HasSuffix(stem, "@2x"):
		return 2
	}
	if dpi := parsePNGDPI(data); dpi >= 130 {
		return clampF32(float32(math.Round(dpi/72.0)), 1, 4)
	}
	return 1
}

var pngSig = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

func parsePNGDPI(data []byte) float64 {
	if len(data) < len(pngSig)+12 || !bytes.Equal(data[:8], pngSig) {
		return 0
	}
	off := 8
	for off+12 <= len(data) {
		chunkLen := int(binary.BigEndian.Uint32(data[off : off+4]))
		chunkType := string(data[off+4 : off+8])
		dataStart := off + 8
		if chunkLen < 0 || dataStart+chunkLen+4 > len(data) {
			return 0
		}
		if chunkType == "pHYs" && chunkLen == 9 {
			unit := data[dataStart+8]
			if unit == 1 {
				ppuX := binary.BigEndian.Uint32(data[dataStart : dataStart+4])
				if ppuX > 0 {
					return float64(ppuX) * 0.0254
				}
			}
			return 0
		}
		if chunkType == "IDAT" || chunkType == "IEND" {
			return 0
		}
		off = dataStart + chunkLen + 4
	}
	return 0
}

// fitImageBox 将图片逻辑尺寸按阅读列或容器宽度等比收敛，不超过可用宽度与安全最大高度且不放大。
func fitImageBox(natW, natH, maxW float32) (float32, float32) {
	if !isFinitePositive(maxW) {
		maxW = 320
	}
	if !isFinitePositive(natW) || !isFinitePositive(natH) {
		return min(maxW, 320), imageSlotH
	}
	w, h := natW, natH
	if w > maxW {
		scale := maxW / w
		w = maxW
		h = max(16, h*scale)
	}
	if h > maxImageBoxHeight {
		scale := maxImageBoxHeight / h
		h = maxImageBoxHeight
		w = max(16, w*scale)
	}
	if !isFinitePositive(w) || !isFinitePositive(h) {
		return min(maxW, 320), imageSlotH
	}
	return w, h
}

// supportedClipboardImageExt 检查本地文件扩展名是否为支持粘贴保存的常见图片格式。
func supportedClipboardImageExt(filePath string) (string, bool) {
	_, ext, ok := strings.CutLast(strings.ToLower(filePath), ".")
	if !ok {
		return "", false
	}
	switch ext {
	case "png", "jpg", "jpeg", "webp", "gif", "svg":
		return ext, true
	default:
		return "", false
	}
}

// clipboardImageAltFromPath 从本地文件名提取不含扩展名的默认 alt 文本。
func clipboardImageAltFromPath(filePath string) string {
	norm := strings.ReplaceAll(filePath, "\\", "/")
	base := path.Base(norm)
	if stem, _, ok := strings.CutLast(base, "."); ok && stem != "" {
		return stem
	}
	return "image"
}
