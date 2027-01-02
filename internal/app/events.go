package app

import (
	"cella/internal/core/text"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
)

// WatchOp 表示来自系统文件监听的纯 Go 变更类型。
type WatchOp uint8

const (
	WatchWrite WatchOp = iota
	WatchCreate
	WatchRemove
	WatchRename
)

// WatchChange 描述文件监听批次中的单条相对路径变更。
type WatchChange struct {
	Op      WatchOp
	Path    string
	OldPath string
	IsDir   bool
}

// Event 表示后台任务完成或外部系统回传到主线程的纯 Go 事件。
type Event interface {
	isEvent()
}

// ScanResultEvent 携带后台目录扫描结果（按 VaultGen 过滤过期结果）。
type ScanResultEvent struct {
	VaultGen uint64
	ScanSeq  uint64
	Nodes    []*vault.Node
	Err      error
}

func (ScanResultEvent) isEvent() {}

// DocLoadedEvent 携带后台打开文档的结果。
type DocLoadedEvent struct {
	VaultGen    uint64
	PaneID      workspace.PaneID
	DocPath     string
	Text        string
	Stamp       vault.FileStamp
	Err         error
	IsReload    bool // true 表示冲突「重新加载」或干净文档外部更新后的静默重载
	SessionID   SessionID
	ExpectedRev uint64 // 重载发起时的内存 Revision，回执过期时拒绝覆盖新输入
}

func (DocLoadedEvent) isEvent() {}

// SaveResultEvent 携带单飞串行保存队列的一次写盘回执。
// 成功回执只要仍属当前 VaultGen 与 SessionID，必须更新已落盘基准，绝不因内存 Revision 前进而丢弃。
type SaveResultEvent struct {
	VaultGen  uint64
	SessionID SessionID
	DocPath   string
	TargetRev uint64
	Stamp     vault.FileStamp
	Err       error
	Conflict  bool
	Deleted   bool
}

func (SaveResultEvent) isEvent() {}

// CopySavedEvent 携带「另存为副本」写盘回执。
type CopySavedEvent struct {
	VaultGen uint64
	CopyPath string
	Err      error
}

func (CopySavedEvent) isEvent() {}

// WatchBatchEvent 携带来自文件监听器的变更批次。
type WatchBatchEvent struct {
	VaultGen    uint64
	Changes     []WatchChange
	RootRemoved bool
}

func (WatchBatchEvent) isEvent() {}

// ExternalCheckEvent 携带后台对打开文档磁盘哈希核验的结果，用于精确区分自身保存与真实外部变更。
type ExternalCheckEvent struct {
	VaultGen  uint64
	SessionID SessionID
	DocPath   string
	Text      string
	Stamp     vault.FileStamp
	Deleted   bool
	Err       error
}

func (ExternalCheckEvent) isEvent() {}

// AutoSaveTickEvent 通知控制器对指定会话尝试触发防抖自动保存或退避重试。
type AutoSaveTickEvent struct {
	VaultGen  uint64
	SessionID SessionID
	Token     uint64
}

func (AutoSaveTickEvent) isEvent() {}

// FileOpResultEvent 携带新建、重命名、移动或移入废纸篓的后台执行结果。
type FileOpResultEvent struct {
	VaultGen uint64
	Op       FileOpKind
	OldPath  string
	NewPath  string
	Err      error
}

func (FileOpResultEvent) isEvent() {}

// StateSavedEvent 通知主线程单飞工作区运行态落盘完成，可继续合并写入后续变更。
type StateSavedEvent struct {
	VaultGen uint64
}

func (StateSavedEvent) isEvent() {}

// WatchErrorEvent 通知主线程系统文件监听异常退出。
type WatchErrorEvent struct {
	VaultGen uint64
	Err      error
}

func (WatchErrorEvent) isEvent() {}

// ImagePastedEvent 携带粘贴图片异步落盘结果，由主线程校验代际、重载代次与版本后插入链接语法。
type ImagePastedEvent struct {
	VaultGen          uint64
	PaneID            workspace.PaneID
	DocPath           string
	SessionID         SessionID
	ExpectedRev       uint64
	ExpectedReloadGen uint64
	Sel               text.Selection
	FormatLink        func(docPath, savedPath string) string
	SavedPath         string
	Err               error
}

func (ImagePastedEvent) isEvent() {}

// FileOpKind 标识 Vault 文件系统操作种类。
type FileOpKind uint8

const (
	FileOpCreateDoc FileOpKind = iota
	FileOpCreateFolder
	FileOpRenameMove
	FileOpTrash
)
