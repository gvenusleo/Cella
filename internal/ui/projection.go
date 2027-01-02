package ui

import (
	"hash/fnv"
	"maps"
	"math"
	"path"
	"slices"
	"strings"

	"cella/internal/app"
	"cella/internal/core/config"
	"cella/internal/core/ext"
	"cella/internal/core/text"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
	"github.com/egoist/mygo/ui"
)

// TabItem 是内容岛标签栏的只读投影项，以稳定 TabID 作为 ui.For 的键；
// 可变属性各自持有独立信号，确保编辑脏态、冲突与重命名仅局部更新对应标签。
type TabItem struct {
	ID       workspace.TabID
	DocPath  *ui.Signal[string]
	Title    *ui.Signal[string]
	Dirty    *ui.Signal[bool]
	Saving   *ui.Signal[bool]
	Conflict *ui.Signal[app.ConflictKind]
}

// PaneProjection 保存单个叶子窗格的细粒度信号投影（以稳定 PaneID 为键），
// 使多窗格并行展示独立标签栏、所见即所得/纯源码模式与编辑状态互不干扰。
type PaneProjection struct {
	ID         workspace.PaneID
	Tabs       *ui.Signal[[]*TabItem]
	tabItems   map[workspace.TabID]*TabItem
	ActiveIdx  *ui.Signal[int]
	DocPath    *ui.Signal[string]
	SessionID  *ui.Signal[app.SessionID]
	DocSyncSeq *ui.Signal[uint64]
	DocReady   *ui.Signal[bool]
	DocLocked  *ui.Signal[bool]
	DocLoadErr *ui.Signal[string]
	DocKind    *ui.Signal[ext.DocKind]
	DocDirty   *ui.Signal[bool]
	DocSaving  *ui.Signal[bool]
	Conflict   *ui.Signal[app.ConflictKind]
	SaveErr    *ui.Signal[string]
	SourceMode *ui.Signal[bool]

	EditorText     *ui.Signal[string]
	syncedBuf      *text.Buffer
	syncedRev      uint64
	syncedTxSeq    uint64
	syncedKind     ext.DocKind
	syncedPlainSeq uint64
}

func newPaneProjection(id workspace.PaneID) *PaneProjection {
	return &PaneProjection{
		ID:         id,
		Tabs:       ui.NewSignalFunc([]*TabItem(nil), slices.Equal),
		tabItems:   make(map[workspace.TabID]*TabItem),
		ActiveIdx:  ui.NewSignal(-1),
		DocPath:    ui.NewSignal(""),
		SessionID:  ui.NewSignal(app.SessionID(0)),
		DocSyncSeq: ui.NewSignal(uint64(0)),
		DocReady:   ui.NewSignal(false),
		DocLocked:  ui.NewSignal(false),
		DocLoadErr: ui.NewSignal(""),
		DocKind:    ui.NewSignal(ext.DocKind("plaintext")),
		DocDirty:   ui.NewSignal(false),
		DocSaving:  ui.NewSignal(false),
		Conflict:   ui.NewSignal(app.ConflictNone),
		SaveErr:    ui.NewSignal(""),
		SourceMode: ui.NewSignal(false),
		EditorText: ui.NewSignal(""),
	}
}

// Actions 由 cmd/cella 注入的原生平台交互回调（如目录选择器、独立设置窗口），无时在测试环境优雅降级。
type Actions struct {
	PickVaultFolder     func()
	OpenSettingsWindow  func(tab string)
	CloseSettingsWindow func()
}

// Projection 将纯 Go *app.Controller 的状态投影为细粒度 MyGo 1.0 Signal，
// 保证视图只在挂载时构建一次，变更仅局部刷新受影响节点。
type Projection struct {
	Ctrl    *app.Controller
	Views   *ViewRegistry
	Actions Actions

	VaultOpen    *ui.Signal[bool]
	VaultName    *ui.Signal[string]
	VaultRoot    *ui.Signal[string]
	RecentVaults *ui.Signal[[]string]

	SidebarOpen  *ui.Signal[bool]
	SidebarWidth *ui.Signal[float32]
	TreeRoots    *ui.Signal[[]*vault.Node]
	ExpandedDirs *ui.Set[string]
	SelectedPath *ui.Signal[string]

	ActivePaneID    *ui.Signal[workspace.PaneID]
	ActiveDocPath   *ui.Signal[string]
	Panes           *ui.Signal[[]*PaneProjection]
	panesByID       map[workspace.PaneID]*PaneProjection
	WorkspaceRev    *ui.Signal[uint64]
	ContentSize     *ui.Signal[ui.Size]
	lastWsLayoutSig uint64
	syncedVaultGen  uint64

	ThemeMode    *ui.Signal[config.ThemeMode]
	UIFont       *ui.Signal[string]
	ProseFont    *ui.Signal[string]
	MonoFont     *ui.Signal[string]
	ReadingWidth *ui.Signal[int]
	AutoSave     *ui.Signal[bool]
	AssetsDir    *ui.Signal[string]

	SettingsOpen   *ui.Signal[bool]
	SettingsTab    *ui.Signal[string]
	SettingsQuery  *ui.Signal[string]
	ShortcutsQuery *ui.Signal[string]
	LastError      *ui.Signal[string]
	RootMoved      *ui.Signal[bool]

	PromptOpen  *ui.Signal[bool]
	PromptTitle *ui.Signal[string]
	PromptMsg   *ui.Signal[string]

	// 轻量级界面本地弹层与检索状态（文件树过滤、更多操作菜单、⌘P 快速打开、重命名、新建文件夹、Vault 切换下拉）。
	TreeFilterOpen     *ui.Signal[bool]
	TreeFilterQuery    *ui.Signal[string]
	treeFilterFocusSeq *ui.Signal[uint64]
	SidebarMoreOpen    *ui.Signal[bool]
	PickerOpen         *ui.Signal[bool]
	PickerQuery        *ui.Signal[string]
	VaultMenuOpen      *ui.Signal[bool]
	RenameOpen         *ui.Signal[bool]
	RenameOldPath      *ui.Signal[string]
	RenameDraft        *ui.Signal[string]
	NewFolderOpen      *ui.Signal[bool]
	NewFolderParent    *ui.Signal[string]
	NewFolderDraft     *ui.Signal[string]
}

// NewProjection 创建并完成首次状态投影，同时订阅 Controller 变更通知。
func NewProjection(ctrl *app.Controller, views *ViewRegistry, actions Actions) *Projection {
	if views == nil {
		views = NewViewRegistry()
	}
	p := &Projection{
		Ctrl:    ctrl,
		Views:   views,
		Actions: actions,

		VaultOpen:    ui.NewSignal(false),
		VaultName:    ui.NewSignal(""),
		VaultRoot:    ui.NewSignal(""),
		RecentVaults: ui.NewSignalFunc([]string(nil), slices.Equal),

		SidebarOpen:  ui.NewSignal(true),
		SidebarWidth: ui.NewSignal(workspace.SidebarDefaultWidth),
		TreeRoots:    ui.NewSignalFunc([]*vault.Node(nil), slices.Equal),
		ExpandedDirs: ui.NewSet[string](),
		SelectedPath: ui.NewSignal(""),

		ActivePaneID:  ui.NewSignal(workspace.PaneID(1)),
		ActiveDocPath: ui.NewSignal(""),
		Panes:         ui.NewSignalFunc([]*PaneProjection(nil), slices.Equal),
		panesByID:     make(map[workspace.PaneID]*PaneProjection),
		WorkspaceRev:  ui.NewSignal(uint64(1)),
		ContentSize:   ui.NewSignal(ui.Size{}),

		ThemeMode:    ui.NewSignal(config.ThemeSystem),
		UIFont:       ui.NewSignal(""),
		ProseFont:    ui.NewSignal(""),
		MonoFont:     ui.NewSignal(""),
		ReadingWidth: ui.NewSignal(720),
		AutoSave:     ui.NewSignal(true),
		AssetsDir:    ui.NewSignal("assets"),

		SettingsOpen:   ui.NewSignal(false),
		SettingsTab:    ui.NewSignal("general"),
		SettingsQuery:  ui.NewSignal(""),
		ShortcutsQuery: ui.NewSignal(""),
		LastError:      ui.NewSignal(""),
		RootMoved:      ui.NewSignal(false),

		PromptOpen:  ui.NewSignal(false),
		PromptTitle: ui.NewSignal(""),
		PromptMsg:   ui.NewSignal(""),

		TreeFilterOpen:     ui.NewSignal(false),
		TreeFilterQuery:    ui.NewSignal(""),
		treeFilterFocusSeq: ui.NewSignal(uint64(0)),
		SidebarMoreOpen:    ui.NewSignal(false),
		PickerOpen:         ui.NewSignal(false),
		PickerQuery:        ui.NewSignal(""),
		VaultMenuOpen:      ui.NewSignal(false),
		RenameOpen:         ui.NewSignal(false),
		RenameOldPath:      ui.NewSignal(""),
		RenameDraft:        ui.NewSignal(""),
		NewFolderOpen:      ui.NewSignal(false),
		NewFolderParent:    ui.NewSignal(""),
		NewFolderDraft:     ui.NewSignal(""),
	}
	ctrl.OnChange(p.Sync)
	p.Sync()
	return p
}

// HasModalOverlay 报告主窗口当前是否存在会阻塞常规文档动作的模态弹层。
func (p *Projection) HasModalOverlay() bool {
	return p.PromptOpen.Peek() || p.RenameOpen.Peek() || p.NewFolderOpen.Peek() || p.PickerOpen.Peek()
}

// DismissSidebarPopups 关闭锚定在侧栏上的非模态菜单与知识库切换弹层，
// 避免侧栏收起或打开模态框后浮层悬空残留，或在侧栏重开时复活。
func (p *Projection) DismissSidebarPopups() {
	p.SidebarMoreOpen.Set(false)
	p.VaultMenuOpen.Set(false)
}

// OpenTreeFilter 展开侧栏（若已收起）、打开文件树过滤条并请求聚焦过滤输入框。
func (p *Projection) OpenTreeFilter() {
	p.DismissSidebarPopups()
	if !p.SidebarOpen.Peek() {
		p.Ctrl.Dispatch(app.ToggleSidebarCmd{})
	}
	p.TreeFilterOpen.Set(true)
	p.treeFilterFocusSeq.Set(p.treeFilterFocusSeq.Peek() + 1)
}

// Pane 返回指定窗格的细粒度信号投影（找不到时返回 nil）。
func (p *Projection) Pane(id workspace.PaneID) *PaneProjection {
	return p.panesByID[id]
}

// ActivePane 返回当前活动窗格的细粒度信号投影（无可用窗格时返回 nil）。
func (p *Projection) ActivePane() *PaneProjection {
	if pp := p.panesByID[p.ActivePaneID.Peek()]; pp != nil {
		return pp
	}
	if panes := p.Panes.Peek(); len(panes) > 0 {
		return panes[0]
	}
	return nil
}

// ContentAreaSize 返回当前工作区右侧内容区域逻辑宽高，供菜单与快捷键拆分窗格时校验最小空间约束。
func (p *Projection) ContentAreaSize() (float32, float32) {
	sz := p.ContentSize.Peek()
	return sz.Width, sz.Height
}

// Sync 将 Controller 当前纯 Go 状态增量同步至各 Signal（仅在主线程调用）。
func (p *Projection) Sync() {
	c := p.Ctrl
	if gen := c.VaultGen(); gen != p.syncedVaultGen {
		// 切换知识库时统一关闭旧库的本地弹层并重置目录展开与检索态，防止跨库误操作同名路径。
		p.syncedVaultGen = gen
		p.RenameOpen.Set(false)
		p.RenameOldPath.Set("")
		p.RenameDraft.Set("")
		p.NewFolderOpen.Set(false)
		p.NewFolderParent.Set("")
		p.NewFolderDraft.Set("")
		p.VaultMenuOpen.Set(false)
		p.SidebarMoreOpen.Set(false)
		p.PickerOpen.Set(false)
		p.PickerQuery.Set("")
		p.TreeFilterOpen.Set(false)
		p.TreeFilterQuery.Set("")
		p.ExpandedDirs.Clear()
		p.SelectedPath.Set("")
		clear(p.panesByID)
	}

	p.VaultOpen.Set(c.VaultOpen())
	p.VaultName.Set(c.VaultName())
	p.VaultRoot.Set(c.VaultRoot())
	p.RecentVaults.Set(c.RecentVaults())

	st := c.State()
	p.SidebarOpen.Set(st.SidebarOpen)
	p.SidebarWidth.Set(st.SidebarWidth)
	p.TreeRoots.Set(c.Tree())

	cfg := c.Config()
	p.ThemeMode.Set(cfg.Appearance.Theme)
	p.UIFont.Set(cfg.Appearance.UIFont)
	p.ProseFont.Set(cfg.Appearance.ProseFont)
	p.MonoFont.Set(cfg.Appearance.MonoFont)
	p.ReadingWidth.Set(cfg.Appearance.ReadingWidth)
	p.AutoSave.Set(cfg.Editor.AutoSave)
	p.AssetsDir.Set(cfg.Vault.AssetsDir)

	p.SettingsOpen.Set(c.SettingsOpen())
	p.SettingsTab.Set(c.SettingsTab())
	p.LastError.Set(c.LastError())
	p.RootMoved.Set(c.RootMoved())

	if prompt := c.ActivePrompt(); prompt != nil {
		p.PromptTitle.Set(prompt.Title)
		p.PromptMsg.Set(prompt.Message)
		p.PromptOpen.Set(true)
	} else {
		p.PromptOpen.Set(false)
	}

	ws := c.Workspace()
	leaves := ws.Leaves()
	alivePanes := make(map[workspace.PaneID]struct{}, len(leaves))
	paneList := make([]*PaneProjection, 0, len(leaves))
	for _, leaf := range leaves {
		alivePanes[leaf.ID] = struct{}{}
		pp, ok := p.panesByID[leaf.ID]
		if !ok {
			pp = newPaneProjection(leaf.ID)
			p.panesByID[leaf.ID] = pp
		}
		syncPaneProjection(pp, leaf, c)
		paneList = append(paneList, pp)
	}
	maps.DeleteFunc(p.panesByID, func(id workspace.PaneID, _ *PaneProjection) bool {
		_, ok := alivePanes[id]
		return !ok
	})
	p.Panes.Set(paneList)
	p.ActivePaneID.Set(ws.ActivePane)

	if sig := workspaceLayoutSig(ws); sig != p.lastWsLayoutSig {
		p.lastWsLayoutSig = sig
		p.WorkspaceRev.Set(p.WorkspaceRev.Peek() + 1)
	}

	activePP := p.panesByID[ws.ActivePane]
	if activePP == nil && len(paneList) > 0 {
		activePP = paneList[0]
	}
	if activePP != nil {
		activePath := activePP.DocPath.Peek()
		p.ActiveDocPath.Set(activePath)
		if activePath != "" {
			p.SelectedPath.Set(activePath)
		}
	} else {
		p.ActiveDocPath.Set("")
	}
}

func syncPaneProjection(pp *PaneProjection, leaf *workspace.LeafPane, c *app.Controller) {
	tabs := syncTabItemsInto(pp.tabItems, leaf.Tabs, c)
	pp.Tabs.Set(tabs)
	pp.ActiveIdx.Set(leaf.Active)

	activePath := ""
	var viewMode workspace.ViewMode
	if active := leaf.ActiveTab(); active != nil {
		activePath = active.DocPath
		viewMode = active.ViewMode
	}
	pp.DocPath.Set(activePath)

	sess := c.Session(activePath)
	if sess != nil && sess.Buf != nil {
		pp.SessionID.Set(sess.ID)
		pp.DocReady.Set(true)
		pp.DocLocked.Set(sess.FileOpLocked)
		pp.DocLoadErr.Set("")
		pp.DocKind.Set(sess.Kind)
		pp.DocDirty.Set(sess.Dirty())
		pp.DocSaving.Set(sess.Saving)
		pp.Conflict.Set(sess.Conflict)
		pp.SaveErr.Set(sess.SaveErr)
		isMarkdown := sess.Kind == ext.DocKind("markdown")
		pp.SourceMode.Set(isMarkdown && viewMode == workspace.ViewModeSource)

		rev := sess.Buf.Revision()
		needSync := pp.syncedBuf != sess.Buf ||
			pp.syncedRev != rev ||
			pp.syncedTxSeq != sess.LastTxSeq ||
			pp.syncedKind != sess.Kind ||
			(!isMarkdown && pp.syncedPlainSeq != sess.PlainTextSyncSeq)
		if needSync {
			pp.syncedBuf = sess.Buf
			pp.syncedRev = rev
			pp.syncedTxSeq = sess.LastTxSeq
			pp.syncedKind = sess.Kind
			pp.syncedPlainSeq = sess.PlainTextSyncSeq
			// Markdown 文档直接共享 *text.Buffer，不在主线程热路径分配整篇 String；
			// 仅纯文本回退视图按需同步 EditorText（且通过 syncedKind / PlainTextSyncSeq 响应扩展名切换与锁定拒写）。
			if !isMarkdown {
				pp.EditorText.Set(sess.Buf.String())
			} else if pp.EditorText.Peek() != "" {
				pp.EditorText.Set("")
			}
			pp.DocSyncSeq.Set(pp.DocSyncSeq.Peek() + 1)
		}
	} else {
		pp.SessionID.Set(0)
		pp.DocReady.Set(false)
		pp.DocLocked.Set(false)
		if activePath != "" {
			pp.DocLoadErr.Set(c.LoadError(activePath))
		} else {
			pp.DocLoadErr.Set("")
		}
		pp.DocKind.Set(ext.DocKind("plaintext"))
		pp.DocDirty.Set(false)
		pp.DocSaving.Set(false)
		pp.Conflict.Set(app.ConflictNone)
		pp.SaveErr.Set("")
		pp.SourceMode.Set(false)
		if pp.syncedBuf != nil || pp.EditorText.Peek() != "" {
			pp.syncedBuf = nil
			pp.syncedRev = 0
			pp.syncedTxSeq = 0
			pp.syncedKind = ""
			pp.syncedPlainSeq = 0
			pp.EditorText.Set("")
			pp.DocSyncSeq.Set(pp.DocSyncSeq.Peek() + 1)
		}
	}
}

func workspaceLayoutSig(ws *workspace.Workspace) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	writeU32 := func(v uint32) {
		buf[0] = byte(v)
		buf[1] = byte(v >> 8)
		buf[2] = byte(v >> 16)
		buf[3] = byte(v >> 24)
		_, _ = h.Write(buf[:4])
	}
	if ws == nil {
		return 0
	}
	writeU32(uint32(ws.ActivePane))
	var walk func(n workspace.PaneNode)
	walk = func(n workspace.PaneNode) {
		switch node := n.(type) {
		case *workspace.LeafPane:
			writeU32(1)
			writeU32(uint32(node.ID))
		case *workspace.SplitPane:
			writeU32(2)
			writeU32(uint32(node.ID))
			writeU32(uint32(node.Axis))
			writeU32(math.Float32bits(node.Share))
			walk(node.First)
			walk(node.Second)
		}
	}
	walk(ws.Root)
	return h.Sum64()
}

func syncTabItemsInto(cache map[workspace.TabID]*TabItem, raw []workspace.Tab, c *app.Controller) []*TabItem {
	// 统计基础显示名出现次数，仅同名冲突时补最短父目录前缀（docs/ui.md §5.2）。
	counts := make(map[string]int, len(raw))
	titles := make([]string, len(raw))
	for i, t := range raw {
		titles[i] = baseTabTitle(t.DocPath)
		counts[titles[i]]++
	}

	alive := make(map[workspace.TabID]struct{}, len(raw))
	items := make([]*TabItem, len(raw))
	for i, t := range raw {
		alive[t.ID] = struct{}{}
		title := titles[i]
		if counts[title] > 1 {
			dir := path.Dir(t.DocPath)
			if dir != "." && dir != "" {
				title = path.Base(dir) + "/" + title
			}
		}
		var dirty, saving bool
		var conflict app.ConflictKind
		if s := c.Session(t.DocPath); s != nil {
			dirty = s.Dirty()
			saving = s.Saving
			conflict = s.Conflict
		}

		item, ok := cache[t.ID]
		if !ok {
			item = &TabItem{
				ID:       t.ID,
				DocPath:  ui.NewSignal(t.DocPath),
				Title:    ui.NewSignal(title),
				Dirty:    ui.NewSignal(dirty),
				Saving:   ui.NewSignal(saving),
				Conflict: ui.NewSignal(conflict),
			}
			cache[t.ID] = item
		} else {
			item.DocPath.Set(t.DocPath)
			item.Title.Set(title)
			item.Dirty.Set(dirty)
			item.Saving.Set(saving)
			item.Conflict.Set(conflict)
		}
		items[i] = item
	}
	maps.DeleteFunc(cache, func(id workspace.TabID, _ *TabItem) bool {
		_, ok := alive[id]
		return !ok
	})
	return items
}

func baseTabTitle(docPath string) string {
	base := path.Base(docPath)
	if strings.HasSuffix(strings.ToLower(base), ".md") && len(base) > 3 {
		return base[:len(base)-3]
	}
	return base
}
