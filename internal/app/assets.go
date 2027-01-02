package app

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"cella/internal/core/text"
	"cella/internal/core/vault"
)

const maxSVGAttachmentBytes = 2 << 20

// RunVaultBinaryTask 在后台受限并发池内安全读取 Vault 内的本地二进制附件（如 Markdown 引用的图片），
// 并在同一后台协程内执行 fn（供视图层离主线程完成图片解码与缩放）。
// 任务受 vaultScope.assetSem 并发上限与 ctx / scope.ctx 双取消控制，确保切库、关标签或退出时不堆积句柄或访问已关闭的 *os.Root。
func (c *Controller) RunVaultBinaryTask(
	ctx context.Context,
	relPath string,
	maxBytes int64,
	fn func(vaultGen uint64, data []byte, err error),
) bool {
	if c.scope == nil || fn == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	cleaned, err := vault.CleanDocPath(relPath)
	if err != nil {
		return false
	}
	if maxBytes <= 0 || maxBytes > vault.MaxBinarySize {
		maxBytes = vault.MaxBinarySize
	}
	scope := c.scope
	scope.wg.Go(func() {
		select {
		case scope.assetSem <- struct{}{}:
			defer func() { <-scope.assetSem }()
		case <-scope.ctx.Done():
			return
		case <-ctx.Done():
			return
		}
		if scope.ctx.Err() != nil || ctx.Err() != nil {
			return
		}
		data, readErr := scope.v.ReadBinary(cleaned, maxBytes)
		if scope.ctx.Err() != nil || ctx.Err() != nil {
			return
		}
		fn(scope.gen, data, readErr)
	})
	return true
}

func (c *Controller) pasteImage(cmd PasteImageCmd) {
	if c.scope == nil || !c.ensureRootValid() {
		return
	}
	docPath := cmd.DocPath
	if docPath == "" {
		docPath = c.ActiveDocPath()
	}
	s := c.sessions[docPath]
	if s == nil || s.Buf == nil || s.FileOpLocked || s.PasteInFlight {
		return
	}
	if cmd.SessionID != 0 && s.ID != cmd.SessionID {
		return
	}
	if len(cmd.Data) == 0 && strings.TrimSpace(cmd.SourceFilePath) == "" {
		return
	}
	if len(cmd.Data) > vault.MaxBinarySize {
		c.toast("图片体积超过 32 MiB 上限，无法粘贴保存")
		return
	}

	s.PasteInFlight = true
	scope := c.scope
	assetsDir := cmp.Or(strings.TrimSpace(c.cfg.Vault.AssetsDir), "assets")
	ext := cmp.Or(strings.TrimSpace(cmd.Ext), "png")
	rawData := bytes.Clone(cmd.Data)
	srcFile := strings.TrimSpace(cmd.SourceFilePath)
	sessID := s.ID
	expectedRev := s.Buf.Revision()
	if cmd.HasExpectedRev {
		expectedRev = cmd.ExpectedRev
	}
	expectedReloadGen := s.ReloadGen
	if cmd.ExpectedReloadGen != 0 {
		expectedReloadGen = cmd.ExpectedReloadGen
	}
	sel := cmd.Sel
	formatLink := cmd.FormatLink

	scope.wg.Go(func() {
		data := rawData
		if len(data) == 0 && srcFile != "" {
			var err error
			data, err = readLocalImageFile(srcFile, vault.MaxBinarySize)
			if err != nil {
				c.postEvent(ImagePastedEvent{
					VaultGen:          scope.gen,
					PaneID:            cmd.PaneID,
					DocPath:           docPath,
					SessionID:         sessID,
					ExpectedRev:       expectedRev,
					ExpectedReloadGen: expectedReloadGen,
					Sel:               sel,
					FormatLink:        formatLink,
					Err:               err,
				})
				return
			}
		}
		if err := validateImageAttachmentPayload(ext, data); err != nil {
			c.postEvent(ImagePastedEvent{
				VaultGen:          scope.gen,
				PaneID:            cmd.PaneID,
				DocPath:           docPath,
				SessionID:         sessID,
				ExpectedRev:       expectedRev,
				ExpectedReloadGen: expectedReloadGen,
				Sel:               sel,
				FormatLink:        formatLink,
				Err:               err,
			})
			return
		}
		savedPath, err := scope.v.SaveAttachment(assetsDir, ext, data, time.Now())
		c.postEvent(ImagePastedEvent{
			VaultGen:          scope.gen,
			PaneID:            cmd.PaneID,
			DocPath:           docPath,
			SessionID:         sessID,
			ExpectedRev:       expectedRev,
			ExpectedReloadGen: expectedReloadGen,
			Sel:               sel,
			FormatLink:        formatLink,
			SavedPath:         savedPath,
			Err:               err,
		})
	})
}

func (c *Controller) applyImagePasted(e ImagePastedEvent) {
	if e.VaultGen == c.vaultGen {
		if s := c.byID[e.SessionID]; s != nil {
			s.PasteInFlight = false
		}
	}
	if e.Err != nil {
		c.toast(fmt.Sprintf("保存粘贴图片失败：%v", e.Err))
		return
	}
	if e.VaultGen != c.vaultGen || c.scope == nil {
		c.toast("图片已保存至原知识库，当前视图已切换")
		return
	}
	c.recordAssetChange(e.SavedPath)
	c.triggerScan()

	s := c.byID[e.SessionID]
	if s == nil || s.Buf == nil || s.FileOpLocked {
		c.toast(fmt.Sprintf("图片已保存至 %s，原文档已关闭或锁定", e.SavedPath))
		return
	}
	if s.Composing || s.ReloadGen != e.ExpectedReloadGen || s.Buf.Revision() != e.ExpectedRev {
		c.toast(fmt.Sprintf("图片已保存至 %s，文档已变动请手动插入", e.SavedPath))
		return
	}

	inserted := e.SavedPath
	if e.FormatLink != nil {
		inserted = e.FormatLink(s.DocPath, e.SavedPath)
	}
	docLen := s.Buf.Len()
	sMin := s.Buf.SnapToRuneBoundary(max(0, min(e.Sel.Min(), docLen)), false)
	sMax := s.Buf.SnapToRuneBoundary(max(sMin, min(e.Sel.Max(), docLen)), false)
	beforeSel := text.Selection{Anchor: sMin, Head: sMax}
	afterCaret := sMin + len(inserted)

	c.applyDocChanges(ApplyDocChangesCmd{
		OriginPaneID: e.PaneID,
		DocPath:      s.DocPath,
		Changes:      []text.Change{{Start: sMin, End: sMax, Insert: inserted}},
		BeforeSel:    beforeSel,
		AfterSel:     text.Caret(afterCaret),
		Merge:        text.MergeNone,
	})
}

func readLocalImageFile(absPath string, maxBytes int64) ([]byte, error) {
	if isRemoteOrDevicePath(absPath) {
		return nil, fmt.Errorf("不支持粘贴网络或设备路径文件")
	}
	// 先通过 os.Stat 预检，拒绝 POSIX FIFO 命名管道、设备节点或超限文件，避免 os.Open 永久阻塞后台协程。
	preInfo, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if !preInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("不支持粘贴非常规文件")
	}
	if preInfo.Size() > maxBytes {
		return nil, vault.ErrTooLarge
	}

	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(preInfo, info) {
		return nil, fmt.Errorf("不支持粘贴非常规文件")
	}
	if info.Size() > maxBytes {
		return nil, vault.ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, vault.ErrTooLarge
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("图片文件为空")
	}
	return data, nil
}

func isRemoteOrDevicePath(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

// validateImageAttachmentPayload 在落盘前按魔数校验图片或 SVG 负载，防止伪造扩展名写入非图片文件。
func validateImageAttachmentPayload(ext string, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("图片文件为空")
	}
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), ".")) {
	case "png":
		if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			return nil
		}
	case "jpg", "jpeg":
		if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
			return nil
		}
	case "gif":
		if len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))) {
			return nil
		}
	case "webp":
		if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
			return nil
		}
	case "svg":
		if len(data) > maxSVGAttachmentBytes {
			return fmt.Errorf("SVG 文件超过 2 MiB 上限")
		}
		head := bytes.TrimSpace(data)
		if len(head) > 512 {
			head = head[:512]
		}
		lower := bytes.ToLower(head)
		if bytes.HasPrefix(lower, []byte("<svg")) || (bytes.HasPrefix(lower, []byte("<?xml")) && bytes.Contains(lower, []byte("<svg"))) {
			return nil
		}
	default:
		return fmt.Errorf("不支持的图片扩展名")
	}
	return fmt.Errorf("图片内容格式无效")
}
