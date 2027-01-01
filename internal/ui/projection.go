package ui

import (
	"maps"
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

	ActivePaneID     *ui.Signal[workspace.PaneID]
	Tabs             *ui.Signal[[]*TabItem]
	tabItems         map[workspace.TabID]*TabItem
	ActiveTabIdx     *ui.Signal[int]
	ActiveDocPath    *ui.Signal[string]
	ActiveSessionID  *ui.Signal[app.SessionID]
	ActiveDocSyncSeq *ui.Signal[uint64]
	ActiveDocReady   *ui.Signal[bool]
	ActiveDocLocked  *ui.Signal[bool]
	ActiveDocLoadErr *ui.Signal[string]
	ActiveDocKind    *ui.Signal[ext.DocKind]
	ActiveDocDirty   *ui.Signal[bool]
	ActiveDocSaving  *ui.Signal[bool]
	ActiveConflict   *ui.Signal[app.ConflictKind]
	ActiveSaveErr    *ui.Signal[string]
	SourceMode       *ui.Signal[bool]
	sourceModes      map[app.SessionID]bool

	EditorText     *ui.Signal[string]
	syncedBuf      *text.Buffer // 按 Buffer 实例身份判断是否重载或切库，避免 Revision 归零时漏刷正文
	syncedRev      uint64
	syncedTxSeq    uint64
	syncedVaultGen uint64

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

		ActivePaneID:     ui.NewSignal(workspace.PaneID(1)),
		Tabs:             ui.NewSignalFunc([]*TabItem(nil), slices.Equal),
		tabItems:         make(map[workspace.TabID]*TabItem),
		ActiveTabIdx:     ui.NewSignal(-1),
		ActiveDocPath:    ui.NewSignal(""),
		ActiveSessionID:  ui.NewSignal(app.SessionID(0)),
		ActiveDocSyncSeq: ui.NewSignal(uint64(0)),
		ActiveDocReady:   ui.NewSignal(false),
		ActiveDocLocked:  ui.NewSignal(false),
		ActiveDocLoadErr: ui.NewSignal(""),
		ActiveDocKind:    ui.NewSignal(ext.DocKind("plaintext")),
		ActiveDocDirty:   ui.NewSignal(false),
		ActiveDocSaving:  ui.NewSignal(false),
		ActiveConflict:   ui.NewSignal(app.ConflictNone),
		ActiveSaveErr:    ui.NewSignal(""),
		SourceMode:       ui.NewSignal(false),
		sourceModes:      make(map[app.SessionID]bool),

		EditorText: ui.NewSignal(""),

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

// ToggleSourceMode 在当前活动 Markdown 文档的所见即所得与纯源码视图间切换（⌘/），共享同一 Buffer 与撤销栈。
func (p *Projection) ToggleSourceMode() {
	if !p.VaultOpen.Peek() || !p.ActiveDocReady.Peek() {
		return
	}
	if p.ActiveDocKind.Peek() != ext.DocKind("markdown") {
		return
	}
	sid := p.ActiveSessionID.Peek()
	if sid == 0 {
		return
	}
	next := !p.sourceModes[sid]
	if next {
		p.sourceModes[sid] = true
	} else {
		delete(p.sourceModes, sid)
	}
	p.SourceMode.Set(next)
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
		clear(p.sourceModes)
		p.SourceMode.Set(false)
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
	pane := ws.FindPane(ws.ActivePane)
	p.ActivePaneID.Set(ws.ActivePane)

	var tabs []*TabItem
	activeIdx := -1
	activePath := ""
	if pane != nil {
		tabs = p.syncTabItems(pane.Tabs, c)
		activeIdx = pane.Active
		if active := pane.ActiveTab(); active != nil {
			activePath = active.DocPath
		}
	} else {
		clear(p.tabItems)
	}
	p.Tabs.Set(tabs)
	p.ActiveTabIdx.Set(activeIdx)
	p.ActiveDocPath.Set(activePath)
	if activePath != "" {
		p.SelectedPath.Set(activePath)
	}

	for sid := range p.sourceModes {
		if !c.HasSession(sid) {
			delete(p.sourceModes, sid)
		}
	}

	sess := c.Session(activePath)
	if sess != nil && sess.Buf != nil {
		p.ActiveSessionID.Set(sess.ID)
		p.ActiveDocReady.Set(true)
		p.ActiveDocLocked.Set(sess.FileOpLocked)
		p.ActiveDocLoadErr.Set("")
		p.ActiveDocKind.Set(sess.Kind)
		p.ActiveDocDirty.Set(sess.Dirty())
		p.ActiveDocSaving.Set(sess.Saving)
		p.ActiveConflict.Set(sess.Conflict)
		p.ActiveSaveErr.Set(sess.SaveErr)
		p.SourceMode.Set(sess.Kind == ext.DocKind("markdown") && p.sourceModes[sess.ID])

		rev := sess.Buf.Revision()
		if p.syncedBuf != sess.Buf || p.syncedRev != rev || p.syncedTxSeq != sess.LastTxSeq || p.EditorText.Peek() != sess.Buf.String() {
			txt := sess.Buf.String()
			p.syncedBuf = sess.Buf
			p.syncedRev = rev
			p.syncedTxSeq = sess.LastTxSeq
			p.EditorText.Set(txt)
			p.ActiveDocSyncSeq.Set(p.ActiveDocSyncSeq.Peek() + 1)
		}
	} else {
		p.ActiveSessionID.Set(0)
		p.ActiveDocReady.Set(false)
		p.ActiveDocLocked.Set(false)
		if activePath != "" {
			p.ActiveDocLoadErr.Set(c.LoadError(activePath))
		} else {
			p.ActiveDocLoadErr.Set("")
		}
		p.ActiveDocKind.Set(ext.DocKind("plaintext"))
		p.ActiveDocDirty.Set(false)
		p.ActiveDocSaving.Set(false)
		p.ActiveConflict.Set(app.ConflictNone)
		p.ActiveSaveErr.Set("")
		p.SourceMode.Set(false)
		if p.syncedBuf != nil || p.EditorText.Peek() != "" {
			p.syncedBuf = nil
			p.syncedRev = 0
			p.syncedTxSeq = 0
			p.EditorText.Set("")
			p.ActiveDocSyncSeq.Set(p.ActiveDocSyncSeq.Peek() + 1)
		}
	}
}

func (p *Projection) syncTabItems(raw []workspace.Tab, c *app.Controller) []*TabItem {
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

		item, ok := p.tabItems[t.ID]
		if !ok {
			item = &TabItem{
				ID:       t.ID,
				DocPath:  ui.NewSignal(t.DocPath),
				Title:    ui.NewSignal(title),
				Dirty:    ui.NewSignal(dirty),
				Saving:   ui.NewSignal(saving),
				Conflict: ui.NewSignal(conflict),
			}
			p.tabItems[t.ID] = item
		} else {
			item.DocPath.Set(t.DocPath)
			item.Title.Set(title)
			item.Dirty.Set(dirty)
			item.Saving.Set(saving)
			item.Conflict.Set(conflict)
		}
		items[i] = item
	}
	maps.DeleteFunc(p.tabItems, func(id workspace.TabID, _ *TabItem) bool {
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
