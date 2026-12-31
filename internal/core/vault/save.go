package vault

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"time"
	"unicode/utf8"
)

// FileStamp 记录文档读取或上次成功保存时的磁盘基准，用于检测外部修改冲突。
type FileStamp struct {
	ModTime time.Time
	Size    int64
	SHA256  [32]byte
}

func validateTextBytes(data []byte) error {
	if int64(len(data)) > MaxTextSize {
		return ErrTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return ErrBinary
	}
	return nil
}

// ReadText 通过 *os.Root 安全读取 Vault 中的 UTF-8 常规文本文件并返回磁盘基准。
func (v *Vault) ReadText(docPath string) (string, FileStamp, error) {
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return "", FileStamp{}, err
	}
	targetRel, err := v.resolveTargetRel(cleaned)
	if err != nil {
		return "", FileStamp{}, err
	}

	// 打开前先检查是否为常规文件，防止命名管道（FIFO）在 Open 时阻塞。
	preInfo, err := v.fsRoot.Stat(targetRel)
	if err != nil {
		return "", FileStamp{}, err
	}
	if !preInfo.Mode().IsRegular() {
		return "", FileStamp{}, ErrInvalidPath
	}
	if preInfo.Size() > MaxTextSize {
		return "", FileStamp{}, ErrTooLarge
	}

	f, err := v.fsRoot.Open(targetRel)
	if err != nil {
		return "", FileStamp{}, err
	}
	defer f.Close()

	// 在已打开句柄上取 Stat，确保 ModTime 与读取到的内容来自同一底层文件。
	info, err := f.Stat()
	if err != nil {
		return "", FileStamp{}, err
	}
	if !info.Mode().IsRegular() {
		return "", FileStamp{}, ErrInvalidPath
	}
	if info.Size() > MaxTextSize {
		return "", FileStamp{}, ErrTooLarge
	}

	data, err := readLimitedFrom(f, MaxTextSize)
	if err != nil {
		return "", FileStamp{}, err
	}
	if err := validateTextBytes(data); err != nil {
		return "", FileStamp{}, err
	}

	stamp := FileStamp{
		ModTime: info.ModTime(),
		Size:    int64(len(data)),
		SHA256:  sha256.Sum256(data),
	}
	return string(data), stamp, nil
}

// SaveText 原子保存文本快照。若 expected 非 nil，写入前先核对磁盘内容哈希，
// 发现原文件被外部修改或删除时中止写入并返回 ErrConflict 或 ErrDeleted；
// 目标为库内合法软链时自动更新指向目标而不破坏软链本体；目标只读时拒绝覆写。
func (v *Vault) SaveText(docPath string, data []byte, expected *FileStamp) (FileStamp, error) {
	if err := validateTextBytes(data); err != nil {
		return FileStamp{}, err
	}
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return FileStamp{}, err
	}
	targetRel, err := v.resolveTargetRel(cleaned)
	if err != nil {
		return FileStamp{}, err
	}

	perm := os.FileMode(0o644)
	info, statErr := v.fsRoot.Stat(targetRel)
	switch {
	case statErr == nil:
		if !info.Mode().IsRegular() {
			return FileStamp{}, ErrInvalidPath
		}
		if info.Mode().Perm()&0o200 == 0 {
			// 拒绝覆盖只读文件，避免 Unix rename 静默突破只读位或 Windows 失败泄漏临时文件。
			return FileStamp{}, os.ErrPermission
		}
		perm = info.Mode().Perm()
		if expected != nil {
			f, err := v.fsRoot.Open(targetRel)
			if err != nil {
				return FileStamp{}, err
			}
			cur, readErr := readLimitedFrom(f, MaxTextSize)
			_ = f.Close()
			if readErr != nil {
				if errors.Is(readErr, ErrTooLarge) {
					return FileStamp{}, ErrConflict
				}
				return FileStamp{}, readErr
			}
			if sha256.Sum256(cur) != expected.SHA256 {
				return FileStamp{}, ErrConflict
			}
		}
	case errors.Is(statErr, os.ErrNotExist):
		if expected != nil {
			return FileStamp{}, ErrDeleted
		}
	default:
		return FileStamp{}, statErr
	}

	if err := v.writeAtomicInRoot(targetRel, data, perm); err != nil {
		return FileStamp{}, err
	}

	after, err := v.fsRoot.Stat(targetRel)
	if err != nil {
		return FileStamp{}, err
	}
	return FileStamp{
		ModTime: after.ModTime(),
		Size:    int64(len(data)),
		SHA256:  sha256.Sum256(data),
	}, nil
}

// writeAtomicInRoot 在 *os.Root 边界内写入同目录临时文件、落盘同步并原子替换目标文件。
func (v *Vault) writeAtomicInRoot(relPath string, data []byte, perm os.FileMode) error {
	dir := path.Dir(relPath)
	if dir != "." {
		if err := v.fsRoot.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	tmpRel, tmpFile, err := v.createTempInRoot(dir)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = v.fsRoot.Chmod(tmpRel, 0o600)
			_ = v.fsRoot.Remove(tmpRel)
		}
	}()

	if err := writeAndClose(tmpFile, data); err != nil {
		return err
	}
	if perm != 0 {
		if err := v.fsRoot.Chmod(tmpRel, perm&0o777); err != nil {
			return err
		}
	}

	if err := v.fsRoot.Rename(tmpRel, relPath); err != nil {
		return err
	}
	cleanup = false

	// Unix 平台同步父目录元数据确保重命名落盘。
	if runtime.GOOS != "windows" {
		if d, err := v.fsRoot.Open(dir); err == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	return nil
}

func (v *Vault) createTempInRoot(dir string) (string, *os.File, error) {
	var rnd [8]byte
	for range 32 {
		if _, err := rand.Read(rnd[:]); err != nil {
			return "", nil, err
		}
		name := ".cella-tmp-" + hex.EncodeToString(rnd[:])
		rel := name
		if dir != "." {
			rel = path.Join(dir, name)
		}
		f, err := v.fsRoot.OpenFile(rel, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		return rel, f, nil
	}
	return "", nil, errors.New("vault: 无法创建唯一临时文件")
}

// WriteAtomic 将数据写入同目录临时文件、同步落盘并经平台适配原子替换目标路径。
// 主要供系统级配置文件（如 vaults.json）写入使用；Vault 内部写入统一经 *os.Root 完成。
func WriteAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".cella-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Chmod(tmpPath, 0o600)
			_ = os.Remove(tmpPath)
		}
	}()

	if err := writeAndClose(tmp, data); err != nil {
		return err
	}
	if perm != 0 {
		if err := os.Chmod(tmpPath, perm&0o777); err != nil {
			return err
		}
	}

	if err := replaceFile(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func readLimitedFrom(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}
