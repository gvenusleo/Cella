package app

import (
	"time"

	"cella/internal/core/ext"
	"cella/internal/core/text"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
)

const maxRecentTxs = 32

// TxEntry 记录单次已提交编辑事务及其发起窗格，供编辑同一文档的其余窗格通过 MapOffset 平移光标。
// MapAllPanes 为 true 表示系统级改写（如重命名自动改链），所有窗格一律走 MapOffset 保留各自光标与选区。
type TxEntry struct {
	Seq          uint64
	OriginPaneID workspace.PaneID
	MapAllPanes  bool
	Tx           text.Transaction
}

// SessionID 是单个文档打开会话的全局递增标识，用于保存回执的精确匹配。
type SessionID uint64

// ConflictKind 描述文档当前是否处于外部修改或删除冲突态。
type ConflictKind uint8

const (
	ConflictNone ConflictKind = iota
	ConflictModified
	ConflictDeleted
)

// DocSession 管理 Vault 内一份已打开文档的共享文本缓冲、磁盘基准与单飞串行保存状态。
type DocSession struct {
	ID      SessionID
	DocPath string
	Kind    ext.DocKind

	Buf      *text.Buffer
	History  *text.History
	SavedRev uint64
	Stamp    *vault.FileStamp // 上次成功读取或落盘的磁盘基准；新未落盘文档或已删重建前可为 nil

	Saving              bool // 单飞串行标志：同一时刻最多一个保存任务在途
	ForceOverwrite      bool // 用户在冲突横幅显式选择「覆盖写入」时为 true
	RecreateOnly        bool // 用户在外部删除横幅选择「重新创建」时为 true，走独占创建
	Conflict            ConflictKind
	SaveErr             string
	RetryBackoff        time.Duration
	autoSaveToken       uint64
	autoSaveStopper     func()
	overlayIndexToken   uint64
	overlayIndexStopper func()
	overlayIndexedRev   uint64 // 最近一次写入 overlayDocs 的缓冲版本，确保异步提取在途也能被重命名同步补齐
	checkSeq            uint64 // 每次编辑、保存、重载或改链递增，丢弃发起于变更之前的过期外部磁盘核验回执
	checkReqSeq         uint64 // 每次发起后台外部核验时递增，用于匹配单飞回执
	checkingDisk        bool   // 单飞标志：同一会话最多一个后台磁盘核验在途，后续监听合并至 watchDirty
	watchDirty          bool   // 保存、锁定、组字或核验在途期间收到监听事件时置位，收口后串行补核一次
	FileOpLocked        bool   // 重命名/移动/废纸篓系统调用在途期间只读锁定，避免界面与磁盘分叉
	Composing           bool   // IME 组字进行中：暂停自动保存，避免落盘尚未确认的中间拼音串
	PasteInFlight       bool   // 同一会话的粘贴图片写盘单飞门禁，避免快速连按 ⌘V 产生孤儿副本

	ReloadGen        uint64 // 每次外部静默重载或冲突重载替换 Buffer 时递增，彻底杜绝 Revision 归零 ABA
	PlainTextSyncSeq uint64 // 纯文本回退视图在锁定拒写时递增，避免热路径调用 Buffer.String() 对比
	LastTxSeq        uint64 // 单调递增事务序号，区分全量重载（LastTxSeq==0）与增量提交
	recentTxs        []TxEntry
}

// recordTx 追加已提交事务并维持有界队列长度，显式清零淘汰槽位避免底层数组滞留旧字符串。
func (s *DocSession) recordTx(origin workspace.PaneID, tx text.Transaction, mapAllPanes bool) {
	s.LastTxSeq++
	if len(s.recentTxs) >= maxRecentTxs {
		drop := len(s.recentTxs) - maxRecentTxs + 1
		copy(s.recentTxs, s.recentTxs[drop:])
		clear(s.recentTxs[len(s.recentTxs)-drop:])
		s.recentTxs = s.recentTxs[:len(s.recentTxs)-drop]
	}
	s.recentTxs = append(s.recentTxs, TxEntry{
		Seq:          s.LastTxSeq,
		OriginPaneID: origin,
		MapAllPanes:  mapAllPanes,
		Tx:           tx,
	})
}

// clearTxLog 清空增量事务日志（在重载或纯文本绕过事务栈修改后调用）。
func (s *DocSession) clearTxLog() {
	s.LastTxSeq = 0
	clear(s.recentTxs)
	s.recentTxs = nil
}

// TxsSince 返回序号严格大于 sinceSeq 的连续事务切片；若缺口超出队列上限返回 false。
func (s *DocSession) TxsSince(sinceSeq uint64) ([]TxEntry, bool) {
	if sinceSeq == s.LastTxSeq {
		return nil, true
	}
	if sinceSeq > s.LastTxSeq || len(s.recentTxs) == 0 {
		return nil, false
	}
	firstSeq := s.recentTxs[0].Seq
	if sinceSeq+1 < firstSeq {
		return nil, false
	}
	offset := int(sinceSeq + 1 - firstSeq)
	if offset < 0 || offset > len(s.recentTxs) {
		return nil, false
	}
	return s.recentTxs[offset:], true
}

// Dirty 报告文档当前是否存在未落盘的内存修改。
func (s *DocSession) Dirty() bool {
	if s == nil || s.Buf == nil {
		return false
	}
	return s.Stamp == nil || s.Buf.Revision() > s.SavedRev
}

// stopAutoSave 取消尚未触发的自动保存或退避重试定时器。
func (s *DocSession) stopAutoSave() {
	s.autoSaveToken++
	if s.autoSaveStopper != nil {
		s.autoSaveStopper()
		s.autoSaveStopper = nil
	}
}

// stopOverlayIndex 取消尚未触发的防抖内存索引提取定时器。
func (s *DocSession) stopOverlayIndex() {
	s.overlayIndexToken++
	if s.overlayIndexStopper != nil {
		s.overlayIndexStopper()
		s.overlayIndexStopper = nil
	}
}
