//go:build unix

package vault_test

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadBinaryRejectsNamedPipeWithoutBlocking(t *testing.T) {
	v := openTestVault(t)
	fifoPath := filepath.Join(v.Root(), "pipe.bin")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo failed: %v", err)
	}
	if _, err := v.ReadBinary("pipe.bin", 1024); err == nil {
		t.Fatal("expected ReadBinary on POSIX FIFO to fail immediately before open")
	}
}
