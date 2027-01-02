package app

import (
	"cella/internal/core/ext"
	"cella/internal/core/index"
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
	LoadedDoc   *ext.ExtractedDoc // 随读盘顺带提取的磁盘基准摘要，避免主线程二次解析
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
	SavedDoc  *ext.ExtractedDoc // 保存成功时与本次落盘精确对应的磁盘索引摘要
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
	CheckSeq  uint64
	ReqSeq    uint64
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

type openRevSnapshot struct {
	SessionID SessionID
	ReloadGen uint64
	Revision  uint64
}

// FileOpResultEvent 携带新建、重命名、移动或移入废纸篓的后台执行结果。
type FileOpResultEvent struct {
	VaultGen        uint64
	Op              FileOpKind
	PaneID          workspace.PaneID
	OpenIfExists    bool
	OldPath         string
	NewPath         string
	RewritePlan     *index.RenameRewritePlan // 仅 FileOpRenameMove 携带移动前冻结的改链计划
	PreMoveResolver *index.Index             // 仅 FileOpRenameMove 携带移动前只读解析快照，供改写期重规划
	OpenRevs        map[string]openRevSnapshot
	Err             error
}

func (FileOpResultEvent) isEvent() {}

// LinkRewriteBatchDoneEvent 携带未打开文档后台串行改链完成后的磁盘基准与汇总统计。
type LinkRewriteBatchDoneEvent struct {
	VaultGen     uint64
	LockedPaths  []string
	UpdatedDisk  []IndexBatchItem
	UpdatedCount int
	Skipped      []string
}

func (LinkRewriteBatchDoneEvent) isEvent() {}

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

// IndexBatchItem 表示后台批量磁盘索引提取出的单条记录或已删除路径。
type IndexBatchItem struct {
	File       index.FileEntry
	Doc        ext.ExtractedDoc
	Deleted    bool
	ExtractSeq uint64 // 仅文件监听触发的重提取携带按路径递增序号，丢弃乱序旧回执
}

// IndexBatchEvent 携带扫描后后台批量提取的磁盘基准索引，按 VaultGen、重建代次与单调 IndexSeq 过滤过期回执。
type IndexBatchEvent struct {
	VaultGen   uint64
	IndexEpoch uint64
	IndexSeq   uint64
	Items      []IndexBatchItem
	Complete   bool
}

func (IndexBatchEvent) isEvent() {}

// IndexDiskDocEvent 携带文件监听触发的批量哈希校验重提取结果。
type IndexDiskDocEvent struct {
	VaultGen   uint64
	IndexEpoch uint64
	Items      []IndexBatchItem
}

func (IndexDiskDocEvent) isEvent() {}

// IndexSnapshotTickEvent 通知主线程启动防抖合并后的 .cella/index.bin 异步落盘。
type IndexSnapshotTickEvent struct {
	VaultGen uint64
	Token    uint64
}

func (IndexSnapshotTickEvent) isEvent() {}

// OverlayIndexTickEvent 通知主线程为指定会话启动防抖内存覆盖提取。
type OverlayIndexTickEvent struct {
	VaultGen  uint64
	SessionID SessionID
	Token     uint64
}

func (OverlayIndexTickEvent) isEvent() {}

// OverlayIndexedEvent 携带已打开未落盘会话的内存覆盖提取结果，严禁持久化到 index.bin。
type OverlayIndexedEvent struct {
	VaultGen  uint64
	SessionID SessionID
	DocPath   string
	ReloadGen uint64
	Revision  uint64
	Doc       ext.ExtractedDoc
}

func (OverlayIndexedEvent) isEvent() {}

// IndexSnapshotSavedEvent 通知主线程单飞 .cella/index.bin 落盘完成，可继续合并写入后续变更。
type IndexSnapshotSavedEvent struct {
	VaultGen uint64
}

func (IndexSnapshotSavedEvent) isEvent() {}

// FileOpKind 标识 Vault 文件系统操作种类。
type FileOpKind uint8

const (
	FileOpCreateDoc FileOpKind = iota
	FileOpCreateFolder
	FileOpRenameMove
	FileOpTrash
)
