package ui

import (
	"slices"

	"cella/internal/app"
	"cella/internal/core/ext"
	"cella/internal/core/workspace"
	"github.com/egoist/mygo/ui"
)

// CommandEntry 描述 Cella 统一命令系统中的一条可执行动作，
// 同时驱动原生菜单栏、窗口级快捷键与 ⇧⌘P 命令面板，保证 ID、快捷键提示与可用性严格一致。
type CommandEntry struct {
	ID       app.CommandID
	Title    string
	Keywords string
	Category string
	Shortcut string
	Disabled bool
	Run      func()
}

// Commands 按稳定分组顺序汇总当前窗口的全部内建命令与活跃扩展命令（禁用扩展零暴露）。
func (p *Projection) Commands() []CommandEntry {
	vaultOpen := p.VaultOpen.Peek()
	ap := p.ActivePane()
	hasDoc := vaultOpen && ap != nil && ap.DocPath.Peek() != "" && ap.DocReady.Peek()
	isMarkdown := hasDoc && ap.DocKind.Peek() == ext.DocKind("markdown")
	canSave := hasDoc && ap.DocDirty.Peek()
	canEdit := hasDoc && !ap.DocLocked.Peek()
	hasTab := vaultOpen && ap != nil && len(ap.Tabs.Peek()) > 0
	canClosePane := vaultOpen && len(p.Panes.Peek()) > 1

	entries := []CommandEntry{
		{
			ID:       app.CmdQuickOpen,
			Title:    "快速打开笔记",
			Keywords: "quick open file switch 搜索 切换 打开 文件",
			Category: "检索",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyP),
			Disabled: !vaultOpen,
			Run:      func() { p.OpenPicker(PickerModeQuickOpen) },
		},
		{
			ID:       app.CmdGlobalSearch,
			Title:    "全库全文检索",
			Keywords: "global search fulltext find grep 全文 搜索 检索",
			Category: "检索",
			Shortcut: ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyF),
			Disabled: !vaultOpen,
			Run:      func() { p.OpenPicker(PickerModeSearch) },
		},
		{
			ID:       app.CmdFindInDoc,
			Title:    "页内查找",
			Keywords: "find search in document 查找 页内 搜索",
			Category: "编辑",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyF),
			Disabled: !hasDoc,
			Run:      func() { p.OpenFindInActivePane(false) },
		},
		{
			ID:       app.CmdReplaceInDoc,
			Title:    "页内查找与替换",
			Keywords: "replace find 替换 查找",
			Category: "编辑",
			Shortcut: ui.ShortcutText(ui.Cmd|ui.Alt, ui.KeyF),
			Disabled: !canEdit,
			Run:      func() { p.OpenFindInActivePane(true) },
		},
		{
			ID:       app.CmdNewNote,
			Title:    "新建笔记",
			Keywords: "new note create doc 新建 笔记 文档",
			Category: "文件",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyN),
			Disabled: !vaultOpen,
			Run: func() {
				p.DismissSidebarPopups()
				next := p.Ctrl.NextAvailableNotePath("")
				p.Ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
			},
		},
		{
			ID:       app.CmdNewFolder,
			Title:    "新建文件夹…",
			Keywords: "new folder directory 新建 文件夹 目录",
			Category: "文件",
			Disabled: !vaultOpen,
			Run: func() {
				p.DismissSidebarPopups()
				p.NewFolderParent.Set("")
				p.NewFolderDraft.Set("")
				p.NewFolderOpen.Set(true)
			},
		},
		{
			ID:       app.CmdSaveDoc,
			Title:    "保存当前文档",
			Keywords: "save write 保存",
			Category: "文件",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyS),
			Disabled: !canSave,
			Run:      func() { p.Ctrl.Dispatch(app.SaveDocCmd{}) },
		},
		{
			ID:       app.CmdCloseTab,
			Title:    "关闭当前标签",
			Keywords: "close tab 关闭 标签",
			Category: "文件",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyW),
			Disabled: !hasTab,
			Run: func() {
				curPane := p.ActivePane()
				if curPane == nil {
					return
				}
				tabs := curPane.Tabs.Peek()
				idx := curPane.ActiveIdx.Peek()
				if idx >= 0 && idx < len(tabs) {
					p.Ctrl.Dispatch(app.CloseTabCmd{PaneID: curPane.ID, TabID: tabs[idx].ID})
				}
			},
		},
		{
			ID:       app.CmdToggleSidebar,
			Title:    "切换侧栏",
			Keywords: "toggle sidebar left 侧栏 边栏 文件树",
			Category: "视图",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyBackslash),
			Disabled: !vaultOpen,
			Run:      func() { p.Ctrl.Dispatch(app.ToggleSidebarCmd{}) },
		},
		{
			ID:       app.CmdToggleInspector,
			Title:    "切换右侧检视抽屉",
			Keywords: "toggle inspector outline backlinks info 检视 抽屉 大纲 反链 属性",
			Category: "视图",
			Shortcut: ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyBackslash),
			Disabled: !vaultOpen,
			Run:      func() { p.Ctrl.Dispatch(app.ToggleInspectorCmd{}) },
		},
		{
			ID:       app.CmdSplitHorizontal,
			Title:    "向右拆分窗格",
			Keywords: "split horizontal right pane 拆分 分屏 左右",
			Category: "视图",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyD),
			Disabled: !vaultOpen,
			Run: func() {
				cw, ch := p.ContentAreaSize()
				p.Ctrl.Dispatch(app.SplitPaneCmd{
					AtPane:   p.ActivePaneID.Peek(),
					Axis:     workspace.AxisHorizontal,
					ContentW: cw,
					ContentH: ch,
				})
			},
		},
		{
			ID:       app.CmdSplitVertical,
			Title:    "向下拆分窗格",
			Keywords: "split vertical down pane 拆分 分屏 上下",
			Category: "视图",
			Shortcut: ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyD),
			Disabled: !vaultOpen,
			Run: func() {
				cw, ch := p.ContentAreaSize()
				p.Ctrl.Dispatch(app.SplitPaneCmd{
					AtPane:   p.ActivePaneID.Peek(),
					Axis:     workspace.AxisVertical,
					ContentW: cw,
					ContentH: ch,
				})
			},
		},
		{
			ID:       app.CmdClosePane,
			Title:    "关闭当前窗格",
			Keywords: "close pane 关闭 窗格 分屏",
			Category: "视图",
			Disabled: !canClosePane,
			Run:      func() { p.Ctrl.Dispatch(app.ClosePaneCmd{PaneID: p.ActivePaneID.Peek()}) },
		},
		{
			ID:       app.CmdRebuildIndex,
			Title:    "重建知识库索引",
			Keywords: "rebuild reindex search backlinks 重建 索引",
			Category: "知识库",
			Disabled: !vaultOpen,
			Run:      func() { p.Ctrl.Dispatch(app.RebuildIndexCmd{}) },
		},
		{
			ID:       app.CmdOpenVault,
			Title:    "打开或切换知识库…",
			Keywords: "open vault folder switch 打开 切换 知识库 目录",
			Category: "知识库",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyO),
			Disabled: p.Actions.PickVaultFolder == nil,
			Run: func() {
				if p.Actions.PickVaultFolder != nil {
					p.Actions.PickVaultFolder()
				}
			},
		},
		{
			ID:       app.CmdOpenSettings,
			Title:    "打开设置…",
			Keywords: "settings preferences theme font 设置 偏好 主题 字体",
			Category: "应用",
			Shortcut: ui.ShortcutText(ui.Cmd, ui.KeyComma),
			Run:      func() { openSettingsWindow(p, "") },
		},
	}

	// 动态合入所有活跃扩展暴露的命令（按统一 CommandID 去重与绑定执行器）。
	if reg := p.Ctrl.ExtRegistry(); reg != nil {
		for _, spec := range reg.Commands() {
			cid := app.CommandID(spec.ID)
			if slices.ContainsFunc(entries, func(e CommandEntry) bool { return e.ID == cid }) {
				continue
			}
			entry := CommandEntry{
				ID:       cid,
				Title:    spec.Title,
				Keywords: spec.Keywords,
				Category: spec.Category,
				Shortcut: spec.Shortcut,
			}
			switch cid {
			case app.CmdToggleSourceMode:
				entry.Shortcut = ui.ShortcutText(ui.Cmd, ui.KeySlash)
				entry.Disabled = !isMarkdown
				entry.Run = func() {
					p.Ctrl.Dispatch(app.ToggleViewModeCmd{PaneID: p.ActivePaneID.Peek()})
				}
			default:
				entry.Disabled = true
			}
			entries = append(entries, entry)
		}
	}

	return entries
}

// RunCommand 按统一 CommandID 执行对应命令；不可用或不存在时返回 false。
func (p *Projection) RunCommand(id app.CommandID) bool {
	for _, cmd := range p.Commands() {
		if cmd.ID == id {
			if cmd.Disabled || cmd.Run == nil {
				return false
			}
			cmd.Run()
			return true
		}
	}
	return false
}
