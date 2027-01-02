package app

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"cella/internal/core/ext"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
)

// ---- 单飞串行保存队列、冲突解决与外部监听对账 ----

func (c *Controller) saveDocManual(docPath string) {
	c.commitActiveInput()
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil {
		return
	}
	if s.Conflict != ConflictNone {
		c.setError("文档存在外部修改冲突，请在横幅中选择处理方式")
		return
	}
	if !s.Dirty() || s.Saving {
		return
	}
	c.startSave(s)
}

func (c *Controller) scheduleAutoSave(s *DocSession, delay time.Duration) {
	if s == nil || c.scope == nil {
		return
	}
	s.stopAutoSave()
	token := s.autoSaveToken
	gen := c.vaultGen
	sid := s.ID
	s.autoSaveStopper = c.opts.AfterFunc(delay, func() {
		c.postEvent(AutoSaveTickEvent{
			VaultGen:  gen,
			SessionID: sid,
			Token:     token,
		})
	})
}

func (c *Controller) startSave(s *DocSession) {
	if c.scope == nil || s == nil || s.Saving || (!s.Dirty() && !s.RecreateOnly && !s.ForceOverwrite) {
		return
	}
	if s.Conflict != ConflictNone && !s.ForceOverwrite && !s.RecreateOnly {
		return
	}

	s.stopAutoSave()
	s.Saving = true
	s.SaveErr = ""

	scope := c.scope
	sid := s.ID
	docPath := s.DocPath
	snap := s.Buf.Snapshot()
	diskBytes := snap.DiskBytes()
	targetRev := snap.Revision
	recreateOnly := s.RecreateOnly

	var expected *vault.FileStamp
	if s.Stamp != nil && !s.ForceOverwrite && !recreateOnly {
		cp := *s.Stamp
		expected = &cp
	}

	saveFn := c.opts.SaveFunc
	if saveFn == nil {
		saveFn = func(v *vault.Vault, p string, data []byte, exp *vault.FileStamp) (vault.FileStamp, error) {
			return v.SaveText(p, data, exp)
		}
	}

	c.notify()

	scope.wg.Go(func() {
		var (
			stamp    vault.FileStamp
			err      error
			conflict bool
			deleted  bool
		)
		if recreateOnly {
			// 「重新创建」严格走独占创建，避免覆盖同步工具刚刚恢复的同名文件。
			stamp, err = scope.v.CreateFile(docPath, diskBytes)
			conflict = errors.Is(err, vault.ErrExists) || errors.Is(err, os.ErrExist)
		} else {
			stamp, err = saveFn(scope.v, docPath, diskBytes, expected)
			conflict = errors.Is(err, vault.ErrConflict)
			deleted = errors.Is(err, vault.ErrDeleted)
		}
		var savedDoc *ext.ExtractedDoc
		if err == nil {
			if extracted, ok := c.extractTextForIndex(docPath, snap.Text); ok {
				savedDoc = &extracted
			}
		}
		c.postEvent(SaveResultEvent{
			VaultGen:  scope.gen,
			SessionID: sid,
			DocPath:   docPath,
			TargetRev: targetRev,
			Stamp:     stamp,
			SavedDoc:  savedDoc,
			Err:       err,
			Conflict:  conflict,
			Deleted:   deleted,
		})
	})
}

func (c *Controller) applySaveResult(e SaveResultEvent) {
	if e.VaultGen != c.vaultGen {
		return
	}
	s := c.byID[e.SessionID]
	if s == nil {
		return
	}

	s.Saving = false

	if e.Err == nil {
		// 仅保存成功时更新已落盘基准；绝不因内存 Revision 前进而丢弃成功回执。
		s.SavedRev = e.TargetRev
		stampCopy := e.Stamp
		s.Stamp = &stampCopy
		s.checkSeq++
		s.Conflict = ConflictNone
		s.ForceOverwrite = false
		s.RecreateOnly = false
		s.SaveErr = ""
		s.RetryBackoff = 0
		c.onDocSavedForIndex(s, e.Stamp, e.SavedDoc)

		// 若写盘期间又有新编辑且不在 IME 组字中，立即串联下一轮保存；否则先补做期间收到的监听对账再推进挂起操作。
		if s.Dirty() && !s.Composing {
			c.startSave(s)
		} else {
			pendingMoveOrTrash := c.pending != nil &&
				(c.pending.kind == PendingRenameMove || c.pending.kind == PendingTrash) &&
				pathMatchesPrefix(s.DocPath, c.pending.oldPath)
			if s.watchDirty && !s.Composing && !s.FileOpLocked && !pendingMoveOrTrash {
				s.watchDirty = false
				c.checkSessionAgainstDisk(s)
			}
			c.advancePendingAfterSave(s.ID, true)
		}
		c.notify()
		return
	}

	// 保存失败：保留未保存态、释放串行队列并避免立即无限重试。
	wasRecreate := s.RecreateOnly
	s.ForceOverwrite = false
	s.RecreateOnly = false
	switch {
	case e.Conflict:
		s.Conflict = ConflictModified
		s.SaveErr = "磁盘文件已被外部修改"
		s.stopAutoSave()
	case e.Deleted:
		s.Conflict = ConflictDeleted
		s.SaveErr = "磁盘原文件已被外部删除"
		s.stopAutoSave()
	case wasRecreate:
		// 独占重建遭遇权限/磁盘满等非存在性错误时保持删除冲突态，绝不退避改走覆盖写盘。
		s.Conflict = ConflictDeleted
		s.SaveErr = fmt.Sprintf("重新创建失败：%v", e.Err)
		s.stopAutoSave()
	default:
		s.SaveErr = e.Err.Error()
		if s.watchDirty && !s.Composing {
			s.watchDirty = false
			c.checkSessionAgainstDisk(s)
		}
		if c.cfg.Editor.AutoSave {
			if s.RetryBackoff <= 0 {
				s.RetryBackoff = initialRetryBackoff
			} else {
				s.RetryBackoff = min(s.RetryBackoff*2, maxRetryBackoff)
			}
			c.scheduleAutoSave(s, s.RetryBackoff)
		}
	}

	c.advancePendingAfterSave(s.ID, false)
	c.notify()
}

func (c *Controller) resolveConflict(docPath string, action ConflictAction) {
	if c.scope == nil {
		return
	}
	s := c.sessions[docPath]
	if s == nil {
		return
	}

	switch action {
	case ConflictReload:
		if s.Buf == nil {
			return
		}
		// 发起重载前先结束旧组字，确保重载期间新启动的组字能在回执阶段被准确识别并保护。
		if s.Composing {
			c.commitActiveInput()
		}
		scope := c.scope
		sid := s.ID
		expectedRev := s.Buf.Revision()
		scope.wg.Go(func() {
			content, stamp, err := scope.v.ReadText(docPath)
			var loadedDoc *ext.ExtractedDoc
			if err == nil {
				if extracted, ok := c.extractTextForIndex(docPath, content); ok {
					loadedDoc = &extracted
				}
			}
			c.postEvent(DocLoadedEvent{
				VaultGen:    scope.gen,
				DocPath:     docPath,
				Text:        content,
				Stamp:       stamp,
				LoadedDoc:   loadedDoc,
				Err:         err,
				IsReload:    true,
				SessionID:   sid,
				ExpectedRev: expectedRev,
			})
		})

	case ConflictOverwrite:
		s.ForceOverwrite = true
		s.RecreateOnly = false
		s.Conflict = ConflictNone
		s.SaveErr = ""
		c.startSave(s)

	case ConflictRecreate:
		// 不提前清零 Stamp，确保若 CreateFile 失败时不会经普通自动保存绕过独占保护。
		s.ForceOverwrite = false
		s.RecreateOnly = true
		s.Conflict = ConflictNone
		s.SaveErr = ""
		c.startSave(s)

	case ConflictSaveCopy:
		scope := c.scope
		snap := s.Buf.Snapshot()
		diskBytes := snap.DiskBytes()
		copyPath := buildConflictCopyPath(docPath, time.Now())
		scope.wg.Go(func() {
			_, err := scope.v.CreateFile(copyPath, diskBytes)
			c.postEvent(CopySavedEvent{
				VaultGen: scope.gen,
				CopyPath: copyPath,
				Err:      err,
			})
		})
	}
}

func buildConflictCopyPath(docPath string, now time.Time) string {
	ext := path.Ext(docPath)
	base := strings.TrimSuffix(docPath, ext)
	return fmt.Sprintf("%s (冲突副本 %s)%s", base, now.Format("20060102-150405"), ext)
}

// ---- 文件监听与防回环对账 ----

func (c *Controller) applyWatchBatch(e WatchBatchEvent) {
	if e.VaultGen != c.vaultGen || c.scope == nil {
		return
	}

	if e.RootRemoved {
		if err := c.scope.v.ValidateRoot(); errors.Is(err, vault.ErrVaultMoved) {
			c.rootMoved = true
			c.notify()
			return
		}
	}

	c.triggerScan()

	checked := make(map[string]bool)
	var watchPaths []string
	seenWatch := make(map[string]bool)
	assetChanged := false
	for _, ch := range e.Changes {
		candidates := []string{ch.Path}
		if ch.OldPath != "" {
			candidates = append(candidates, ch.OldPath)
		}
		for _, raw := range candidates {
			cleaned, err := vault.CleanDocPath(raw)
			if err != nil {
				continue
			}
			if !seenWatch[cleaned] {
				seenWatch[cleaned] = true
				watchPaths = append(watchPaths, cleaned)
			}
			if c.recordAssetChange(cleaned) {
				assetChanged = true
			}
			if checked[cleaned] {
				continue
			}
			s := c.sessions[cleaned]
			if s == nil {
				continue
			}
			checked[cleaned] = true
			if s.FileOpLocked || s.Saving || s.Composing {
				// 文件操作锁定、写盘或 IME 组字期间暂缓对账并保留 watchDirty，
				// 待重命名回执（按新/原路径）、保存收口或组字结束后补核一次，兼顾防自身回波与不漏真实外部改写。
				s.watchDirty = true
				continue
			}
			c.checkSessionAgainstDisk(s)
		}
	}
	if len(watchPaths) > 0 {
		c.reextractDiskPaths(watchPaths)
	}
	if assetChanged {
		c.notify()
	}
}

func (c *Controller) checkSessionAgainstDisk(s *DocSession) {
	if c.scope == nil || s == nil {
		return
	}
	if s.checkingDisk {
		// 单飞合并连续监听事件：当前核验回执收口后再串行补读一次，绝不丢失后续外部写入。
		s.watchDirty = true
		return
	}
	s.checkingDisk = true
	s.checkReqSeq++
	scope := c.scope
	sid := s.ID
	docPath := s.DocPath
	checkSeq := s.checkSeq
	reqSeq := s.checkReqSeq
	scope.wg.Go(func() {
		content, stamp, err := scope.v.ReadText(docPath)
		c.postEvent(ExternalCheckEvent{
			VaultGen:  scope.gen,
			SessionID: sid,
			DocPath:   docPath,
			CheckSeq:  checkSeq,
			ReqSeq:    reqSeq,
			Text:      content,
			Stamp:     stamp,
			Deleted:   errors.Is(err, os.ErrNotExist),
			Err:       err,
		})
	})
}

func (c *Controller) applyExternalCheck(e ExternalCheckEvent) {
	if e.VaultGen != c.vaultGen {
		return
	}
	s := c.byID[e.SessionID]
	if s == nil {
		return
	}
	if e.ReqSeq != 0 && e.ReqSeq == s.checkReqSeq {
		s.checkingDisk = false
	}
	defer func() {
		if s.watchDirty && !s.checkingDisk && !s.Saving && !s.FileOpLocked && !s.Composing && c.byID[s.ID] == s {
			s.watchDirty = false
			c.checkSessionAgainstDisk(s)
		}
	}()

	if s.Buf == nil || s.DocPath != e.DocPath {
		return
	}
	if s.Saving || s.FileOpLocked || s.Composing {
		// 保存、文件操作锁定或组字在途：绝不静默误判外部删除或清空输入，保留待补核标记在解除后重核。
		s.watchDirty = true
		return
	}
	if e.CheckSeq != s.checkSeq {
		return
	}

	if e.Deleted {
		s.Conflict = ConflictDeleted
		s.SaveErr = "原文件已在外部被删除"
		s.stopAutoSave()
		c.notify()
		return
	}
	if e.Err != nil {
		return
	}

	// 自身原子保存触发的系统事件，其磁盘内容哈希与已落盘基准一致，直接抑制，绝不误报冲突。
	if s.Stamp != nil && e.Stamp.SHA256 == s.Stamp.SHA256 {
		s.Stamp.ModTime = e.Stamp.ModTime
		if s.Dirty() && c.cfg.Editor.AutoSave && !s.Saving && s.Conflict == ConflictNone && s.autoSaveStopper == nil {
			c.scheduleAutoSave(s, c.opts.AutoSaveDelay)
		}
		return
	}

	if !s.Dirty() {
		// 干净文档收到真实外部更新：直接无损静默刷新内存缓冲，并同步刷新磁盘索引基准。
		var loadedDoc *ext.ExtractedDoc
		if extracted, ok := c.extractTextForIndex(e.DocPath, e.Text); ok {
			loadedDoc = &extracted
		}
		c.applyDocLoaded(DocLoadedEvent{
			VaultGen:    e.VaultGen,
			DocPath:     e.DocPath,
			Text:        e.Text,
			Stamp:       e.Stamp,
			LoadedDoc:   loadedDoc,
			IsReload:    true,
			SessionID:   s.ID,
			ExpectedRev: s.Buf.Revision(),
		})
		return
	}

	// 存在未保存本地修改且磁盘已被外部改写：进入冲突态，停止自动保存。
	s.Conflict = ConflictModified
	s.SaveErr = "磁盘文件已被外部修改"
	s.stopAutoSave()
	c.notify()
}

// ---- 非阻塞关闭标签、窗口、退出与挂起操作协调 ----

func (c *Controller) requestCloseTab(paneID workspace.PaneID, tabID workspace.TabID) {
	c.requestCloseTabList(paneID, []workspace.TabID{tabID})
}

func (c *Controller) requestCloseTabs(paneID workspace.PaneID, keepTabID workspace.TabID) {
	p := c.ws.FindPane(paneID)
	if p == nil {
		return
	}
	var ids []workspace.TabID
	for _, t := range p.Tabs {
		if keepTabID == 0 || t.ID != keepTabID {
			ids = append(ids, t.ID)
		}
	}
	c.requestCloseTabList(paneID, ids)
}

func (c *Controller) requestCloseTabList(paneID workspace.PaneID, tabIDs []workspace.TabID) {
	if c.pending != nil {
		c.toast("请先完成或取消当前待确认操作")
		return
	}
	c.commitActiveInput()
	p := c.ws.FindPane(paneID)
	if p == nil || len(tabIDs) == 0 {
		return
	}
	closeSet := make(map[workspace.TabID]bool, len(tabIDs))
	for _, id := range tabIDs {
		closeSet[id] = true
	}

	// 统计本次关闭涉及到的各文档剩余打开标签数，仅当文档不再有其余保留标签时才需落盘等待。
	docClosing := make(map[string]int)
	var validIDs []workspace.TabID
	for _, t := range p.Tabs {
		if closeSet[t.ID] {
			validIDs = append(validIDs, t.ID)
			docClosing[t.DocPath]++
		}
	}
	if len(validIDs) == 0 {
		return
	}

	var dirty []*DocSession
	seen := make(map[SessionID]bool)
	for docPath, closingCount := range docClosing {
		if c.countTabsForDoc(docPath) > closingCount {
			continue
		}
		if s := c.sessions[docPath]; s != nil && (s.Dirty() || s.Saving) && !seen[s.ID] {
			seen[s.ID] = true
			dirty = append(dirty, s)
		}
	}
	if len(dirty) == 0 {
		c.finishCloseTabs(paneID, validIDs)
		return
	}

	c.beginPendingFlush(pendingAction{
		kind:     PendingCloseTab,
		paneID:   paneID,
		tabIDs:   validIDs,
		waitDocs: sessionIDSet(dirty),
	}, dirty)
}

func (c *Controller) finishCloseTabs(paneID workspace.PaneID, tabIDs []workspace.TabID) {
	var docs []string
	if p := c.ws.FindPane(paneID); p != nil {
		closeSet := make(map[workspace.TabID]bool, len(tabIDs))
		for _, id := range tabIDs {
			closeSet[id] = true
		}
		for _, t := range p.Tabs {
			if closeSet[t.ID] {
				docs = append(docs, t.DocPath)
			}
		}
	}
	for _, id := range tabIDs {
		c.ws.CloseTab(paneID, id)
	}
	for _, docPath := range docs {
		if docPath != "" && c.countTabsForDoc(docPath) == 0 {
			delete(c.loadErrs, docPath)
			delete(c.pendingOpenAfterRewrite, docPath)
			if s := c.sessions[docPath]; s != nil {
				s.stopAutoSave()
				s.stopOverlayIndex()
				delete(c.byID, s.ID)
				delete(c.sessions, docPath)
			}
			if c.idx != nil {
				c.idx.ClearOverlayDoc(docPath)
			}
		}
	}
	// 确保关闭或合并窗格后，各可见窗格的新活动标签均已加载内容。
	for _, leaf := range c.ws.Leaves() {
		if tab := leaf.ActiveTab(); tab != nil {
			c.ensureSessionLoaded(leaf.ID, tab.DocPath)
		}
	}
	c.saveVaultStateAsync()
	c.notify()
}

func (c *Controller) countTabsForDoc(docPath string) int {
	n := 0
	for _, leaf := range c.ws.Leaves() {
		for _, t := range leaf.Tabs {
			if t.DocPath == docPath {
				n++
			}
		}
	}
	return n
}

func (c *Controller) dirtyOrSavingSessions(filter func(*DocSession) bool) []*DocSession {
	var out []*DocSession
	for _, s := range c.sessions {
		if filter != nil && !filter(s) {
			continue
		}
		if s.Dirty() || s.Saving {
			out = append(out, s)
		}
	}
	return out
}

func sessionIDSet(list []*DocSession) map[SessionID]bool {
	m := make(map[SessionID]bool, len(list))
	for _, s := range list {
		m[s.ID] = true
	}
	return m
}

func (c *Controller) beginPendingFlush(act pendingAction, targets []*DocSession) {
	c.pending = &act
	hasConflict := false
	for _, s := range targets {
		if s.Conflict != ConflictNone {
			hasConflict = true
			continue
		}
		if !s.Saving && s.Dirty() {
			c.startSave(s)
		}
	}
	if hasConflict {
		c.showPendingFailurePrompt()
	}
	c.notify()
}

func (c *Controller) advancePendingAfterSave(sid SessionID, ok bool) {
	if c.pending == nil || !c.pending.waitDocs[sid] {
		return
	}
	if !ok {
		if c.pending.kind == PendingRenameMove || c.pending.kind == PendingTrash {
			// 重命名/移动/废纸篓遇到保存失败或冲突时直接中止，不破坏原文件。
			c.pending = nil
			c.setError("待操作文档保存失败或存在冲突，已取消本次文件操作")
			return
		}
		c.showPendingFailurePrompt()
		return
	}

	delete(c.pending.waitDocs, sid)
	if len(c.pending.waitDocs) > 0 {
		return
	}
	c.executePendingAction(false)
}

func (c *Controller) showPendingFailurePrompt() {
	if c.pending == nil {
		return
	}
	c.pending.prompting = true
	c.pending.promptInfo = PendingPrompt{
		Kind:    c.pending.kind,
		Title:   "文档尚未成功保存",
		Message: "部分文档保存失败或存在外部修改冲突，是否放弃未保存修改并继续？",
	}
	c.notify()
}

func (c *Controller) confirmDiscardPending() {
	if c.pending == nil {
		return
	}
	c.executePendingAction(true)
}

// remainingDirtyForPending 在执行挂起动作前重新核对受影响文档的最新状态，防止等待期间的新编辑被静默丢弃。
func (c *Controller) remainingDirtyForPending(act *pendingAction) []*DocSession {
	switch act.kind {
	case PendingCloseWindow, PendingQuitApp, PendingSwitchVault:
		return c.dirtyOrSavingSessions(nil)
	case PendingRenameMove, PendingTrash:
		return c.dirtyOrSavingSessions(func(s *DocSession) bool {
			return pathMatchesPrefix(s.DocPath, act.oldPath)
		})
	case PendingCloseTab:
		p := c.ws.FindPane(act.paneID)
		if p == nil {
			return nil
		}
		closeSet := make(map[workspace.TabID]bool, len(act.tabIDs))
		for _, id := range act.tabIDs {
			closeSet[id] = true
		}
		docClosing := make(map[string]int)
		for _, t := range p.Tabs {
			if closeSet[t.ID] {
				docClosing[t.DocPath]++
			}
		}
		var out []*DocSession
		seen := make(map[SessionID]bool)
		for docPath, closingCount := range docClosing {
			if c.countTabsForDoc(docPath) > closingCount {
				continue
			}
			if s := c.sessions[docPath]; s != nil && (s.Dirty() || s.Saving) && !seen[s.ID] {
				seen[s.ID] = true
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func (c *Controller) executePendingAction(discard bool) {
	act := c.pending
	if act == nil {
		return
	}
	if !discard {
		// 等待异步刷盘期间用户可能开启新的 IME 组字，最终执行前再次提交输入并复核脏态。
		c.commitActiveInput()
		if more := c.remainingDirtyForPending(act); len(more) > 0 {
			if act.kind == PendingRenameMove || act.kind == PendingTrash {
				for _, s := range more {
					if s.Conflict != ConflictNone {
						c.pending = nil
						c.setError("待操作文档存在未解决冲突，已取消本次文件操作")
						return
					}
				}
			}
			act.waitDocs = sessionIDSet(more)
			c.beginPendingFlush(*act, more)
			return
		}
	}
	c.pending = nil

	switch act.kind {
	case PendingCloseTab:
		c.finishCloseTabs(act.paneID, act.tabIDs)
	case PendingCloseWindow:
		c.persistVaultStateSync()
		c.persistIndexSnapshotSync()
		c.closeCurrentVault()
		c.closingNow = true
		if c.host != nil {
			c.host.OnCloseReady(false)
		}
	case PendingQuitApp:
		c.persistVaultStateSync()
		c.persistIndexSnapshotSync()
		c.closeCurrentVault()
		c.closingNow = true
		if c.host != nil {
			c.host.OnCloseReady(true)
		}
	case PendingSwitchVault:
		if err := c.openVaultImmediate(act.targetDir); err != nil {
			c.setError(fmt.Sprintf("无法切换知识库：%v", err))
		}
	case PendingRenameMove:
		c.executeRenameOrMove(act.oldPath, act.newPath)
	case PendingTrash:
		c.executeTrash(act.oldPath)
	}
}
