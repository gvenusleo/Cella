package app

import (
	"time"

	"cella/internal/core/ext"
	"cella/internal/core/text"
	"cella/internal/core/vault"
)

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

	LastTx    text.Transaction // 最近一次细粒度编辑/撤销/重做提交的事务，供编辑器增量解析与选区同步
	LastTxSeq uint64           // 单调递增事务序号，区分全量重载（LastTxSeq==0）与增量提交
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
