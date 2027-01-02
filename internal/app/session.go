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
type TxEntry struct {
	Seq          uint64
	OriginPaneID workspace.PaneID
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

	Saving          bool // 单飞串行标志：同一时刻最多一个保存任务在途
	ForceOverwrite  bool // 用户在冲突横幅显式选择「覆盖写入」时为 true
	RecreateOnly    bool // 用户在外部删除横幅选择「重新创建」时为 true，走独占创建
	Conflict        ConflictKind
	SaveErr         string
	RetryBackoff    time.Duration
	autoSaveToken   uint64
	autoSaveStopper func()
	watchDirty      bool // 保存进行期间收到该路径文件监听事件时置位，写盘收口后补做一次对账
	FileOpLocked    bool // 重命名/移动/废纸篓系统调用在途期间只读锁定，避免界面与磁盘分叉
	Composing       bool // IME 组字进行中：暂停自动保存，避免落盘尚未确认的中间拼音串
	PasteInFlight   bool // 同一会话的粘贴图片写盘单飞门禁，避免快速连按 ⌘V 产生孤儿副本

	ReloadGen        uint64 // 每次外部静默重载或冲突重载替换 Buffer 时递增，彻底杜绝 Revision 归零 ABA
	PlainTextSyncSeq uint64 // 纯文本回退视图在锁定拒写时递增，避免热路径调用 Buffer.String() 对比
	LastTxSeq        uint64 // 单调递增事务序号，区分全量重载（LastTxSeq==0）与增量提交
	recentTxs        []TxEntry
}

// recordTx 追加已提交事务并维持有界队列长度，显式清零淘汰槽位避免底层数组滞留旧字符串。
func (s *DocSession) recordTx(origin workspace.PaneID, tx text.Transaction) {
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
