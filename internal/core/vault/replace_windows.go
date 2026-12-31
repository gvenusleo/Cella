//go:build windows

package vault

import "golang.org/x/sys/windows"

// replaceFile 在 Windows 上通过 golang.org/x/sys/windows.MoveFileEx
// 以 MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH 原子替换同卷目标文件。
func replaceFile(tmpPath, dstPath string) error {
	srcPtr, err := windows.UTF16PtrFromString(tmpPath)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dstPath)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(
		srcPtr,
		dstPtr,
		windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH,
	)
}
