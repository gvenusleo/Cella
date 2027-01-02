package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"runtime"
	"strings"
	"time"
)

const maxAttachmentRetries = 1000

// ReadBinary 通过 *os.Root 安全读取 Vault 内的本地常规二进制文件（如 Markdown 引用的本地图片），
// 拒绝逃出根目录的软链、保留目录、命名管道（FIFO）等非常规文件以及超过 maxBytes 上限的文件。
func (v *Vault) ReadBinary(docPath string, maxBytes int64) ([]byte, error) {
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return nil, err
	}
	targetRel, err := v.resolveTargetRel(cleaned)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = MaxBinarySize
	}
	// Open 之前先经 *os.Root Stat 校验类型与体积，防止 POSIX FIFO 永久阻塞 Open 协程。
	preInfo, err := v.fsRoot.Stat(targetRel)
	if err != nil {
		return nil, err
	}
	if !preInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: 目标不是常规文件", ErrInvalidPath)
	}
	if preInfo.Size() > maxBytes {
		return nil, ErrTooLarge
	}

	f, err := v.fsRoot.Open(targetRel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(preInfo, info) {
		return nil, fmt.Errorf("%w: 目标不是常规文件或已在读取期间变更", ErrInvalidPath)
	}
	if info.Size() > maxBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Exists 通过 *os.Root 检查规范化路径是否在 Vault 内存在。
func (v *Vault) Exists(docPath string) bool {
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return false
	}
	if _, err := v.resolveTargetRel(cleaned); err != nil {
		return false
	}
	_, err = v.fsRoot.Lstat(cleaned)
	return err == nil
}

// CreateDir 在 Vault 内经 *os.Root 安全创建目录（不跟随逃出根目录的软链）。
func (v *Vault) CreateDir(dirPath string) error {
	cleaned, err := CleanDocPath(dirPath)
	if err != nil {
		return err
	}
	if _, err := v.resolveTargetRel(cleaned); err != nil {
		return err
	}
	return v.fsRoot.MkdirAll(cleaned, 0o755)
}

// CreateFile 在 Vault 内独占创建新文本文件；目标已存在时返回 ErrExists，绝不覆写。
func (v *Vault) CreateFile(docPath string, initial []byte) (FileStamp, error) {
	if err := validateTextBytes(initial); err != nil {
		return FileStamp{}, err
	}
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return FileStamp{}, err
	}
	if _, err := v.resolveTargetRel(cleaned); err != nil {
		return FileStamp{}, err
	}

	if dir := path.Dir(cleaned); dir != "." {
		if err := v.fsRoot.MkdirAll(dir, 0o755); err != nil {
			return FileStamp{}, err
		}
	}

	f, err := v.fsRoot.OpenFile(cleaned, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return FileStamp{}, ErrExists
		}
		return FileStamp{}, err
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = v.fsRoot.Remove(cleaned)
		}
	}()

	if _, err := f.Write(initial); err != nil {
		_ = f.Close()
		return FileStamp{}, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return FileStamp{}, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return FileStamp{}, err
	}
	if err := f.Close(); err != nil {
		return FileStamp{}, err
	}
	cleanup = false

	if runtime.GOOS != "windows" {
		if d, err := v.fsRoot.Open(path.Dir(cleaned)); err == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}

	return FileStamp{
		ModTime: info.ModTime(),
		Size:    int64(len(initial)),
		SHA256:  sha256.Sum256(initial),
	}, nil
}

// Move 在 Vault 内安全重命名或移动文件/目录，拒绝同名覆盖与目录移入自身子目录，
// 同时支持 macOS/Windows 大小写不敏感文件系统上的纯大小写更名（如 a.md -> A.md）。
// 进程内移动经 moveMu 串行化，常规文件跨路径移动优先使用内核原子 Link+Remove 防止静默覆盖。
func (v *Vault) Move(fromDoc, toDoc string) error {
	fromClean, err := CleanDocPath(fromDoc)
	if err != nil {
		return err
	}
	toClean, err := CleanDocPath(toDoc)
	if err != nil {
		return err
	}
	if fromClean == toClean {
		return nil
	}

	v.moveMu.Lock()
	defer v.moveMu.Unlock()

	if _, err := v.resolveTargetRel(fromClean); err != nil {
		return err
	}
	if _, err := v.resolveTargetRel(toClean); err != nil {
		return err
	}

	fromInfo, err := v.fsRoot.Lstat(fromClean)
	if err != nil {
		return err
	}

	// 阻止目录移入自身子目录（兼顾大小写不敏感文件系统，且在任何 MkdirAll 之前拦截）。
	if fromInfo.IsDir() {
		if strings.HasPrefix(toClean, fromClean+"/") || v.isInsideDir(fromInfo, toClean) {
			return fmt.Errorf("%w: 不能将目录移入自身子目录", ErrInvalidPath)
		}
	}

	sameFile := false
	if toInfo, err := v.fsRoot.Lstat(toClean); err == nil {
		// 仅当目标与源为同一底层文件且仅大小写不同时视为大小写重命名；不同名硬链接返回 ErrExists。
		if !os.SameFile(fromInfo, toInfo) || !strings.EqualFold(fromClean, toClean) {
			return ErrExists
		}
		sameFile = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if dir := path.Dir(toClean); dir != "." {
		if err := v.fsRoot.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	// 非纯大小写变更的常规文件移动，优先通过内核级不覆盖的 Link + Remove 闭环防外部并发覆写。
	if !sameFile && fromInfo.Mode().IsRegular() {
		if err := v.fsRoot.Link(fromClean, toClean); err == nil {
			if rmErr := v.fsRoot.Remove(fromClean); rmErr != nil {
				_ = v.fsRoot.Remove(toClean)
				return rmErr
			}
			return nil
		} else if errors.Is(err, os.ErrExist) {
			return ErrExists
		} else if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
			return err
		}
		// 仅在底层文件系统不支持硬链（如 FAT32/exFAT）时退回 Rename。
	}
	return v.fsRoot.Rename(fromClean, toClean)
}

// isInsideDir 检查 toClean 的任意已有祖先目录（含通过库内软链解析的目录）是否与 fromDirInfo 为同一目录。
func (v *Vault) isInsideDir(fromDirInfo os.FileInfo, toClean string) bool {
	cur := path.Dir(toClean)
	for cur != "." && cur != "/" {
		if info, err := v.fsRoot.Stat(cur); err == nil && os.SameFile(fromDirInfo, info) {
			return true
		}
		next := path.Dir(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return false
}

// SaveAttachment 将粘贴的图片或附件独占落盘至指定资产目录（默认 assets），
// 采用时间戳加内容短哈希命名与 O_CREATE|O_EXCL 防止重名覆盖及非预期错误死循环。
func (v *Vault) SaveAttachment(assetsDir, ext string, data []byte, now time.Time) (string, error) {
	if strings.TrimSpace(assetsDir) == "" {
		assetsDir = "assets"
	}
	dirClean, err := CleanDocPath(assetsDir)
	if err != nil {
		return "", err
	}
	if _, err := v.resolveTargetRel(dirClean); err != nil {
		return "", err
	}
	ext = sanitizeExtension(ext)

	if err := v.fsRoot.MkdirAll(dirClean, 0o755); err != nil {
		return "", err
	}

	sum := sha256.Sum256(data)
	shortHash := hex.EncodeToString(sum[:])[:8]
	stamp := now.Format("20060102-150405")
	base := fmt.Sprintf("%s-%s", stamp, shortHash)

	for i := range maxAttachmentRetries {
		name := fmt.Sprintf("%s.%s", base, ext)
		if i > 0 {
			name = fmt.Sprintf("%s-%d.%s", base, i, ext)
		}
		docPath := path.Join(dirClean, name)
		f, err := v.fsRoot.OpenFile(docPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}

		writeErr := writeAndClose(f, data)
		if writeErr != nil {
			_ = v.fsRoot.Remove(docPath)
			return "", writeErr
		}
		return docPath, nil
	}
	return "", fmt.Errorf("%w: 附件重名次数超过上限", ErrExists)
}

func writeAndClose(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func sanitizeExtension(raw string) string {
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if len(ext) == 0 || len(ext) > 16 {
		return "bin"
	}
	for i := range len(ext) {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return "bin"
		}
	}
	return ext
}
