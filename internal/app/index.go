package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"cella/internal/core/ext"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/core/vault"
)

const (
	defaultOverlayIndexDelay = 300 * time.Millisecond
	defaultSnapshotSaveDelay = 2 * time.Second
	maxIndexWorkers          = 4
)

// Index 返回当前知识库的只读双层派生索引（仅在主线程调用）。
func (c *Controller) Index() *index.Index {
	return c.idx
}

// IndexResolveGen 返回仅在文件集合或别名集合变化时递增的链接解析代际。
func (c *Controller) IndexResolveGen() uint64 {
	if c.idx == nil {
		return 0
	}
	return c.idx.ResolveGen()
}

// IndexContentGen 返回文档内容、大纲、反链或文件表变化时递增的索引内容代际。
func (c *Controller) IndexContentGen() uint64 {
	if c.idx == nil {
		return 0
	}
	return c.idx.ContentGen()
}

func (c *Controller) isIndexExtractable(docPath string) bool {
	if _, _, ok := c.extReg.IndexExtractorForPath(docPath); ok {
		return true
	}
	return strings.HasSuffix(strings.ToLower(docPath), ".txt")
}

// extractTextForIndex 使用已注册扩展提取器（或纯文本兜底）从不可变字符串提取结构化索引摘要。
// 本方法只读不触碰任何主线程可变状态，可在后台 goroutine 安全调用。
func (c *Controller) extractTextForIndex(docPath, content string) (ext.ExtractedDoc, bool) {
	if ex, _, ok := c.extReg.IndexExtractorForPath(docPath); ok {
		doc, err := ex.Extract(ext.ContentSource{
			DocPath: docPath,
			Bytes:   []byte(content),
		})
		if err == nil {
			return doc, true
		}
		return ext.ExtractedDoc{}, false
	}
	if strings.HasSuffix(strings.ToLower(docPath), ".txt") {
		return extractPlainText(docPath, content), true
	}
	return ext.ExtractedDoc{}, false
}

func extractPlainText(docPath, raw string) ext.ExtractedDoc {
	norm := text.NormalizeNewlines(raw)
	base := path.Base(docPath)
	var segments []ext.PlainSegment
	pos := 0
	for pos <= len(norm) {
		end := len(norm)
		if rel := strings.IndexByte(norm[pos:], '\n'); rel >= 0 {
			end = pos + rel
		}
		line := strings.TrimSpace(norm[pos:end])
		if line != "" {
			segments = append(segments, ext.PlainSegment{
				BlockStart: pos,
				Text:       line,
			})
		}
		if end >= len(norm) {
			break
		}
		pos = end + 1
	}
	return ext.ExtractedDoc{
		Title:         base,
		PlainText:     norm,
		PlainSegments: segments,
	}
}

func flattenVaultFiles(nodes []*vault.Node) []index.FileEntry {
	var out []index.FileEntry
	var walk func(list []*vault.Node)
	walk = func(list []*vault.Node) {
		for _, n := range list {
			if n.IsDir {
				walk(n.Children)
				continue
			}
			out = append(out, index.FileEntry{
				Path:            n.Path,
				Size:            n.Size,
				ModTimeUnixNano: n.ModTime.UnixNano(),
			})
		}
	}
	walk(nodes)
	return out
}

func (c *Controller) onScanResultForIndex(nodes []*vault.Node) {
	if c.scope == nil || c.idx == nil {
		return
	}
	files := flattenVaultFiles(nodes)
	needExtract, removed := c.idx.SyncFileList(files, c.isIndexExtractable)
	if len(removed) > 0 {
		c.snapshotNeedsSave = true
	}
	if len(needExtract) == 0 {
		c.idx.MarkDiskReady()
		if c.snapshotNeedsSave {
			c.snapshotNeedsSave = false
			c.saveIndexSnapshotAsync()
		}
		return
	}

	c.indexScanSeq++
	seq := c.indexScanSeq
	epoch := c.indexEpoch
	// 批量扫描与文件监听、保存、打开重载共享按路径递增的 diskExtractSeq，彻底杜绝旧扫描回执回滚更新的监听索引。
	reqSeqs := make(map[string]uint64, len(needExtract))
	for _, fe := range needExtract {
		c.diskExtractSeq[fe.Path]++
		reqSeqs[fe.Path] = c.diskExtractSeq[fe.Path]
	}
	scope := c.scope
	scope.wg.Go(func() {
		items := c.extractDiskBatch(scope.ctx, scope.v, needExtract, reqSeqs)
		if scope.ctx.Err() != nil {
			return
		}
		c.postEvent(IndexBatchEvent{
			VaultGen:   scope.gen,
			IndexEpoch: epoch,
			IndexSeq:   seq,
			Items:      items,
			Complete:   true,
		})
	})
}

func (c *Controller) extractDiskBatch(ctx context.Context, v *vault.Vault, files []index.FileEntry, reqSeqs map[string]uint64) []IndexBatchItem {
	if len(files) == 0 {
		return nil
	}
	workers := min(maxIndexWorkers, len(files))
	jobs := make(chan index.FileEntry, len(files))
	for _, fe := range files {
		jobs <- fe
	}
	close(jobs)

	var (
		mu  sync.Mutex
		out = make([]IndexBatchItem, 0, len(files))
		wg  sync.WaitGroup
	)
	for range workers {
		wg.Go(func() {
			for fe := range jobs {
				if ctx.Err() != nil {
					return
				}
				extractSeq := reqSeqs[fe.Path]
				content, stamp, err := v.ReadText(fe.Path)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						mu.Lock()
						out = append(out, IndexBatchItem{File: fe, Deleted: true, ExtractSeq: extractSeq})
						mu.Unlock()
					}
					continue
				}
				doc, ok := c.extractTextForIndex(fe.Path, content)
				if !ok {
					continue
				}
				fe.Size = stamp.Size
				fe.ModTimeUnixNano = stamp.ModTime.UnixNano()
				fe.SHA256 = stamp.SHA256
				mu.Lock()
				out = append(out, IndexBatchItem{File: fe, Doc: doc, ExtractSeq: extractSeq})
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}

func (c *Controller) applyIndexBatch(e IndexBatchEvent) {
	if e.VaultGen != c.vaultGen || c.idx == nil {
		return
	}
	// 严格核对重建代次与单调扫描序号，防止重建前或旧扫描回执污染当前磁盘索引。
	if e.IndexEpoch != c.indexEpoch || e.IndexSeq < c.appliedIndexSeq {
		return
	}
	c.appliedIndexSeq = e.IndexSeq

	for _, item := range e.Items {
		if item.ExtractSeq < c.diskExtractSeq[item.File.Path] {
			continue
		}
		if item.Deleted {
			c.idx.RemoveDiskFile(item.File.Path)
			continue
		}
		// 若文件在扫描在途已被重命名或移入废纸篓，拒绝复活旧路径。
		if !c.idx.HasFile(item.File.Path) {
			continue
		}
		// 若会话已以更新落盘时间戳保存该文件，拒绝被较早扫描结果回滚磁盘基准。
		if s := c.sessions[item.File.Path]; s != nil && s.Stamp != nil && s.Stamp.SHA256 != item.File.SHA256 && s.Stamp.ModTime.UnixNano() > item.File.ModTimeUnixNano {
			continue
		}
		c.idx.UpsertDiskDoc(item.File, item.Doc)
	}
	if e.Complete {
		c.idx.MarkDiskReady()
		c.snapshotNeedsSave = false
		c.saveIndexSnapshotAsync()
	}
	c.notify()
}

// reextractDiskPaths 在收到文件监听事件时强制读取磁盘并先核对磁盘基准 SHA-256（不经覆盖层遮蔽），
// 仅内容确实变化时才执行解析并携带按路径单调递增序号汇总回传主线程，彻底防止同路径并发回执乱序回滚。
func (c *Controller) reextractDiskPaths(paths []string) {
	if c.scope == nil || c.idx == nil || len(paths) == 0 {
		return
	}
	scope := c.scope
	epoch := c.indexEpoch
	var targets []string
	knownSHA := make(map[string][32]byte, len(paths))
	reqSeqs := make(map[string]uint64, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if _, dup := seen[p]; dup || !c.isIndexExtractable(p) {
			continue
		}
		seen[p] = struct{}{}
		targets = append(targets, p)
		c.diskExtractSeq[p]++
		reqSeqs[p] = c.diskExtractSeq[p]
		if sha, ok := c.idx.DiskSHA256(p); ok {
			knownSHA[p] = sha
		}
	}
	if len(targets) == 0 {
		return
	}
	scope.wg.Go(func() {
		var items []IndexBatchItem
		for _, p := range targets {
			if scope.ctx.Err() != nil {
				return
			}
			seq := reqSeqs[p]
			content, stamp, err := scope.v.ReadText(p)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					items = append(items, IndexBatchItem{
						File:       index.FileEntry{Path: p},
						Deleted:    true,
						ExtractSeq: seq,
					})
				}
				continue
			}
			if prevSHA, ok := knownSHA[p]; ok && prevSHA == stamp.SHA256 {
				continue
			}
			doc, ok := c.extractTextForIndex(p, content)
			if !ok {
				continue
			}
			items = append(items, IndexBatchItem{
				File: index.FileEntry{
					Path:            p,
					Size:            stamp.Size,
					ModTimeUnixNano: stamp.ModTime.UnixNano(),
					SHA256:          stamp.SHA256,
				},
				Doc:        doc,
				ExtractSeq: seq,
			})
		}
		if len(items) == 0 || scope.ctx.Err() != nil {
			return
		}
		c.postEvent(IndexDiskDocEvent{
			VaultGen:   scope.gen,
			IndexEpoch: epoch,
			Items:      items,
		})
	})
}

func (c *Controller) applyIndexDiskDoc(e IndexDiskDocEvent) {
	if e.VaultGen != c.vaultGen || c.idx == nil || e.IndexEpoch != c.indexEpoch {
		return
	}
	changed := false
	for _, item := range e.Items {
		if item.ExtractSeq < c.diskExtractSeq[item.File.Path] {
			continue
		}
		if item.Deleted {
			c.idx.RemoveDiskFile(item.File.Path)
			changed = true
			continue
		}
		if !c.idx.HasFile(item.File.Path) {
			continue
		}
		if curSHA, ok := c.idx.DiskSHA256(item.File.Path); ok && curSHA == item.File.SHA256 {
			continue
		}
		if s := c.sessions[item.File.Path]; s != nil && s.Stamp != nil && s.Stamp.SHA256 != item.File.SHA256 && s.Stamp.ModTime.UnixNano() > item.File.ModTimeUnixNano {
			continue
		}
		c.idx.UpsertDiskDoc(item.File, item.Doc)
		changed = true
	}
	if changed {
		c.scheduleIndexSnapshotSave()
		c.notify()
	}
}

// scheduleOverlayIndex 为已打开文档的高频编辑安排防抖内存覆盖提取（300ms），绝不写入磁盘快照。
func (c *Controller) scheduleOverlayIndex(s *DocSession) {
	if c.scope == nil || c.idx == nil || s == nil || s.Buf == nil {
		return
	}
	if !c.isIndexExtractable(s.DocPath) {
		return
	}
	s.stopOverlayIndex()
	token := s.overlayIndexToken
	scope := c.scope
	sid := s.ID
	delay := cmp.Or(c.opts.OverlayIndexDelay, defaultOverlayIndexDelay)
	s.overlayIndexStopper = c.opts.AfterFunc(delay, func() {
		if scope.ctx.Err() != nil {
			return
		}
		c.postEvent(OverlayIndexTickEvent{
			VaultGen:  scope.gen,
			SessionID: sid,
			Token:     token,
		})
	})
}

func (c *Controller) applyOverlayIndexTick(e OverlayIndexTickEvent) {
	if e.VaultGen != c.vaultGen || c.scope == nil {
		return
	}
	s := c.byID[e.SessionID]
	if s == nil || s.Buf == nil || s.overlayIndexToken != e.Token {
		return
	}
	s.overlayIndexStopper = nil
	if !s.Dirty() || !c.isIndexExtractable(s.DocPath) {
		return
	}
	// 主线程先取不可变快照字符串，后台协程绝不触碰主线程可变 *text.Buffer。
	snap := s.Buf.Snapshot()
	scope := c.scope
	sid := s.ID
	docPath := s.DocPath
	reloadGen := s.ReloadGen
	rev := snap.Revision
	rawText := snap.Text

	scope.wg.Go(func() {
		if scope.ctx.Err() != nil {
			return
		}
		doc, ok := c.extractTextForIndex(docPath, rawText)
		if !ok || scope.ctx.Err() != nil {
			return
		}
		c.postEvent(OverlayIndexedEvent{
			VaultGen:  scope.gen,
			SessionID: sid,
			DocPath:   docPath,
			ReloadGen: reloadGen,
			Revision:  rev,
			Doc:       doc,
		})
	})
}

func (c *Controller) applyOverlayIndexed(e OverlayIndexedEvent) {
	if e.VaultGen != c.vaultGen || c.idx == nil {
		return
	}
	s := c.byID[e.SessionID]
	// 严格核对 VaultGen + SessionID + DocPath + ReloadGen + Revision 与脏态，过期结果静默丢弃。
	if s == nil || s.DocPath != e.DocPath || s.ReloadGen != e.ReloadGen || s.Buf == nil || s.Buf.Revision() != e.Revision || !s.Dirty() {
		return
	}
	s.overlayIndexedRev = e.Revision
	c.idx.SetOverlayDoc(s.DocPath, e.Doc)
	c.notify()
}

// onDocSavedForIndex 在保存成功回执到达主线程时更新磁盘基准层：
// 始终用本次落盘快照更新 diskDocs，仅当内存无更新未保存编辑时才撤销 overlayDocs。
func (c *Controller) onDocSavedForIndex(s *DocSession, stamp vault.FileStamp, savedDoc *ext.ExtractedDoc) {
	if c.idx == nil || s == nil {
		return
	}
	if savedDoc != nil {
		c.diskExtractSeq[s.DocPath]++
		c.idx.UpsertDiskDoc(index.FileEntry{
			Path:            s.DocPath,
			Size:            stamp.Size,
			ModTimeUnixNano: stamp.ModTime.UnixNano(),
			SHA256:          stamp.SHA256,
		}, *savedDoc)
	}
	if !s.Dirty() {
		s.stopOverlayIndex()
		s.overlayIndexedRev = 0
		c.idx.ClearOverlayDoc(s.DocPath)
	}
	c.scheduleIndexSnapshotSave()
}

// rebuildIndex 响应手动「重建索引」命令：取消在途快照写入、删除 .cella/index.bin 并基于最新扫盘重新全量提取。
func (c *Controller) rebuildIndex() {
	if c.scope == nil || c.idx == nil {
		return
	}
	c.scope.stopIndexSnapshotTimer()
	c.scope.indexDirty = false
	c.scope.indexSeq.Add(1)
	c.scope.indexMu.Lock()
	_ = c.scope.v.RemoveMetaFile(index.SnapshotFileName)
	c.scope.indexMu.Unlock()

	c.idx.Reset()
	c.snapshotNeedsSave = true
	c.indexEpoch++
	c.indexScanSeq++
	c.appliedIndexSeq = c.indexScanSeq
	clear(c.diskExtractSeq)
	for _, s := range c.sessions {
		s.overlayIndexedRev = 0
		if s.Dirty() {
			c.scheduleOverlayIndex(s)
		}
	}
	c.triggerScan()
	c.toast("正在重建知识库索引")
	c.notify()
}

// scheduleIndexSnapshotSave 防抖合并高频保存与监听变更后的 .cella/index.bin 落盘，退出/切库时同步兜底刷新。
func (c *Controller) scheduleIndexSnapshotSave() {
	if c.scope == nil || c.idx == nil || !c.idx.DiskReady() {
		return
	}
	scope := c.scope
	scope.stopIndexSnapshotTimer()
	token := scope.indexDebounceToken
	scope.indexDebounceStopper = c.opts.AfterFunc(defaultSnapshotSaveDelay, func() {
		if scope.ctx.Err() != nil {
			return
		}
		c.postEvent(IndexSnapshotTickEvent{
			VaultGen: scope.gen,
			Token:    token,
		})
	})
}

func (c *Controller) applyIndexSnapshotTick(e IndexSnapshotTickEvent) {
	if e.VaultGen != c.vaultGen || c.scope == nil || c.scope.indexDebounceToken != e.Token {
		return
	}
	c.scope.indexDebounceStopper = nil
	c.saveIndexSnapshotAsync()
}

// saveIndexSnapshotAsync 单飞串行化 .cella/index.bin 原子落盘：
// 主线程仅做浅拷贝导出 DiskSnapshot，二进制序列化与 CRC32 全部在后台 goroutine 执行。
func (c *Controller) saveIndexSnapshotAsync() {
	if c.scope == nil || c.idx == nil || !c.idx.DiskReady() {
		return
	}
	scope := c.scope
	scope.stopIndexSnapshotTimer()
	if scope.indexSaving {
		scope.indexDirty = true
		return
	}
	snap := c.idx.ExportDiskSnapshot()
	scope.indexSaving = true
	scope.indexDirty = false
	seq := scope.indexSeq.Add(1)
	scope.wg.Go(func() {
		if scope.ctx.Err() == nil && seq >= scope.indexSeq.Load() {
			if data, err := index.MarshalSnapshot(snap); err == nil {
				scope.indexMu.Lock()
				if seq >= scope.indexSeq.Load() {
					_ = index.SaveSnapshotBytes(scope.v, data)
				}
				scope.indexMu.Unlock()
			}
		}
		c.postEvent(IndexSnapshotSavedEvent{VaultGen: scope.gen})
	})
}

func (c *Controller) persistIndexSnapshotSync() {
	if c.scope == nil || c.idx == nil || !c.idx.DiskReady() {
		return
	}
	c.scope.stopIndexSnapshotTimer()
	data, err := c.idx.MarshalDiskSnapshot()
	if err != nil {
		return
	}
	scope := c.scope
	seq := scope.indexSeq.Add(1)
	scope.indexMu.Lock()
	defer scope.indexMu.Unlock()
	if seq < scope.indexSeq.Load() {
		return
	}
	_ = index.SaveSnapshotBytes(scope.v, data)
}
