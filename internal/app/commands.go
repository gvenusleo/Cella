// Package app 实现纯 Go（零 GUI 依赖）的应用控制器：
// 单向命令流（Command -> Dispatch -> Apply）、Vault 生命周期、文档会话、
// 单飞串行保存队列、非阻塞关闭/退出协调以及防回环文件变更对账。
package app

import (
	"cella/internal/core/config"
	"cella/internal/core/text"
	"cella/internal/core/workspace"
)

// CommandID 标识统一的用户动作，供菜单、快捷键与后续命令面板共享。
type CommandID string

const (
	CmdOpenVault        CommandID = "vault.open"
	CmdToggleSidebar    CommandID = "view.toggle-sidebar"
	CmdToggleSourceMode CommandID = "view.toggle-source-mode"
	CmdOpenSettings     CommandID = "view.open-settings"
	CmdNewNote          CommandID = "doc.new-note"
	CmdNewFolder        CommandID = "doc.new-folder"
	CmdSaveDoc          CommandID = "doc.save"
	CmdCloseTab         CommandID = "tab.close"
	CmdRenameDoc        CommandID = "doc.rename"
	CmdMoveDoc          CommandID = "doc.move"
	CmdTrashDoc         CommandID = "doc.trash"
	CmdRevealDoc        CommandID = "doc.reveal"
	CmdReloadConflict   CommandID = "conflict.reload"
	CmdOverwriteDoc     CommandID = "conflict.overwrite"
	CmdSaveConflictCopy CommandID = "conflict.save-copy"
)

// Command 表示从视图层翻译而来的强类型用户意图。
type Command interface {
	isCommand()
}

// OpenVaultCmd 打开或切换至指定本地目录作为当前 Vault。
type OpenVaultCmd struct {
	Dir string
}

func (OpenVaultCmd) isCommand() {}

// ToggleSidebarCmd 切换左侧侧栏岛显隐。
type ToggleSidebarCmd struct{}

func (ToggleSidebarCmd) isCommand() {}

// SetSidebarWidthCmd 调整侧栏岛宽度。
type SetSidebarWidthCmd struct {
	Width float32
}

func (SetSidebarWidthCmd) isCommand() {}

// OpenDocCmd 在当前或指定窗格打开文档。
type OpenDocCmd struct {
	PaneID  workspace.PaneID // 0 表示当前活动窗格
	DocPath string
}

func (OpenDocCmd) isCommand() {}

// CreateDocCmd 创建新文档并在当前窗格打开。
type CreateDocCmd struct {
	DocPath string
	Initial string
}

func (CreateDocCmd) isCommand() {}

// CreateFolderCmd 在 Vault 内创建子目录。
type CreateFolderCmd struct {
	DirPath string
}

func (CreateFolderCmd) isCommand() {}

// RenameOrMoveCmd 重命名或移动文件/目录（异步完成受影响会话落盘后执行）。
type RenameOrMoveCmd struct {
	OldPath string
	NewPath string
}

func (RenameOrMoveCmd) isCommand() {}

// TrashDocCmd 将文件或目录移入系统废纸篓（异步刷盘后通过 Host.TrashItem 执行，不永久删除）。
type TrashDocCmd struct {
	DocPath string
}

func (TrashDocCmd) isCommand() {}

// RevealDocCmd 在系统文件管理器中定位显示指定条目。
type RevealDocCmd struct {
	DocPath string
}

func (RevealDocCmd) isCommand() {}

// ActivateTabCmd 激活指定窗格中的标签。
type ActivateTabCmd struct {
	PaneID workspace.PaneID
	TabID  workspace.TabID
}

func (ActivateTabCmd) isCommand() {}

// CloseTabCmd 请求关闭单个标签；若文档有未保存修改则先异步保存，失败或冲突时询问用户。
type CloseTabCmd struct {
	PaneID workspace.PaneID
	TabID  workspace.TabID
}

func (CloseTabCmd) isCommand() {}

// CloseTabsCmd 请求批量关闭指定窗格内的标签；KeepTabID 非零时保留该标签（关闭其他），为零时关闭全部。
type CloseTabsCmd struct {
	PaneID    workspace.PaneID
	KeepTabID workspace.TabID
}

func (CloseTabsCmd) isCommand() {}

// ReorderTabCmd 重排同一窗格内的标签顺序。
type ReorderTabCmd struct {
	PaneID  workspace.PaneID
	FromIdx int
	ToIdx   int
}

func (ReorderTabCmd) isCommand() {}

// EditDocTextCmd 由纯文本基础视图提交全文替换编辑（步骤 3 起 Markdown 编辑器使用 ApplyDocChangesCmd 提交细粒度事务）。
type EditDocTextCmd struct {
	DocPath string
	NewText string
}

func (EditDocTextCmd) isCommand() {}

// ApplyDocChangesCmd 向文档共享 Buffer 提交细粒度非重叠变更，并写入统一 core/text.History 撤销栈。
type ApplyDocChangesCmd struct {
	DocPath          string
	Changes          []text.Change
	BeforeSel        text.Selection
	AfterSel         text.Selection
	Merge            text.MergeKind
	CoalescePrevUndo bool // GTK / Windows IMM32 先 UnmarkText 再 ReplaceText 时合并为单个撤销单元
}

func (ApplyDocChangesCmd) isCommand() {}

// UndoDocCmd 在指定文档（空表示当前活动文档）上执行一步撤销。
type UndoDocCmd struct {
	DocPath string
}

func (UndoDocCmd) isCommand() {}

// RedoDocCmd 在指定文档（空表示当前活动文档）上执行一步重做。
type RedoDocCmd struct {
	DocPath string
}

func (RedoDocCmd) isCommand() {}

// SetDocComposingCmd 同步文档的 IME 组字状态；组字期间暂停自动保存，结束后按需恢复。
type SetDocComposingCmd struct {
	DocPath   string
	Composing bool
}

func (SetDocComposingCmd) isCommand() {}

// SaveDocCmd 手动触发指定文档（空表示当前活动文档）立即保存。
type SaveDocCmd struct {
	DocPath string
}

func (SaveDocCmd) isCommand() {}

// ResolveConflictCmd 响应外部修改或删除冲突横幅的操作。
type ResolveConflictCmd struct {
	DocPath string
	Action  ConflictAction
}

func (ResolveConflictCmd) isCommand() {}

// ConflictAction 枚举冲突横幅支持的用户决策。
type ConflictAction uint8

const (
	ConflictReload ConflictAction = iota
	ConflictOverwrite
	ConflictSaveCopy
	ConflictRecreate
)

// SetThemeCmd 即时切换并持久化主题模式。
type SetThemeCmd struct {
	Mode config.ThemeMode
}

func (SetThemeCmd) isCommand() {}

// SetAutoSaveCmd 切换并持久化自动保存开关。
type SetAutoSaveCmd struct {
	Enabled bool
}

func (SetAutoSaveCmd) isCommand() {}

// SetReadingWidthCmd 切换并持久化阅读列宽度。
type SetReadingWidthCmd struct {
	Width int
}

func (SetReadingWidthCmd) isCommand() {}

// SetAssetsDirCmd 更新并持久化默认附件目录。
type SetAssetsDirCmd struct {
	Dir string
}

func (SetAssetsDirCmd) isCommand() {}

// SetFontsCmd 更新并持久化界面、正文与等宽字体（空字符串表示回退系统默认字体）。
type SetFontsCmd struct {
	UIFont    *string
	ProseFont *string
	MonoFont  *string
}

func (SetFontsCmd) isCommand() {}

// RevealVaultMetaCmd 在系统文件管理器中定位显示当前知识库根目录或指定元数据文件（如 config.json）。
type RevealVaultMetaCmd struct {
	RelPath string // 空表示知识库根目录，非空表示 .cella/<RelPath>
}

func (RevealVaultMetaCmd) isCommand() {}

// SetSettingsOpenCmd 打开或关闭设置浮层。
type SetSettingsOpenCmd struct {
	Open bool
	Tab  string
}

func (SetSettingsOpenCmd) isCommand() {}

// ConfirmDiscardPendingCmd 用户在关闭/切换冲突提示中确认放弃未保存修改继续操作。
type ConfirmDiscardPendingCmd struct{}

func (ConfirmDiscardPendingCmd) isCommand() {}

// CancelPendingActionCmd 取消挂起的关闭/切换/重命名操作。
type CancelPendingActionCmd struct{}

func (CancelPendingActionCmd) isCommand() {}

// DismissErrorCmd 关闭顶部错误提示。
type DismissErrorCmd struct{}

func (DismissErrorCmd) isCommand() {}
