package app

import (
	"fmt"
	"strings"
	"time"

	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/text"
)

// flushPendingOverlaysForRewrite 在冻结重命名改链计划前，同步刷入尚在 300ms 防抖窗口内
// 或异步提取尚未回执的脏会话索引，确保最新输入的双链与偏移均被纳入改链计划。
func (c *Controller) flushPendingOverlaysForRewrite() {
	if c.idx == nil {
		return
	}
	for _, s := range c.sessions {
		if s == nil || s.Buf == nil || !s.Dirty() {
			continue
		}
		if s.overlayIndexStopper == nil && s.overlayIndexedRev == s.Buf.Revision() {
			continue
		}
		if !c.isIndexExtractable(s.DocPath) {
			continue
		}
		s.stopOverlayIndex()
		snap := s.Buf.Snapshot()
		if doc, ok := c.extractTextForIndex(s.DocPath, snap.Text); ok {
			s.overlayIndexedRev = snap.Revision
			c.idx.SetOverlayDoc(s.DocPath, doc)
		}
	}
}

func (c *Controller) applyRenameRewritePlan(
	plan *index.RenameRewritePlan,
	preMoveResolver *index.Index,
	openRevs map[string]openRevSnapshot,
) {
	if plan == nil || c.scope == nil {
		return
	}
	if plan.IndexIncomplete {
		c.toast("已完成移动；索引尚未构建完成，未自动更新其他文档引用")
		return
	}
	if len(plan.Jobs) == 0 {
		return
	}

	// 改写已打开文档前先提交任何在途 IME 组字，避免底层 Buffer 变动破坏 replaceOriginSel。
	c.commitActiveInput()

	// 预解析已打开会话的规范绝对路径，防止库内常规文件软链被当作闭文件覆盖已打开原文件。
	openCanonical := make(map[string]struct{}, len(c.sessions))
	for p := range c.sessions {
		if abs, err := c.scope.v.Resolve(p); err == nil {
			openCanonical[abs] = struct{}{}
		}
	}

	var (
		openUpdated     int
		skipped         []string
		closedJobs      []closedRewriteItem
		closedCanonical = make(map[string]struct{})
	)

	for _, job := range plan.Jobs {
		rewriter, _, ok := c.extReg.LinkRewriterForPath(job.NewSourcePath)
		if !ok {
			continue
		}
		if s := c.sessions[job.NewSourcePath]; s != nil && s.Buf != nil {
			if s.Conflict != ConflictNone || s.FileOpLocked || s.Composing || c.scope.v.IsReadOnly(job.NewSourcePath) {
				skipped = append(skipped, job.NewSourcePath)
				continue
			}
			src := s.Buf.String()
			targets := job.Targets
			// 若该已打开引用文档在异步 Move 期间发生过编辑/重载，基于最新正文重新提取并规划改写目标。
			if orig, has := openRevs[job.OldSourcePath]; !has || orig.SessionID != s.ID || orig.ReloadGen != s.ReloadGen || orig.Revision != s.Buf.Revision() {
				if preMoveResolver == nil || c.idx == nil {
					skipped = append(skipped, job.NewSourcePath)
					continue
				}
				doc, okEx := c.extractTextForIndex(job.NewSourcePath, src)
				if !okEx {
					skipped = append(skipped, job.NewSourcePath)
					continue
				}
				targets = c.idx.PlanSingleDocRewrite(
					job.OldSourcePath,
					job.NewSourcePath,
					plan.OldPrefix,
					plan.NewPrefix,
					doc.Links,
					func(lk ext.ExtractedLink) index.ResolveResult {
						return preMoveResolver.ResolveLink(job.OldSourcePath, lk)
					},
				)
			}
			changes, skippedLinks := rewriter.RewriteLinks(src, targets)
			if skippedLinks > 0 {
				skipped = append(skipped, job.NewSourcePath)
			}
			if len(changes) == 0 {
				continue
			}
			// 通过单次系统事务应用全部改写，MapAllPanes=true 使所有窗格走 MapOffset 保留各自光标与选区。
			tx, err := text.ApplyChanges(s.Buf, changes, text.Caret(0), text.Caret(0), text.MergeNone, time.Now())
			if err != nil {
				if skippedLinks == 0 {
					skipped = append(skipped, job.NewSourcePath)
				}
				continue
			}
			s.History.Push(tx)
			c.finishDocMutation(s, 0, tx, true, true)
			snap := s.Buf.Snapshot()
			if doc, ok := c.extractTextForIndex(s.DocPath, snap.Text); ok && c.idx != nil {
				s.overlayIndexedRev = snap.Revision
				c.idx.SetOverlayDoc(s.DocPath, doc)
			}
			openUpdated += len(changes)
			continue
		}

		// 闭文件安全门禁（fail-closed）：
		// 1) 若规划时来自内存覆盖层（移动期间被关闭）或缺少磁盘 SHA-256 基准，拒绝盲写；
		// 2) 若软链解析目标与已打开会话或另一待改写闭文件重合，跳过避免覆盖冲突。
		if job.FromOverlay || !job.HasSHA256 {
			skipped = append(skipped, job.NewSourcePath)
			continue
		}
		if abs, err := c.scope.v.Resolve(job.NewSourcePath); err == nil {
			if _, isOpen := openCanonical[abs]; isOpen {
				skipped = append(skipped, job.NewSourcePath)
				continue
			}
			if _, dupClosed := closedCanonical[abs]; dupClosed {
				skipped = append(skipped, job.NewSourcePath)
				continue
			}
			closedCanonical[abs] = struct{}{}
		}

		// 未打开文档：在主线程递增引用计数锁，防止改写途中被打开或重复改写导致分叉。
		c.rewritingPaths[job.NewSourcePath]++
		closedJobs = append(closedJobs, closedRewriteItem{
			job:      job,
			rewriter: rewriter,
		})
	}

	if len(closedJobs) == 0 {
		c.reportRewriteSummary(openUpdated, skipped)
		return
	}

	scope := c.scope
	lockedPaths := make([]string, len(closedJobs))
	for i, item := range closedJobs {
		lockedPaths[i] = item.job.NewSourcePath
	}

	scope.wg.Go(func() {
		var (
			closedUpdated int
			updatedDisk   []IndexBatchItem
			closedSkipped []string
		)
		for _, item := range closedJobs {
			if scope.ctx.Err() != nil {
				closedSkipped = append(closedSkipped, item.job.NewSourcePath)
				continue
			}
			p := item.job.NewSourcePath
			diskText, stamp, err := scope.v.ReadText(p)
			if err != nil {
				closedSkipped = append(closedSkipped, p)
				continue
			}
			// 强制 CAS 校验：若磁盘文件在快照之后已被外部修改，拒绝盲写并记入跳过列表。
			if stamp.SHA256 != item.job.ExpectedSHA256 {
				closedSkipped = append(closedSkipped, p)
				continue
			}
			buf := text.NewBuffer(diskText)
			changes, skippedLinks := item.rewriter.RewriteLinks(buf.String(), item.job.Targets)
			if skippedLinks > 0 {
				closedSkipped = append(closedSkipped, p)
			}
			if len(changes) == 0 {
				continue
			}
			if _, err := text.ApplyChanges(buf, changes, text.Caret(0), text.Caret(0), text.MergeNone, time.Now()); err != nil {
				if skippedLinks == 0 {
					closedSkipped = append(closedSkipped, p)
				}
				continue
			}
			snap := buf.Snapshot()
			expected := stamp
			newStamp, err := scope.v.SaveText(p, snap.DiskBytes(), &expected)
			if err != nil {
				if skippedLinks == 0 {
					closedSkipped = append(closedSkipped, p)
				}
				continue
			}
			closedUpdated += len(changes)
			if doc, ok := c.extractTextForIndex(p, snap.Text); ok {
				updatedDisk = append(updatedDisk, IndexBatchItem{
					File: index.FileEntry{
						Path:            p,
						Size:            newStamp.Size,
						ModTimeUnixNano: newStamp.ModTime.UnixNano(),
						SHA256:          newStamp.SHA256,
					},
					Doc: doc,
				})
			}
		}

		allSkipped := append(skipped, closedSkipped...)
		c.postEvent(LinkRewriteBatchDoneEvent{
			VaultGen:     scope.gen,
			LockedPaths:  lockedPaths,
			UpdatedDisk:  updatedDisk,
			UpdatedCount: openUpdated + closedUpdated,
			Skipped:      allSkipped,
		})
	})
}

type closedRewriteItem struct {
	job      index.DocRewriteJob
	rewriter ext.LinkRewriter
}

func (c *Controller) applyLinkRewriteBatchDone(e LinkRewriteBatchDoneEvent) {
	if e.VaultGen != c.vaultGen {
		return
	}
	for _, p := range e.LockedPaths {
		if n := c.rewritingPaths[p] - 1; n > 0 {
			c.rewritingPaths[p] = n
		} else {
			delete(c.rewritingPaths, p)
		}
	}
	if c.idx != nil && len(e.UpdatedDisk) > 0 {
		updated := false
		for _, item := range e.UpdatedDisk {
			// 若改写期间文件已被外部/应用删除，严禁经迟到回执复活已删路径。
			if !c.idx.HasFile(item.File.Path) {
				continue
			}
			c.diskExtractSeq[item.File.Path]++
			c.idx.UpsertDiskDoc(item.File, item.Doc)
			updated = true
		}
		if updated {
			c.scheduleIndexSnapshotSave()
		}
	}
	// 仅对仍存在可见标签且已完全解锁的延迟文档发起加载，杜绝零标签僵尸会话泄漏。
	for _, p := range e.LockedPaths {
		if c.rewritingPaths[p] > 0 {
			continue
		}
		if paneID, waiting := c.pendingOpenAfterRewrite[p]; waiting {
			delete(c.pendingOpenAfterRewrite, p)
			if c.countTabsForDoc(p) > 0 {
				c.ensureSessionLoaded(paneID, p)
			}
		}
	}
	c.reportRewriteSummary(e.UpdatedCount, e.Skipped)
	c.resumePendingAfterFileOps()
	c.notify()
}

func (c *Controller) reportRewriteSummary(updatedCount int, skipped []string) {
	switch {
	case len(skipped) > 0 && updatedCount > 0:
		c.toast(fmt.Sprintf("已更新 %d 处引用，跳过 %d 个文件（冲突/只读/外部变更/语法受限）：%s",
			updatedCount, len(skipped), summarizePaths(skipped, 3)))
	case len(skipped) > 0:
		c.toast(fmt.Sprintf("已移动，跳过 %d 个未更新引用的文件（冲突/只读/外部变更/语法受限）：%s",
			len(skipped), summarizePaths(skipped, 3)))
	case updatedCount > 0:
		c.toast(fmt.Sprintf("已同步更新 %d 处引用", updatedCount))
	}
}

func summarizePaths(paths []string, maxShow int) string {
	if len(paths) <= maxShow {
		return strings.Join(paths, "、")
	}
	return strings.Join(paths[:maxShow], "、") + fmt.Sprintf(" 等 %d 项", len(paths))
}

// RewritingInFlight 报告当前是否仍有后台未打开文档的引用改写任务在途（供并发保护与测试收口）。
func (c *Controller) RewritingInFlight() bool {
	return len(c.rewritingPaths) > 0
}
