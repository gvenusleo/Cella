package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"cella/internal/core/config"
	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
)

const (
	defaultAutoSaveDelay = 1200 * time.Millisecond
	initialRetryBackoff  = 2 * time.Second
	maxRetryBackoff      = 30 * time.Second
	maxAssetReadWorkers  = 4
	maxAssetChangeLog    = 64
)

type assetChangeEntry struct {
	seq  uint64
	path string
}

// Host 抽象平台服务（主线程调度、废纸篓、文件监听与关闭续行），使 internal/app 保持零 GUI 依赖。
type Host interface {
	Post(fn func())
	TrashItem(absPath string) error
	RevealItem(absPath string) error
	WatchVault(ctx context.Context, root string, onBatch func(changes []WatchChange, rootRemoved bool)) error
	OnCloseReady(quit bool)
	OnToast(msg string)
}

// Options 配置 Controller 的持久化路径、时间与可选测试钩子。
type Options struct {
	RegistryPath      string
	AutoSaveDelay     time.Duration
	OverlayIndexDelay time.Duration
	AfterFunc         func(d time.Duration, fn func()) (stop func())
	// SaveFunc 允许测试拦截后台写盘以构造确定性的并发时序；为空时默认调用 Vault.SaveText。
	SaveFunc func(v *vault.Vault, docPath string, data []byte, expected *vault.FileStamp) (vault.FileStamp, error)
}

// PendingKind 描述因等待未保存文档刷盘而暂挂的操作类型。
type PendingKind uint8

const (
	PendingNone PendingKind = iota
	PendingCloseTab
	PendingCloseWindow
	PendingQuitApp
	PendingSwitchVault
	PendingRenameMove
	PendingTrash
)

// PendingPrompt 描述当挂起操作遇到保存失败或冲突时向界面展示的非阻塞确认信息。
type PendingPrompt struct {
	Kind    PendingKind
	Title   string
	Message string
}

type pendingAction struct {
	kind        PendingKind
	paneID      workspace.PaneID
	tabIDs      []workspace.TabID
	targetDir   string
	oldPath     string
	newPath     string
	waitDocs    map[SessionID]bool
	waitFileOps bool
	prompting   bool
	promptInfo  PendingPrompt
}

type vaultScope struct {
	gen                  uint64
	v                    *vault.Vault
	ctx                  context.Context
	cancel               context.CancelFunc
	wg                   *sync.WaitGroup // 追踪全部短时后台读写/扫描任务
	watchWG              *sync.WaitGroup // 追踪常驻文件监听协程，仅在关闭 Vault 取消 ctx 后回收
	assetSem             chan struct{}   // 限制后台附件并发读盘数量，防多图冷打开触发 EMFILE 句柄耗尽
	stateSaving          bool            // 单飞串行写 .cella/state.json，避免高频拖拽乱序覆写
	stateDirty           bool
	stateSeq             atomic.Uint64 // 单调序号，确保同步/异步写盘间绝不出现旧快照覆盖新状态
	stateMu              sync.Mutex
	indexSaving          bool // 单飞串行写 .cella/index.bin，避免并发快照乱序覆写
	indexDirty           bool
	indexSeq             atomic.Uint64
	indexMu              sync.Mutex
	indexDebounceToken   uint64
	indexDebounceStopper func()
}

func (sc *vaultScope) stopIndexSnapshotTimer() {
	if sc == nil {
		return
	}
	sc.indexDebounceToken++
	if sc.indexDebounceStopper != nil {
		sc.indexDebounceStopper()
		sc.indexDebounceStopper = nil
	}
}

// Controller 是 Cella 应用层的纯 Go 单一真相源，所有方法均在主线程调用。
type Controller struct {
	host Host
	opts Options

	registryPath string
	registry     config.VaultRegistry

	vaultGen uint64
	scope    *vaultScope
	cfg      config.VaultConfig
	state    config.VaultState
	ws       *workspace.Workspace
	extReg   *ext.Registry
	idx      *index.Index

	scanSeq                 uint64
	indexEpoch              uint64
	indexScanSeq            uint64
	appliedIndexSeq         uint64
	diskExtractSeq          map[string]uint64
	snapshotNeedsSave       bool
	tree                    []*vault.Node
	assetChangeSeq          uint64
	assetChanges            []assetChangeEntry
	sessions                map[string]*DocSession
	byID                    map[SessionID]*DocSession
	nextSess                SessionID
	loading                 map[string]bool
	loadErrs                map[string]string
	fileOpInFlight          bool
	rewritingPaths          map[string]int
	pendingOpenAfterRewrite map[string]workspace.PaneID
	rootMoved               bool

	settingsOpen bool
	settingsTab  string
	lastError    string
	pending      *pendingAction
	closingNow   bool

	listeners     []func()
	nextCommitter uint64
	committers    map[uint64]func()
}

// NewController 创建应用控制器并加载系统最近 Vault 列表。
func NewController(host Host, opts Options) *Controller {
	if opts.AutoSaveDelay <= 0 {
		opts.AutoSaveDelay = defaultAutoSaveDelay
	}
	if opts.AfterFunc == nil {
		opts.AfterFunc = func(d time.Duration, fn func()) func() {
			t := time.AfterFunc(d, fn)
			return func() { t.Stop() }
		}
	}
	regPath := opts.RegistryPath
	if regPath == "" {
		if p, err := config.DefaultVaultsPath(); err == nil {
			regPath = p
		}
	}
	var reg config.VaultRegistry
	if regPath != "" {
		reg, _ = config.LoadVaultRegistry(regPath)
	}

	c := &Controller{
		host:                    host,
		opts:                    opts,
		registryPath:            regPath,
		registry:                reg,
		cfg:                     config.DefaultVaultConfig(),
		state:                   config.DefaultVaultState(),
		ws:                      workspace.New(),
		extReg:                  ext.NewRegistry(),
		idx:                     index.New(),
		diskExtractSeq:          make(map[string]uint64),
		sessions:                make(map[string]*DocSession),
		byID:                    make(map[SessionID]*DocSession),
		loading:                 make(map[string]bool),
		loadErrs:                make(map[string]string),
		rewritingPaths:          make(map[string]int),
		pendingOpenAfterRewrite: make(map[string]workspace.PaneID),
		settingsTab:             "general",
		committers:              make(map[uint64]func()),
	}
	return c
}

// OnChange 注册状态变更监听，供 internal/ui 同步细粒度信号。
func (c *Controller) OnChange(fn func()) {
	if fn != nil {
		c.listeners = append(c.listeners, fn)
	}
}

// RegisterInputCommitter 注册活动输入提交回调（供编辑视图在挂载期把未上屏 IME 组字同步落盘），
// 返回注销函数供视图卸载时调用。
func (c *Controller) RegisterInputCommitter(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	c.nextCommitter++
	id := c.nextCommitter
	c.committers[id] = fn
	return func() {
		delete(c.committers, id)
	}
}

func (c *Controller) commitActiveInput() {
	if len(c.committers) == 0 {
		return
	}
	fns := make([]func(), 0, len(c.committers))
	for _, fn := range c.committers {
		fns = append(fns, fn)
	}
	for _, fn := range fns {
		fn()
	}
}

func (c *Controller) notify() {
	for _, fn := range c.listeners {
		fn()
	}
}

// TryOpenInitialVault 优先打开指定目录，否则尝试冷启动恢复最近 Vault 列表中的首个有效目录。
func (c *Controller) TryOpenInitialVault(preferredDir string) bool {
	if strings.TrimSpace(preferredDir) != "" {
		if err := c.openVaultImmediate(preferredDir); err == nil {
			return true
		}
	}
	for _, dir := range slices.Clone(c.registry.Recent) {
		if err := c.openVaultImmediate(dir); err == nil {
			return true
		}
	}
	return false
}

// Dispatch 是界面层向控制器提交命令的唯一入口。
func (c *Controller) Dispatch(cmd Command) {
	switch m := cmd.(type) {
	case OpenVaultCmd:
		c.requestSwitchVault(m.Dir)
	case ToggleSidebarCmd:
		c.state.SidebarOpen = !c.state.SidebarOpen
		c.saveVaultStateAsync()
		c.notify()
	case SetSidebarWidthCmd:
		if m.Width >= workspace.SidebarMinWidth && m.Width <= workspace.SidebarMaxWidth {
			c.state.SidebarWidth = m.Width
			c.saveVaultStateAsync()
			c.notify()
		}
	case ToggleInspectorCmd:
		c.state.InspectorOpen = !c.state.InspectorOpen
		c.saveVaultStateAsync()
		c.notify()
	case SetInspectorWidthCmd:
		if m.Width >= workspace.InspectorMinWidth && m.Width <= workspace.InspectorMaxWidth {
			c.state.InspectorWidth = m.Width
			c.saveVaultStateAsync()
			c.notify()
		}
	case SetInspectorTabCmd:
		switch m.Tab {
		case "outline", "backlinks", "info":
			if c.state.InspectorTab != m.Tab {
				c.state.InspectorTab = m.Tab
				c.saveVaultStateAsync()
				c.notify()
			}
		}
	case RebuildIndexCmd:
		c.rebuildIndex()
	case OpenDocCmd:
		c.openDoc(m.PaneID, m.DocPath)
	case CreateDocCmd:
		c.createDoc(m.PaneID, m.DocPath, m.Initial, m.OpenIfExists)
	case CreateFolderCmd:
		c.createFolder(m.DirPath)
	case RenameOrMoveCmd:
		c.requestRenameOrMove(m.OldPath, m.NewPath)
	case TrashDocCmd:
		c.requestTrashDoc(m.DocPath)
	case RevealDocCmd:
		c.revealDoc(m.DocPath)
	case ActivateTabCmd:
		c.commitActiveInput()
		if c.ws.ActivateTab(m.PaneID, m.TabID) {
			if p := c.ws.FindPane(m.PaneID); p != nil {
				if tab := p.ActiveTab(); tab != nil {
					c.ensureSessionLoaded(m.PaneID, tab.DocPath)
				}
			}
			c.saveVaultStateAsync()
			c.notify()
		}
	case CloseTabCmd:
		c.requestCloseTab(m.PaneID, m.TabID)
	case CloseTabsCmd:
		c.requestCloseTabs(m.PaneID, m.KeepTabID)
	case ReorderTabCmd:
		if c.ws.ReorderTab(m.PaneID, m.FromIdx, m.ToIdx) {
			c.saveVaultStateAsync()
			c.notify()
		}
	case MoveTabToPaneCmd:
		c.moveTabToPane(m)
	case SplitPaneCmd:
		c.splitPane(m)
	case SplitMoveTabCmd:
		c.splitMoveTab(m)
	case FocusPaneCmd:
		c.focusPane(m.PaneID)
	case ClosePaneCmd:
		c.closePane(m.PaneID)
	case SetSplitShareCmd:
		if c.ws.SetSplitShare(m.SplitID, m.Share) {
			c.saveVaultStateAsync()
			c.notify()
		}
	case ResetSplitShareCmd:
		if c.ws.ResetSplitShare(m.SplitID) {
			c.saveVaultStateAsync()
			c.notify()
		}
	case ToggleViewModeCmd:
		c.toggleViewMode(m.PaneID)
	case EditDocTextCmd:
		c.editDocText(m.DocPath, m.NewText)
	case ApplyDocChangesCmd:
		c.applyDocChanges(m)
	case ReplaceDocMatchesCmd:
		c.replaceDocMatches(m)
	case PasteImageCmd:
		c.pasteImage(m)
	case UndoDocCmd:
		c.undoDoc(m.OriginPaneID, m.DocPath)
	case RedoDocCmd:
		c.redoDoc(m.OriginPaneID, m.DocPath)
	case SetDocComposingCmd:
		c.setDocComposing(m.DocPath, m.Composing)
	case SaveDocCmd:
		c.saveDocManual(m.DocPath)
	case ResolveConflictCmd:
		c.resolveConflict(m.DocPath, m.Action)
	case SetThemeCmd:
		c.cfg.Appearance.Theme = m.Mode
		c.saveVaultConfig()
		c.notify()
	case SetAutoSaveCmd:
		c.cfg.Editor.AutoSave = m.Enabled
		c.saveVaultConfig()
		if !m.Enabled {
			for _, s := range c.sessions {
				s.stopAutoSave()
			}
		} else {
			for _, s := range c.sessions {
				if s.Dirty() && !s.Saving && s.Conflict == ConflictNone && !s.Composing {
					c.scheduleAutoSave(s, c.opts.AutoSaveDelay)
				}
			}
		}
		c.notify()
	case SetReadingWidthCmd:
		c.cfg.Appearance.ReadingWidth = m.Width
		c.saveVaultConfig()
		c.notify()
	case SetAssetsDirCmd:
		if cleaned, err := vault.CleanDocPath(m.Dir); err == nil {
			c.cfg.Vault.AssetsDir = cleaned
			c.saveVaultConfig()
			c.notify()
		} else {
			c.setError("附件目录路径无效（不能包含越界路径或保留目录）")
		}
	case SetFontsCmd:
		if m.UIFont != nil {
			c.cfg.Appearance.UIFont = strings.TrimSpace(*m.UIFont)
		}
		if m.ProseFont != nil {
			c.cfg.Appearance.ProseFont = strings.TrimSpace(*m.ProseFont)
		}
		if m.MonoFont != nil {
			c.cfg.Appearance.MonoFont = strings.TrimSpace(*m.MonoFont)
		}
		c.saveVaultConfig()
		c.notify()
	case RevealVaultMetaCmd:
		if !c.ensureRootValid() || c.host == nil {
			return
		}
		target := c.scope.v.Root()
		if rel := strings.TrimSpace(m.RelPath); rel != "" {
			target = filepath.Join(c.scope.v.MetaDir(), filepath.Base(rel))
		}
		if err := c.host.RevealItem(target); err != nil {
			c.setError(fmt.Sprintf("无法在文件管理器中显示：%v", err))
		}
	case SetSettingsOpenCmd:
		c.settingsOpen = m.Open
		if m.Tab != "" {
			c.settingsTab = m.Tab
		}
		c.notify()
	case ConfirmDiscardPendingCmd:
		c.confirmDiscardPending()
	case CancelPendingActionCmd:
		c.pending = nil
		c.notify()
	case DismissErrorCmd:
		c.lastError = ""
		c.notify()
	}
}

// Apply 在主线程提交后台事件，严格按 VaultGen / SessionID 丢弃过期结果。
func (c *Controller) Apply(ev Event) {
	switch e := ev.(type) {
	case ScanResultEvent:
		if e.VaultGen != c.vaultGen || e.ScanSeq < c.scanSeq {
			return
		}
		if e.Err != nil {
			c.setError(fmt.Sprintf("扫描知识库失败：%v", e.Err))
			return
		}
		c.tree = e.Nodes
		c.onScanResultForIndex(e.Nodes)
		c.notify()

	case DocLoadedEvent:
		c.applyDocLoaded(e)

	case SaveResultEvent:
		c.applySaveResult(e)

	case CopySavedEvent:
		if e.VaultGen != c.vaultGen {
			return
		}
		if e.Err != nil {
			c.setError(fmt.Sprintf("另存为副本失败：%v", e.Err))
			return
		}
		c.toast("已另存为副本：" + e.CopyPath)
		c.triggerScan()
		c.openDoc(0, e.CopyPath)

	case WatchBatchEvent:
		c.applyWatchBatch(e)

	case ExternalCheckEvent:
		c.applyExternalCheck(e)

	case AutoSaveTickEvent:
		if e.VaultGen != c.vaultGen {
			return
		}
		s := c.byID[e.SessionID]
		if s == nil || s.autoSaveToken != e.Token {
			return
		}
		s.autoSaveStopper = nil
		if s.Dirty() && !s.Saving && s.Conflict == ConflictNone && !s.Composing {
			c.startSave(s)
		}

	case FileOpResultEvent:
		c.applyFileOpResult(e)

	case StateSavedEvent:
		if e.VaultGen != c.vaultGen || c.scope == nil {
			return
		}
		c.scope.stateSaving = false
		if c.scope.stateDirty {
			c.saveVaultStateAsync()
		}

	case WatchErrorEvent:
		if e.VaultGen != c.vaultGen || c.scope == nil {
			return
		}
		c.setError(fmt.Sprintf("文件监听异常，外部修改可能无法自动刷新：%v", e.Err))

	case ImagePastedEvent:
		c.applyImagePasted(e)

	case IndexBatchEvent:
		c.applyIndexBatch(e)

	case IndexDiskDocEvent:
		c.applyIndexDiskDoc(e)

	case OverlayIndexTickEvent:
		c.applyOverlayIndexTick(e)

	case OverlayIndexedEvent:
		c.applyOverlayIndexed(e)

	case IndexSnapshotTickEvent:
		c.applyIndexSnapshotTick(e)

	case IndexSnapshotSavedEvent:
		if e.VaultGen != c.vaultGen || c.scope == nil {
			return
		}
		c.scope.indexSaving = false
		if c.scope.indexDirty {
			c.saveIndexSnapshotAsync()
		}

	case LinkRewriteBatchDoneEvent:
		c.applyLinkRewriteBatchDone(e)
	}
}

// RequestCloseWindow 由窗口关闭回调调用；若需先异步保存则返回 false（调用方应 PreventDefault）。
// 当 sessionEnding 为真（系统关机/注销）时不弹窗、不阻塞，直接放行。
func (c *Controller) RequestCloseWindow(sessionEnding bool) bool {
	return c.requestCloseOrQuit(PendingCloseWindow, sessionEnding)
}

// RequestQuit 由应用退出回调调用；语义同 RequestCloseWindow。
func (c *Controller) RequestQuit(sessionEnding bool) bool {
	return c.requestCloseOrQuit(PendingQuitApp, sessionEnding)
}

func (c *Controller) requestCloseOrQuit(kind PendingKind, sessionEnding bool) bool {
	if c.closingNow {
		return true
	}
	if sessionEnding {
		// 系统结束会话不可取消：不阻塞、不弹窗、不绕过串行保存队列强写正文，尽力保存运行态后立刻返回。
		c.persistVaultStateSync()
		c.closeCurrentVault()
		return true
	}
	if c.pending != nil {
		c.toast("请先完成或取消当前待确认操作")
		c.notify()
		return false
	}
	if c.fileOpInFlight || len(c.rewritingPaths) > 0 {
		c.pending = &pendingAction{
			kind:        kind,
			waitFileOps: true,
		}
		c.toast("正在完成文件操作或引用更新，完成后将继续")
		c.notify()
		return false
	}

	c.commitActiveInput()
	dirty := c.dirtyOrSavingSessions(nil)
	if len(dirty) == 0 {
		c.persistVaultStateSync()
		c.persistIndexSnapshotSync()
		c.closeCurrentVault()
		c.closingNow = true
		return true
	}

	c.beginPendingFlush(pendingAction{
		kind:     kind,
		waitDocs: sessionIDSet(dirty),
	}, dirty)
	return false
}

// ---- 只读视图查询（供 internal/ui 同步 Signal） ----

func (c *Controller) VaultOpen() bool                 { return c.scope != nil }
func (c *Controller) VaultGen() uint64                { return c.vaultGen }
func (c *Controller) VaultRoot() string               { return c.vaultRoot() }
func (c *Controller) VaultName() string               { return c.vaultName() }
func (c *Controller) RecentVaults() []string          { return slices.Clone(c.registry.Recent) }
func (c *Controller) Config() config.VaultConfig      { return c.cfg }
func (c *Controller) State() config.VaultState        { return c.state }
func (c *Controller) Workspace() *workspace.Workspace { return c.ws }
func (c *Controller) ExtRegistry() *ext.Registry      { return c.extReg }
func (c *Controller) Tree() []*vault.Node             { return c.tree }
func (c *Controller) TreeVersion() uint64             { return c.scanSeq }

// AssetChangesSince 返回自 sinceSeq 以来发生过写入、重命名或删除的附件/文件路径集合，
// 供视图层精确失效本地图片解码缓存（包括原本处于 imageReady 的原地覆写或已删文件）。
func (c *Controller) AssetChangesSince(sinceSeq uint64) (nextSeq uint64, paths []string, fullReset bool) {
	if sinceSeq == c.assetChangeSeq {
		return c.assetChangeSeq, nil, false
	}
	if sinceSeq > c.assetChangeSeq || len(c.assetChanges) == 0 || sinceSeq+1 < c.assetChanges[0].seq {
		return c.assetChangeSeq, nil, true
	}
	seen := make(map[string]struct{})
	for _, ent := range c.assetChanges {
		if ent.seq <= sinceSeq {
			continue
		}
		if _, dup := seen[ent.path]; dup {
			continue
		}
		seen[ent.path] = struct{}{}
		paths = append(paths, ent.path)
	}
	return c.assetChangeSeq, paths, false
}

func (c *Controller) recordAssetChange(rawPaths ...string) bool {
	recorded := false
	for _, raw := range rawPaths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		cleaned, err := vault.CleanDocPath(raw)
		if err != nil {
			continue
		}
		c.assetChangeSeq++
		if len(c.assetChanges) >= maxAssetChangeLog {
			drop := len(c.assetChanges) - maxAssetChangeLog + 1
			copy(c.assetChanges, c.assetChanges[drop:])
			clear(c.assetChanges[len(c.assetChanges)-drop:])
			c.assetChanges = c.assetChanges[:len(c.assetChanges)-drop]
		}
		c.assetChanges = append(c.assetChanges, assetChangeEntry{
			seq:  c.assetChangeSeq,
			path: cleaned,
		})
		recorded = true
	}
	return recorded
}
func (c *Controller) SettingsOpen() bool                 { return c.settingsOpen }
func (c *Controller) SettingsTab() string                { return c.settingsTab }
func (c *Controller) LastError() string                  { return c.lastError }
func (c *Controller) RootMoved() bool                    { return c.rootMoved }
func (c *Controller) Session(docPath string) *DocSession { return c.sessions[docPath] }
func (c *Controller) HasSession(id SessionID) bool       { return c.byID[id] != nil }
func (c *Controller) IsLoading(docPath string) bool      { return c.loading[docPath] }
func (c *Controller) LoadError(docPath string) string    { return c.loadErrs[docPath] }

// ActivePrompt 返回当前待确认的非阻塞提示（无时返回 nil）。
func (c *Controller) ActivePrompt() *PendingPrompt {
	if c.pending == nil || !c.pending.prompting {
		return nil
	}
	p := c.pending.promptInfo
	return &p
}

// ActiveDocPath 返回当前活动窗格的活动标签路径。
func (c *Controller) ActiveDocPath() string {
	p := c.ws.FindPane(c.ws.ActivePane)
	if p == nil {
		return ""
	}
	tab := p.ActiveTab()
	if tab == nil {
		return ""
	}
	return tab.DocPath
}

func (c *Controller) vaultRoot() string {
	if c.scope == nil {
		return ""
	}
	return c.scope.v.Root()
}

func (c *Controller) vaultName() string {
	if c.scope == nil {
		return ""
	}
	return filepath.Base(c.scope.v.Root())
}

// ---- Vault 打开、切换与关闭 ----

func (c *Controller) requestSwitchVault(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	if c.pending != nil {
		c.toast("请先完成或取消当前待确认操作")
		c.notify()
		return
	}
	if c.fileOpInFlight || len(c.rewritingPaths) > 0 {
		c.pending = &pendingAction{
			kind:        PendingSwitchVault,
			targetDir:   dir,
			waitFileOps: true,
		}
		c.toast("正在完成文件操作或引用更新，完成后将切换知识库")
		c.notify()
		return
	}
	c.commitActiveInput()
	dirty := c.dirtyOrSavingSessions(nil)
	if len(dirty) == 0 {
		if err := c.openVaultImmediate(dir); err != nil {
			c.setError(fmt.Sprintf("无法打开知识库：%v", err))
		}
		return
	}
	c.beginPendingFlush(pendingAction{
		kind:      PendingSwitchVault,
		targetDir: dir,
		waitDocs:  sessionIDSet(dirty),
	}, dirty)
}

func (c *Controller) openVaultImmediate(dir string) error {
	v, err := vault.Open(dir)
	if err != nil {
		return err
	}
	if err := v.EnsureMetaDir(); err != nil {
		_ = v.Close()
		return err
	}

	// 保存并关闭旧 Vault（后台异步回收旧句柄，避免阻塞主线程）。
	c.persistVaultStateSync()
	c.persistIndexSnapshotSync()
	c.closeCurrentVault()

	cfg, _ := config.LoadVaultConfig(v)
	st, _ := config.LoadVaultState(v)

	c.vaultGen++
	ctx, cancel := context.WithCancel(context.Background())
	c.scope = &vaultScope{
		gen:      c.vaultGen,
		v:        v,
		ctx:      ctx,
		cancel:   cancel,
		wg:       &sync.WaitGroup{},
		watchWG:  &sync.WaitGroup{},
		assetSem: make(chan struct{}, maxAssetReadWorkers),
	}
	c.cfg = cfg
	c.state = st
	c.rootMoved = false
	c.lastError = ""
	c.pending = nil
	c.tree = nil
	c.idx = index.New()
	c.indexEpoch = 0
	c.indexScanSeq = 0
	c.appliedIndexSeq = 0
	c.diskExtractSeq = make(map[string]uint64)
	loadedSnap, _ := c.idx.LoadSnapshot(v)
	c.snapshotNeedsSave = !loadedSnap
	c.assetChangeSeq = 0
	clear(c.assetChanges)
	c.assetChanges = nil
	c.sessions = make(map[string]*DocSession)
	c.byID = make(map[SessionID]*DocSession)
	c.loading = make(map[string]bool)
	c.loadErrs = make(map[string]string)
	c.fileOpInFlight = false
	c.rewritingPaths = make(map[string]int)
	c.pendingOpenAfterRewrite = make(map[string]workspace.PaneID)

	c.ws = workspace.Restore(st.PaneTree, st.ActivePaneID, v.Exists)

	// 记录至系统最近 Vault 列表。
	c.registry.TouchRecent(v.Root())
	if c.registryPath != "" {
		_ = config.SaveVaultRegistry(c.registryPath, c.registry)
	}

	// 恢复已打开窗格中的活动文档内容。
	for _, leaf := range c.ws.Leaves() {
		if tab := leaf.ActiveTab(); tab != nil {
			c.ensureSessionLoaded(leaf.ID, tab.DocPath)
		}
	}

	c.triggerScan()
	c.startVaultWatcher()
	c.notify()
	return nil
}

func (c *Controller) closeCurrentVault() {
	for _, s := range c.sessions {
		s.stopAutoSave()
		s.stopOverlayIndex()
	}
	if c.scope == nil {
		return
	}
	c.scope.stopIndexSnapshotTimer()
	old := c.scope
	c.scope = nil
	old.cancel()
	go func() {
		old.wg.Wait()
		old.watchWG.Wait()
		_ = old.v.Close()
	}()
}

// WaitBackground 等待当前 Vault 在途后台任务结束（仅用于测试收口）。
func (c *Controller) WaitBackground() {
	if c.scope != nil {
		c.scope.wg.Wait()
	}
}

func (c *Controller) triggerScan() {
	if c.scope == nil {
		return
	}
	scope := c.scope
	c.scanSeq++
	seq := c.scanSeq
	scope.wg.Go(func() {
		nodes, err := scope.v.Scan(scope.ctx)
		if scope.ctx.Err() != nil {
			return
		}
		c.postEvent(ScanResultEvent{
			VaultGen: scope.gen,
			ScanSeq:  seq,
			Nodes:    nodes,
			Err:      err,
		})
	})
}

func (c *Controller) startVaultWatcher() {
	if c.scope == nil || c.host == nil {
		return
	}
	scope := c.scope
	root := scope.v.Root()
	scope.watchWG.Go(func() {
		err := c.host.WatchVault(scope.ctx, root, func(changes []WatchChange, rootRemoved bool) {
			if scope.ctx.Err() != nil {
				return
			}
			c.postEvent(WatchBatchEvent{
				VaultGen:    scope.gen,
				Changes:     changes,
				RootRemoved: rootRemoved,
			})
		})
		if err != nil && !errors.Is(err, context.Canceled) && scope.ctx.Err() == nil {
			c.postEvent(WatchErrorEvent{
				VaultGen: scope.gen,
				Err:      err,
			})
		}
	})
}

func (c *Controller) ensureRootValid() bool {
	if c.scope == nil {
		return false
	}
	if c.rootMoved {
		c.setError("知识库目录已被外部移动或替换，请重新打开知识库后再操作")
		return false
	}
	if err := c.scope.v.ValidateRoot(); errors.Is(err, vault.ErrVaultMoved) {
		c.rootMoved = true
		c.setError("知识库目录已被外部移动或替换，请重新打开知识库后再操作")
		return false
	}
	return true
}

func (c *Controller) saveVaultConfig() {
	if c.scope == nil {
		return
	}
	if err := config.SaveVaultConfig(c.scope.v, c.cfg); err != nil {
		c.setError(fmt.Sprintf("保存配置失败：%v", err))
	}
}

func (c *Controller) persistVaultStateSync() {
	if c.scope == nil {
		return
	}
	c.state.ActivePaneID = uint32(c.ws.ActivePane)
	c.state.PaneTree = c.ws.ExportState()
	scope := c.scope
	seq := scope.stateSeq.Add(1)
	st := c.state
	scope.stateMu.Lock()
	defer scope.stateMu.Unlock()
	if seq < scope.stateSeq.Load() {
		return
	}
	_ = config.SaveVaultState(scope.v, st)
}

func (c *Controller) saveVaultStateAsync() {
	if c.scope == nil {
		return
	}
	c.state.ActivePaneID = uint32(c.ws.ActivePane)
	c.state.PaneTree = c.ws.ExportState()
	scope := c.scope
	if scope.stateSaving {
		scope.stateDirty = true
		return
	}
	scope.stateSaving = true
	scope.stateDirty = false
	seq := scope.stateSeq.Add(1)
	st := c.state
	scope.wg.Go(func() {
		scope.stateMu.Lock()
		if seq >= scope.stateSeq.Load() {
			_ = config.SaveVaultState(scope.v, st)
		}
		scope.stateMu.Unlock()
		c.postEvent(StateSavedEvent{VaultGen: scope.gen})
	})
}

func (c *Controller) postEvent(ev Event) {
	if c.host == nil {
		return
	}
	c.host.Post(func() {
		c.Apply(ev)
	})
}

func (c *Controller) setError(msg string) {
	c.lastError = msg
	c.notify()
}

func (c *Controller) toast(msg string) {
	if c.host != nil && msg != "" {
		c.host.OnToast(msg)
	}
}

// ---- 文档打开、编辑与文件操作 ----

func (c *Controller) openDoc(paneID workspace.PaneID, docPath string) {
	if c.scope == nil {
		return
	}
	cleaned, err := vault.CleanDocPath(docPath)
	if err != nil {
		c.setError(fmt.Sprintf("无效路径：%v", err))
		return
	}
	if paneID == 0 {
		paneID = c.ws.ActivePane
	}
	if c.ActiveDocPath() != cleaned || paneID != c.ws.ActivePane {
		c.commitActiveInput()
	}
	if _, _, err := c.ws.OpenTab(paneID, cleaned); err != nil {
		c.setError(fmt.Sprintf("无法打开标签：%v", err))
		return
	}
	c.ensureSessionLoaded(paneID, cleaned)
	c.saveVaultStateAsync()
	c.notify()
}

func (c *Controller) ensureSessionLoaded(paneID workspace.PaneID, docPath string) {
	if c.scope == nil || docPath == "" {
		return
	}
	if c.rewritingPaths[docPath] > 0 {
		// 该文档正在后台执行重命名后的引用改写，延后到落盘收口后再打开，避免磁盘与会话分叉。
		c.pendingOpenAfterRewrite[docPath] = paneID
		return
	}
	if c.sessions[docPath] != nil || c.loading[docPath] {
		return
	}
	delete(c.loadErrs, docPath)
	c.loading[docPath] = true
	scope := c.scope
	scope.wg.Go(func() {
		content, stamp, err := scope.v.ReadText(docPath)
		var loadedDoc *ext.ExtractedDoc
		if err == nil {
			if extracted, ok := c.extractTextForIndex(docPath, content); ok {
				loadedDoc = &extracted
			}
		}
		c.postEvent(DocLoadedEvent{
			VaultGen:  scope.gen,
			PaneID:    paneID,
			DocPath:   docPath,
			Text:      content,
			Stamp:     stamp,
			LoadedDoc: loadedDoc,
			Err:       err,
		})
	})
}

func (c *Controller) applyDocLoaded(e DocLoadedEvent) {
	if e.VaultGen != c.vaultGen {
		return
	}
	delete(c.loading, e.DocPath)
	if e.Err != nil {
		msg := fmt.Sprintf("读取 %s 失败：%v", e.DocPath, e.Err)
		if !e.IsReload {
			c.loadErrs[e.DocPath] = msg
			c.notify()
			return
		}
		c.setError(msg)
		return
	}
	delete(c.loadErrs, e.DocPath)

	if e.IsReload {
		s := c.byID[e.SessionID]
		// 重载期间若文档已重命名、进入保存/文件操作、开始新组字或产生新输入，拒绝用过期读盘内容覆写内存。
		if s == nil || s.DocPath != e.DocPath || s.Buf == nil || s.Saving || s.FileOpLocked || s.Composing || s.Buf.Revision() != e.ExpectedRev {
			return
		}
		stampCopy := e.Stamp
		s.Buf = text.NewBuffer(e.Text)
		s.ReloadGen++
		s.checkSeq++
		s.overlayIndexedRev = 0
		s.History = text.NewHistory()
		s.SavedRev = s.Buf.Revision()
		s.Stamp = &stampCopy
		s.Conflict = ConflictNone
		s.ForceOverwrite = false
		s.RecreateOnly = false
		s.SaveErr = ""
		s.RetryBackoff = 0
		s.Composing = false
		s.clearTxLog()
		s.stopAutoSave()
		s.stopOverlayIndex()
		if c.idx != nil {
			c.idx.ClearOverlayDoc(s.DocPath)
			if e.LoadedDoc != nil {
				c.diskExtractSeq[s.DocPath]++
				c.idx.UpsertDiskDoc(index.FileEntry{
					Path:            s.DocPath,
					Size:            e.Stamp.Size,
					ModTimeUnixNano: e.Stamp.ModTime.UnixNano(),
					SHA256:          e.Stamp.SHA256,
				}, *e.LoadedDoc)
			}
		}
		c.notify()
		return
	}

	if c.rewritingPaths[e.DocPath] > 0 {
		if c.countTabsForDoc(e.DocPath) > 0 {
			c.pendingOpenAfterRewrite[e.DocPath] = e.PaneID
		}
		return
	}
	if c.countTabsForDoc(e.DocPath) == 0 {
		return
	}
	if c.sessions[e.DocPath] != nil {
		return
	}
	c.nextSess++
	stampCopy := e.Stamp
	buf := text.NewBuffer(e.Text)
	kind := ext.DocKind("plaintext")
	if f, _, ok := c.extReg.SessionFactoryForPath(e.DocPath); ok {
		kind = f.DocKind()
	}
	sess := &DocSession{
		ID:        c.nextSess,
		DocPath:   e.DocPath,
		Kind:      kind,
		Buf:       buf,
		History:   text.NewHistory(),
		SavedRev:  buf.Revision(),
		Stamp:     &stampCopy,
		ReloadGen: 1,
	}
	c.sessions[e.DocPath] = sess
	c.byID[sess.ID] = sess
	if c.idx != nil && e.LoadedDoc != nil {
		c.diskExtractSeq[e.DocPath]++
		c.idx.UpsertDiskDoc(index.FileEntry{
			Path:            e.DocPath,
			Size:            e.Stamp.Size,
			ModTimeUnixNano: e.Stamp.ModTime.UnixNano(),
			SHA256:          e.Stamp.SHA256,
		}, *e.LoadedDoc)
	}
	c.notify()
}

func (c *Controller) finishDocMutation(s *DocSession, origin workspace.PaneID, tx text.Transaction, recordTx, mapAllPanes bool) {
	s.checkSeq++
	if recordTx {
		s.recordTx(origin, tx, mapAllPanes)
	} else {
		s.clearTxLog()
	}
	c.scheduleOverlayIndex(s)
	if c.cfg.Editor.AutoSave && !s.Saving && s.Conflict == ConflictNone && !s.Composing {
		c.scheduleAutoSave(s, c.opts.AutoSaveDelay)
	}
	c.notify()
}

func (c *Controller) editDocText(docPath, newText string) {
	s := c.sessions[docPath]
	if s == nil || s.Buf == nil {
		return
	}
	if s.FileOpLocked {
		// 文件系统操作在途期间拒绝编辑并递增同步序号，驱动纯文本投影回刷真实缓冲而不必在热路径调用 Buffer.String()。
		s.PlainTextSyncSeq++
		c.notify()
		return
	}
	cur := s.Buf.String()
	normNew := text.NormalizeNewlines(newText)
	if cur == normNew {
		return
	}
	start, oldEnd, insert := minimalTextDiff(cur, normNew)
	// 步骤 2 过渡纯文本视图由 TextArea 托管撤销栈，此处仅以最小区间更新 Buffer，避免每键堆叠整篇历史快照。
	tx, err := text.ApplyChanges(
		s.Buf,
		[]text.Change{{Start: start, End: oldEnd, Insert: insert}},
		text.Caret(oldEnd),
		text.Caret(start+len(insert)),
		text.MergeNone,
		time.Now(),
	)
	if err != nil {
		return
	}
	// 纯文本视图绕过 s.History 直接改写 Buffer，重置不兼容的旧事务栈以免切换回富编辑器后撤销错位。
	if s.History != nil && (s.History.CanUndo() || s.History.CanRedo()) {
		s.History = text.NewHistory()
	}
	c.finishDocMutation(s, 0, tx, false, false)
}

func (c *Controller) applyDocChanges(cmd ApplyDocChangesCmd) {
	docPath := cmd.DocPath
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil || s.Buf == nil {
		return
	}
	if s.FileOpLocked {
		c.notify()
		return
	}
	tx, err := text.ApplyChanges(s.Buf, cmd.Changes, cmd.BeforeSel, cmd.AfterSel, cmd.Merge, time.Now())
	if err != nil || len(tx.Changes) == 0 {
		return
	}
	if cmd.CoalescePrevUndo {
		s.History.PushCoalesceLast(tx)
	} else {
		s.History.Push(tx)
	}
	c.finishDocMutation(s, cmd.OriginPaneID, tx, true, false)
}

func (c *Controller) replaceDocMatches(cmd ReplaceDocMatchesCmd) {
	docPath := cmd.DocPath
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil || s.Buf == nil || len(cmd.Changes) == 0 {
		return
	}
	if s.FileOpLocked {
		c.notify()
		return
	}
	beforeRev := s.Buf.Revision()
	c.commitActiveInput()
	if s.Composing || s.Buf.Revision() != beforeRev {
		return
	}
	tx, err := text.ApplyChanges(s.Buf, cmd.Changes, cmd.BeforeSel, cmd.AfterSel, text.MergeNone, time.Now())
	if err != nil || len(tx.Changes) == 0 {
		return
	}
	if _, _, isExt := c.extReg.SessionFactoryForPath(s.DocPath); isExt {
		s.History.Push(tx)
		c.finishDocMutation(s, cmd.OriginPaneID, tx, true, false)
		return
	}
	if s.History != nil && (s.History.CanUndo() || s.History.CanRedo()) {
		s.History = text.NewHistory()
	}
	s.PlainTextSyncSeq++
	c.finishDocMutation(s, 0, tx, false, false)
}

func (c *Controller) undoDoc(origin workspace.PaneID, docPath string) {
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil || s.Buf == nil || s.FileOpLocked || s.Composing {
		return
	}
	tx, _, ok := s.History.Undo(s.Buf)
	if !ok {
		return
	}
	c.finishDocMutation(s, origin, tx, true, false)
}

func (c *Controller) redoDoc(origin workspace.PaneID, docPath string) {
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil || s.Buf == nil || s.FileOpLocked || s.Composing {
		return
	}
	tx, _, ok := s.History.Redo(s.Buf)
	if !ok {
		return
	}
	c.finishDocMutation(s, origin, tx, true, false)
}

func (c *Controller) setDocComposing(docPath string, composing bool) {
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil || s.Composing == composing {
		return
	}
	s.Composing = composing
	if composing {
		s.stopAutoSave()
		return
	}
	if s.watchDirty {
		if !s.Saving {
			s.watchDirty = false
			c.checkSessionAgainstDisk(s)
		}
		return
	}
	if s.Dirty() && c.cfg.Editor.AutoSave && !s.Saving && s.Conflict == ConflictNone {
		c.scheduleAutoSave(s, c.opts.AutoSaveDelay)
	}
}

// minimalTextDiff 计算 cur 与 next 之间按合法 UTF-8 边界对齐的最小变更区间，避免全文替换。
func minimalTextDiff(cur, next string) (start, oldEnd int, insert string) {
	minLen := min(len(cur), len(next))
	for start < minLen && cur[start] == next[start] {
		start++
	}
	for start > 0 && ((start < len(cur) && !utf8.RuneStart(cur[start])) || (start < len(next) && !utf8.RuneStart(next[start]))) {
		start--
	}

	oldEnd = len(cur)
	newEnd := len(next)
	for oldEnd > start && newEnd > start && cur[oldEnd-1] == next[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for (oldEnd < len(cur) && !utf8.RuneStart(cur[oldEnd])) || (newEnd < len(next) && !utf8.RuneStart(next[newEnd])) {
		oldEnd++
		newEnd++
	}
	return start, oldEnd, next[start:newEnd]
}

func (c *Controller) createDoc(paneID workspace.PaneID, docPath, initial string, openIfExists bool) {
	if !c.ensureRootValid() {
		return
	}
	cleaned, err := vault.CleanDocPath(docPath)
	if err != nil {
		c.setError(fmt.Sprintf("无效文件名：%v", err))
		return
	}
	scope := c.scope
	scope.wg.Go(func() {
		_, err := scope.v.CreateFile(cleaned, []byte(initial))
		c.postEvent(FileOpResultEvent{
			VaultGen:     scope.gen,
			Op:           FileOpCreateDoc,
			PaneID:       paneID,
			OpenIfExists: openIfExists,
			NewPath:      cleaned,
			Err:          err,
		})
	})
}

func (c *Controller) createFolder(dirPath string) {
	if !c.ensureRootValid() {
		return
	}
	cleaned, err := vault.CleanDocPath(dirPath)
	if err != nil {
		c.setError(fmt.Sprintf("无效目录名：%v", err))
		return
	}
	scope := c.scope
	scope.wg.Go(func() {
		err := scope.v.CreateDir(cleaned)
		c.postEvent(FileOpResultEvent{
			VaultGen: scope.gen,
			Op:       FileOpCreateFolder,
			NewPath:  cleaned,
			Err:      err,
		})
	})
}

func (c *Controller) requestRenameOrMove(oldPath, newPath string) {
	if !c.ensureRootValid() {
		return
	}
	if c.pending != nil || c.fileOpInFlight || len(c.rewritingPaths) > 0 {
		c.toast("请先完成或取消当前待确认操作")
		return
	}
	c.commitActiveInput()
	oldClean, err := vault.CleanDocPath(oldPath)
	if err != nil {
		c.setError(fmt.Sprintf("无效源路径：%v", err))
		return
	}
	newClean, err := vault.CleanDocPath(newPath)
	if err != nil {
		c.setError(fmt.Sprintf("无效目标路径：%v", err))
		return
	}
	if oldClean == newClean {
		return
	}
	if conflictPath, ok := c.targetSessionConflict(oldClean, newClean); ok {
		c.reconcilePrefix(oldClean, false)
		c.setError(fmt.Sprintf("无法重命名：目标路径与已打开文档 %s 冲突，请先处理或关闭该文档", conflictPath))
		return
	}
	affected := c.dirtyOrSavingSessions(func(s *DocSession) bool {
		return pathMatchesPrefix(s.DocPath, oldClean)
	})
	if len(affected) == 0 {
		c.executeRenameOrMove(oldClean, newClean)
		return
	}
	// 有冲突会话时拒绝静默覆盖，直接中止移动并提示。
	for _, s := range affected {
		if s.Conflict != ConflictNone {
			c.setError(fmt.Sprintf("无法移动 %s：文档存在未解决的冲突", s.DocPath))
			return
		}
	}
	c.beginPendingFlush(pendingAction{
		kind:     PendingRenameMove,
		oldPath:  oldClean,
		newPath:  newClean,
		waitDocs: sessionIDSet(affected),
	}, affected)
}

func (c *Controller) executeRenameOrMove(oldClean, newClean string) {
	if !c.ensureRootValid() {
		return
	}
	if conflictPath, ok := c.targetSessionConflict(oldClean, newClean); ok {
		c.reconcilePrefix(oldClean, false)
		c.setError(fmt.Sprintf("无法重命名：目标路径与已打开文档 %s 冲突，请先处理或关闭该文档", conflictPath))
		return
	}
	// 严格在磁盘移动前刷新在途覆盖层并冻结旧路径映射、解析快照与已打开会话版本，防止移动后同名错绑或编辑失步。
	c.flushPendingOverlaysForRewrite()
	var (
		plan            *index.RenameRewritePlan
		preMoveResolver *index.Index
	)
	if c.idx != nil {
		p := c.idx.PlanRenameRewrite(oldClean, newClean)
		plan = &p
		preMoveResolver = c.idx.SnapshotResolver()
	}
	openRevs := make(map[string]openRevSnapshot, len(c.sessions))
	for p, s := range c.sessions {
		if s != nil && s.Buf != nil {
			openRevs[p] = openRevSnapshot{
				SessionID: s.ID,
				ReloadGen: s.ReloadGen,
				Revision:  s.Buf.Revision(),
			}
		}
	}
	c.fileOpInFlight = true
	c.setPrefixFileOpLocked(oldClean, true)
	scope := c.scope
	scope.wg.Go(func() {
		err := scope.v.Move(oldClean, newClean)
		c.postEvent(FileOpResultEvent{
			VaultGen:        scope.gen,
			Op:              FileOpRenameMove,
			OldPath:         oldClean,
			NewPath:         newClean,
			RewritePlan:     plan,
			PreMoveResolver: preMoveResolver,
			OpenRevs:        openRevs,
			Err:             err,
		})
	})
}

func (c *Controller) requestTrashDoc(docPath string) {
	if !c.ensureRootValid() || c.host == nil {
		return
	}
	if c.pending != nil || c.fileOpInFlight || len(c.rewritingPaths) > 0 {
		c.toast("请先完成或取消当前待确认操作")
		return
	}
	c.commitActiveInput()
	cleaned, err := vault.CleanDocPath(docPath)
	if err != nil {
		c.setError(fmt.Sprintf("无效路径：%v", err))
		return
	}
	affected := c.dirtyOrSavingSessions(func(s *DocSession) bool {
		return pathMatchesPrefix(s.DocPath, cleaned)
	})
	if len(affected) == 0 {
		c.executeTrash(cleaned)
		return
	}
	for _, s := range affected {
		if s.Conflict != ConflictNone {
			c.setError(fmt.Sprintf("无法移至废纸篓：%s 存在未解决冲突", s.DocPath))
			return
		}
	}
	c.beginPendingFlush(pendingAction{
		kind:     PendingTrash,
		oldPath:  cleaned,
		waitDocs: sessionIDSet(affected),
	}, affected)
}

func (c *Controller) executeTrash(cleaned string) {
	if !c.ensureRootValid() || c.host == nil {
		return
	}
	scope := c.scope
	abs, err := scope.v.Resolve(cleaned)
	if err != nil {
		c.setError(fmt.Sprintf("无法定位路径：%v", err))
		return
	}
	c.fileOpInFlight = true
	c.setPrefixFileOpLocked(cleaned, true)
	scope.wg.Go(func() {
		// 调用系统废纸篓前紧邻二次校验根目录身份，防止外部替换目录后误删新目录同名文件。
		if err := scope.v.ValidateRoot(); err != nil {
			c.postEvent(FileOpResultEvent{
				VaultGen: scope.gen,
				Op:       FileOpTrash,
				OldPath:  cleaned,
				Err:      err,
			})
			return
		}
		// 严格通过系统废纸篓删除，失败时绝不回退为永久删除。
		err := c.host.TrashItem(abs)
		c.postEvent(FileOpResultEvent{
			VaultGen: scope.gen,
			Op:       FileOpTrash,
			OldPath:  cleaned,
			Err:      err,
		})
	})
}

func (c *Controller) revealDoc(docPath string) {
	if !c.ensureRootValid() || c.host == nil {
		return
	}
	cleaned, err := vault.CleanDocPath(docPath)
	if err != nil {
		return
	}
	abs, err := c.scope.v.Resolve(cleaned)
	if err != nil {
		c.setError(fmt.Sprintf("无法定位路径：%v", err))
		return
	}
	if err := c.host.RevealItem(abs); err != nil {
		c.setError(fmt.Sprintf("无法在文件管理器中显示：%v", err))
	}
}

func (c *Controller) applyFileOpResult(e FileOpResultEvent) {
	if e.VaultGen != c.vaultGen {
		return
	}
	if e.Op == FileOpRenameMove || e.Op == FileOpTrash {
		c.fileOpInFlight = false
		c.setPrefixFileOpLocked(e.OldPath, false)
	}
	if e.Err != nil {
		if e.Op == FileOpCreateDoc && e.OpenIfExists && errors.Is(e.Err, vault.ErrExists) {
			delete(c.loadErrs, e.NewPath)
			c.openDoc(e.PaneID, e.NewPath)
			return
		}
		if errors.Is(e.Err, vault.ErrVaultMoved) {
			c.rootMoved = true
			c.setError("知识库目录已被外部移动或替换，操作已中止")
			c.resumePendingAfterFileOps()
			return
		}
		if e.Op == FileOpRenameMove || e.Op == FileOpTrash {
			c.reconcilePrefix(e.OldPath, false)
		}
		c.setError(fmt.Sprintf("文件操作失败：%v", e.Err))
		c.resumePendingAfterFileOps()
		return
	}
	switch e.Op {
	case FileOpCreateDoc:
		delete(c.loadErrs, e.NewPath)
		c.recordAssetChange(e.NewPath)
		c.triggerScan()
		c.openDoc(e.PaneID, e.NewPath)
	case FileOpCreateFolder:
		c.triggerScan()
	case FileOpRenameMove:
		c.recordAssetChange(e.OldPath, e.NewPath)
		if c.idx != nil {
			c.idx.ApplyPathMove(e.OldPath, e.NewPath)
		}
		c.remapSessionPaths(e.OldPath, e.NewPath)
		c.ws.RenameDocPath(e.OldPath, e.NewPath)
		// 先应用引用改写计划（避免改写与核验并发竞争），再对迁移后的已打开会话补做异步磁盘核验。
		c.applyRenameRewritePlan(e.RewritePlan, e.PreMoveResolver, e.OpenRevs)
		c.reconcilePrefix(e.NewPath, true)
		for _, leaf := range c.ws.Leaves() {
			if tab := leaf.ActiveTab(); tab != nil {
				c.ensureSessionLoaded(leaf.ID, tab.DocPath)
			}
		}
		c.saveVaultStateAsync()
		c.triggerScan()
		c.resumePendingAfterFileOps()
		c.notify()
	case FileOpTrash:
		c.recordAssetChange(e.OldPath)
		c.closeSessionsWithPrefix(e.OldPath)
		c.toast("已移至废纸篓")
		c.saveVaultStateAsync()
		c.triggerScan()
		c.resumePendingAfterFileOps()
		c.notify()
	}
}

func (c *Controller) resumePendingAfterFileOps() {
	if c.pending == nil || !c.pending.waitFileOps {
		return
	}
	if c.fileOpInFlight || len(c.rewritingPaths) > 0 {
		return
	}
	act := c.pending
	c.pending = nil
	switch act.kind {
	case PendingCloseWindow:
		if c.requestCloseOrQuit(PendingCloseWindow, false) && c.host != nil {
			c.host.OnCloseReady(false)
		}
	case PendingQuitApp:
		if c.requestCloseOrQuit(PendingQuitApp, false) && c.host != nil {
			c.host.OnCloseReady(true)
		}
	case PendingSwitchVault:
		c.requestSwitchVault(act.targetDir)
	}
}

func (c *Controller) reconcilePrefix(prefix string, force bool) {
	for _, s := range c.sessions {
		if pathMatchesPrefix(s.DocPath, prefix) && (force || s.watchDirty) && !s.Saving && !s.Composing && !s.FileOpLocked {
			s.watchDirty = false
			c.checkSessionAgainstDisk(s)
		}
	}
}

func pathMatchesPrefix(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

func (c *Controller) setPrefixFileOpLocked(prefix string, locked bool) {
	changed := false
	for _, s := range c.sessions {
		if pathMatchesPrefix(s.DocPath, prefix) && s.FileOpLocked != locked {
			s.FileOpLocked = locked
			changed = true
		}
	}
	if changed {
		c.notify()
	}
}

// targetSessionConflict 检查重命名/移动的目标路径（及目录移动映射后的子路径）是否会覆写其他已打开会话。
func (c *Controller) targetSessionConflict(oldClean, newClean string) (string, bool) {
	for p := range c.sessions {
		if pathMatchesPrefix(p, oldClean) {
			continue
		}
		if pathMatchesPrefix(p, newClean) || pathMatchesPrefix(newClean, p) {
			return p, true
		}
	}
	oldPrefix := oldClean + "/"
	for p := range c.sessions {
		rest, ok := strings.CutPrefix(p, oldPrefix)
		if !ok {
			continue
		}
		mapped := newClean + "/" + rest
		for other := range c.sessions {
			if pathMatchesPrefix(other, oldClean) {
				continue
			}
			if pathMatchesPrefix(other, mapped) || pathMatchesPrefix(mapped, other) {
				return other, true
			}
		}
	}
	return "", false
}

func (c *Controller) remapSessionPaths(oldPath, newPath string) {
	resolveKind := func(p string) ext.DocKind {
		if f, _, ok := c.extReg.SessionFactoryForPath(p); ok {
			return f.DocKind()
		}
		return ext.DocKind("plaintext")
	}
	updateSessionKind := func(s *DocSession, np string) {
		newKind := resolveKind(np)
		if s.Kind != newKind {
			s.Kind = newKind
			// 文档扩展类型变化时清空不兼容的撤销历史，避免切回原编辑器后按旧字节偏移撤销破坏正文。
			s.History = text.NewHistory()
			s.clearTxLog()
		}
	}
	prefix := oldPath + "/"
	updated := make(map[string]*DocSession, len(c.sessions))
	for k, s := range c.sessions {
		if k == oldPath {
			s.DocPath = newPath
			updateSessionKind(s, newPath)
			updated[newPath] = s
			delete(c.loadErrs, k)
		} else if rest, ok := strings.CutPrefix(k, prefix); ok {
			np := newPath + "/" + rest
			s.DocPath = np
			updateSessionKind(s, np)
			updated[np] = s
			delete(c.loadErrs, k)
		} else {
			updated[k] = s
		}
	}
	c.sessions = updated
}

func (c *Controller) closeSessionsWithPrefix(target string) {
	for _, leaf := range c.ws.Leaves() {
		for _, tab := range slices.Clone(leaf.Tabs) {
			if pathMatchesPrefix(tab.DocPath, target) {
				c.ws.CloseTab(leaf.ID, tab.ID)
			}
		}
	}
	for k, s := range c.sessions {
		if pathMatchesPrefix(k, target) {
			s.stopAutoSave()
			s.stopOverlayIndex()
			delete(c.byID, s.ID)
			delete(c.sessions, k)
			if c.idx != nil {
				c.idx.ClearOverlayDoc(k)
			}
		}
	}
	for k := range c.loadErrs {
		if pathMatchesPrefix(k, target) {
			delete(c.loadErrs, k)
		}
	}
	for k := range c.pendingOpenAfterRewrite {
		if pathMatchesPrefix(k, target) {
			delete(c.pendingOpenAfterRewrite, k)
		}
	}
	for _, leaf := range c.ws.Leaves() {
		if tab := leaf.ActiveTab(); tab != nil {
			c.ensureSessionLoaded(leaf.ID, tab.DocPath)
		}
	}
}

// NextAvailableNotePath 在指定目录（空为 Vault 根）下生成一个不重名的新笔记路径。
func (c *Controller) NextAvailableNotePath(dir string) string {
	baseDir := strings.Trim(strings.ReplaceAll(dir, "\\", "/"), "/")
	for i := range 1000 {
		name := "未命名笔记.md"
		if i > 0 {
			name = fmt.Sprintf("未命名笔记 %d.md", i)
		}
		rel := name
		if baseDir != "" {
			rel = path.Join(baseDir, name)
		}
		if c.scope == nil || !c.scope.v.Exists(rel) {
			return rel
		}
	}
	return path.Join(baseDir, fmt.Sprintf("未命名笔记-%d.md", time.Now().Unix()))
}
