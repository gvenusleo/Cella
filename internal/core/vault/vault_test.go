package vault_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"cella/internal/core/vault"
)

func openTestVault(t *testing.T) *vault.Vault {
	t.Helper()
	v, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = v.Close() })
	return v
}

func checkFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func TestVaultPathSecurityAndSymlinkEscape(t *testing.T) {
	v := openTestVault(t)
	root := v.Root()
	// 拦截越界、Windows 盘符绕过（./C:/...）、ADS 冒号、保留设备名与 .cella/.git 保留目录。
	for _, bad := range []string{
		"", ".", "..", "../secret.md", "/etc/passwd", "a/../../secret.md", "bad\x00.md",
		"./C:/Windows/win.ini", "note.md:ads", "notes/CON.md", "notes/a.md.", ".cella/config.json", ".git/hooks/pre-commit",
	} {
		if _, err := v.Resolve(bad); !errors.Is(err, vault.ErrInvalidPath) {
			t.Errorf("Resolve(%q) err = %v, want ErrInvalidPath", bad, err)
		}
	}

	if runtime.GOOS != "windows" {
		outsideFile := filepath.Join(t.TempDir(), "secret.md")
		if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, filepath.Join(root, "escape.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Resolve("escape.md"); !errors.Is(err, vault.ErrSymlinkEscape) {
			t.Fatalf("Resolve(escape.md) err = %v, want ErrSymlinkEscape", err)
		}

		// 验证指向 .cella 的库内软链不会被 Scan 暴露。
		if err := v.EnsureMetaDir(); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(".cella", filepath.Join(root, "meta-link")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "note.md"), []byte("# Hi"), 0o644); err != nil {
			t.Fatal(err)
		}
		// 含反斜杠的文件名在 Unix 下合法但与 CleanDocPath 冲突，Scan 必须忽略以防写错文件。
		if err := os.WriteFile(filepath.Join(root, `a\b.md`), []byte("backslash"), 0o644); err != nil {
			t.Fatal(err)
		}
		nodes, err := v.Scan(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(nodes) != 1 || nodes[0].Path != "note.md" {
			t.Fatalf("Scan() = %+v, want only note.md", nodes)
		}
	}
}

func TestSaveTextRejectsConflictReadOnlyAndDeletion(t *testing.T) {
	v := openTestVault(t)
	stamp, err := v.CreateFile("notes/a.md", []byte("hello world"))
	if err != nil {
		t.Fatal(err)
	}

	// 等长外部修改并恢复时间戳：内容哈希必须检出冲突。
	abs := filepath.Join(v.Root(), "notes/a.md")
	if err := os.WriteFile(abs, []byte("HELLO WORLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(abs, stamp.ModTime, stamp.ModTime); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveText("notes/a.md", []byte("my local edit"), &stamp); !errors.Is(err, vault.ErrConflict) {
		t.Fatalf("SaveText after equal-length external edit err = %v, want ErrConflict", err)
	}
	checkFile(t, abs, "HELLO WORLD")

	// 只读文件不可被 SaveText 静默覆写。
	if err := os.Chmod(abs, 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveText("notes/a.md", []byte("overwrite readonly"), nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("SaveText on read-only file err = %v, want ErrPermission", err)
	}
	checkFile(t, abs, "HELLO WORLD")
	if err := os.Chmod(abs, 0o644); err != nil {
		t.Fatal(err)
	}

	// 外部删除应返回 ErrDeleted。
	if err := os.Remove(abs); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveText("notes/a.md", []byte("my local edit"), &stamp); !errors.Is(err, vault.ErrDeleted) {
		t.Fatalf("SaveText after external delete err = %v, want ErrDeleted", err)
	}
	if _, err := os.Stat(abs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted file unexpectedly restored: %v", err)
	}
}

func TestSaveTextThroughSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("此用例依赖 POSIX 软链接语义")
	}
	v := openTestVault(t)
	root := v.Root()
	if _, err := v.CreateFile("real/target.md", []byte("v1")); err != nil {
		t.Fatal(err)
	}
	linkAbs := filepath.Join(root, "link.md")
	if err := os.Symlink("real/target.md", linkAbs); err != nil {
		t.Fatal(err)
	}
	_, linkStamp, err := v.ReadText("link.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveText("link.md", []byte("v2"), &linkStamp); err != nil {
		t.Fatalf("SaveText via intra-vault symlink failed: %v", err)
	}
	fi, err := os.Lstat(linkAbs)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("intra-vault symlink was destroyed on save: fi=%v err=%v", fi, err)
	}
	checkFile(t, filepath.Join(root, "real/target.md"), "v2")

	// POSIX 软链语义：d -> notes/sub 且 link2 -> d/../x.md 必须更新 notes/x.md，绝不误写根目录 x.md。
	if _, err := v.CreateFile("notes/sub/anchor.md", []byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.CreateFile("notes/x.md", []byte("notes-x")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.CreateFile("x.md", []byte("root-x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes/sub", filepath.Join(root, "d")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("d/../x.md", filepath.Join(root, "link2.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveText("link2.md", []byte("updated-notes-x"), nil); err != nil {
		t.Fatalf("SaveText(link2.md) failed: %v", err)
	}
	checkFile(t, filepath.Join(root, "notes/x.md"), "updated-notes-x")
	checkFile(t, filepath.Join(root, "x.md"), "root-x")

	// 合法目录软链下新建文件不应被误判为悬空软链。
	if _, err := v.CreateFile("d/new.md", []byte("created")); err != nil {
		t.Fatalf("CreateFile under valid dir symlink failed: %v", err)
	}
	checkFile(t, filepath.Join(root, "notes/sub/new.md"), "created")

	// 经由普通文件穿越（file.md/../x.md）的软链必须被拒绝，不得误写 x.md。
	if err := os.Symlink("x.md/../x.md", filepath.Join(root, "bad-notdir.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveText("bad-notdir.md", []byte("should-fail"), nil); !errors.Is(err, vault.ErrInvalidPath) {
		t.Fatalf("SaveText(bad-notdir.md) err = %v, want ErrInvalidPath", err)
	}
	checkFile(t, filepath.Join(root, "x.md"), "root-x")
}

func TestVaultMetaGitignore(t *testing.T) {
	v := openTestVault(t)
	if err := v.EnsureMetaDir(); err != nil {
		t.Fatal(err)
	}
	giBytes, err := os.ReadFile(filepath.Join(v.MetaDir(), ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(giBytes), "index.bin") || !strings.Contains(string(giBytes), "state.json") {
		t.Fatalf("unexpected .cella/.gitignore: %s", giBytes)
	}
}

func TestMoveAndCaseRename(t *testing.T) {
	v := openTestVault(t)
	if _, err := v.CreateFile("dir/note.md", []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := v.Move("dir", "dir/sub"); !errors.Is(err, vault.ErrInvalidPath) {
		t.Fatalf("moving dir into itself err = %v, want ErrInvalidPath", err)
	}
	// 纯大小写重命名必须在 macOS/Windows/Linux 上均成功。
	if err := v.Move("dir/note.md", "dir/Note.md"); err != nil {
		t.Fatalf("case-only Move failed: %v", err)
	}
	if err := v.Move("dir/Note.md", "archive/Note.md"); err != nil {
		t.Fatalf("Move across dirs failed: %v", err)
	}
	checkFile(t, filepath.Join(v.Root(), "archive/Note.md"), "hi")
}

func TestConcurrentMovePreservesBothFiles(t *testing.T) {
	v := openTestVault(t)
	// 用源文件名作为内容，便于核对移动后两份数据的去向。
	sources := [...]string{"a.md", "b.md"}
	for _, src := range sources {
		if _, err := v.CreateFile(src, []byte(src)); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	var errs [len(sources)]error
	for i, src := range sources {
		wg.Go(func() { errs[i] = v.Move(src, "target.md") })
	}
	wg.Wait()
	moved, kept := 0, 1
	if errs[0] != nil {
		moved, kept = 1, 0
	}
	if errs[moved] != nil || !errors.Is(errs[kept], vault.ErrExists) {
		t.Fatalf("expected one success and one ErrExists, got %v", errs)
	}
	checkFile(t, filepath.Join(v.Root(), "target.md"), sources[moved])
	checkFile(t, filepath.Join(v.Root(), sources[kept]), sources[kept])
}

func TestSaveAttachment(t *testing.T) {
	v := openTestVault(t)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	p1, err := v.SaveAttachment("", ".PNG", []byte("fake-png-1"), now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := v.SaveAttachment("", ".PNG", []byte("fake-png-1"), now)
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 || !strings.HasPrefix(p1, "assets/") || !strings.HasPrefix(p2, "assets/") {
		t.Fatalf("SaveAttachment returned duplicate or wrong dir: %q, %q", p1, p2)
	}
	checkFile(t, filepath.Join(v.Root(), p1), "fake-png-1")
	checkFile(t, filepath.Join(v.Root(), p2), "fake-png-1")

	// 资产路径位置被普通文件占用时必须立即返回错误，不可死循环。
	if _, err := v.CreateFile("occupied", []byte("file")); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveAttachment("occupied", "png", []byte("x"), now); err == nil {
		t.Fatal("expected SaveAttachment into regular file path to fail immediately")
	}

	// ReadBinary：正常读取、上限拒读、保留目录与逃逸软链拦截。
	got, err := v.ReadBinary(p1, 1024)
	if err != nil || string(got) != "fake-png-1" {
		t.Fatalf("ReadBinary(%q) = %q, %v", p1, got, err)
	}
	if _, err := v.ReadBinary(p1, 4); !errors.Is(err, vault.ErrTooLarge) {
		t.Fatalf("ReadBinary over maxBytes = %v, want ErrTooLarge", err)
	}
	if _, err := v.ReadBinary(".cella/config.json", 1024); !errors.Is(err, vault.ErrInvalidPath) {
		t.Fatalf("ReadBinary reserved path = %v, want ErrInvalidPath", err)
	}
	if _, err := v.ReadBinary("assets", 1024); err == nil {
		t.Fatal("expected ReadBinary on directory to fail")
	}
	for _, bad := range []string{"notes/a\x01b.md", "notes/a\x7fb.md", "notes/a\tb.md"} {
		if _, err := vault.CleanDocPath(bad); !errors.Is(err, vault.ErrInvalidPath) {
			t.Fatalf("CleanDocPath(%q) = %v, want ErrInvalidPath", bad, err)
		}
	}
}
