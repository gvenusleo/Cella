//go:build !windows

package vault

import (
	"os"
	"path/filepath"
)

// replaceFile 在 Unix 平台通过原子 rename 替换目标并同步父目录元数据。
func replaceFile(tmpPath, dstPath string) error {
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(dstPath)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
