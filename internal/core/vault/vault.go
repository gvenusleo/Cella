// Package vault 负责单个本地知识库目录的路径安全校验、目录扫描、
// 跨平台原子保存、外部修改冲突检测与附件落盘，零 GUI 依赖。
package vault

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	// MetaDirName 是 Vault 内存放 Cella 配置与派生缓存的隐藏目录名。
	MetaDirName = ".cella"
	// MaxTextSize 是文本编辑器安全打开与保存的文件大小上限（10 MiB）。
	MaxTextSize = 10 << 20
	// MaxBinarySize 是本地图片与附件安全读取和粘贴落盘的大小上限（32 MiB）。
	MaxBinarySize = 32 << 20

	maxSymlinkHops = 32
)

const defaultMetaGitignore = `# Cella 自动生成：默认忽略本机运行态与可重建缓存，保留 config.json 与 annotations/
state.json
index.bin
cache/
`

var (
	// ErrInvalidPath 表示相对路径非法、包含保留名或企图逃出 Vault 根目录。
	ErrInvalidPath = errors.New("vault: 非法路径或超出知识库范围")
	// ErrSymlinkEscape 表示路径经过了指向 Vault 外部、悬空或非法的符号链接/目录联接点。
	ErrSymlinkEscape = errors.New("vault: 符号链接指向知识库外部或不可安全跟随")
	// ErrVaultMoved 表示已打开的 Vault 根目录在外部被移动、删除或替换为其他目录。
	ErrVaultMoved = errors.New("vault: 知识库根目录已被外部移动或替换")
	// ErrConflict 表示磁盘文件在读取或上次保存后已被外部修改。
	ErrConflict = errors.New("vault: 磁盘文件已被外部修改")
	// ErrDeleted 表示目标文件在保存前已被外部删除。
	ErrDeleted = errors.New("vault: 目标文件已被外部删除")
	// ErrExists 表示目标路径已存在同名条目。
	ErrExists = errors.New("vault: 目标路径已存在")
	// ErrTooLarge 表示文本文件超过安全大小上限。
	ErrTooLarge = errors.New("vault: 文本文件超过大小上限")
	// ErrBinary 表示文件包含 NUL 字节或不是合法 UTF-8 文本。
	ErrBinary = errors.New("vault: 非合法 UTF-8 文本文件")
)

// Vault 表示一个已打开的本地知识库文件夹，内部通过 *os.Root 统一约束扫描、元文件与全部文档读写。
type Vault struct {
	root     string      // 经 EvalSymlinks 规范化后的绝对路径
	rootInfo os.FileInfo // 打开时的根目录身份，用于检测外部移走/替换
	fsRoot   *os.Root    // 内核级目录边界句柄，防止 TOCTOU、联接点越界与根目录脑裂
	moveMu   sync.Mutex  // 串行化进程内移动操作，防止并发覆盖
}

// Open 打开已存在的目录作为 Vault，并规范化其真实根路径。
func Open(dir string) (*Vault, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, ErrInvalidPath
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: 不是目录", ErrInvalidPath)
	}
	cleanedRoot := filepath.Clean(realRoot)
	fsRoot, err := os.OpenRoot(cleanedRoot)
	if err != nil {
		return nil, err
	}
	rootInfo, err := fsRoot.Stat(".")
	if err != nil {
		_ = fsRoot.Close()
		return nil, err
	}
	return &Vault{
		root:     cleanedRoot,
		rootInfo: rootInfo,
		fsRoot:   fsRoot,
	}, nil
}

// Close 释放底层 *os.Root 句柄。
func (v *Vault) Close() error {
	if v == nil || v.fsRoot == nil {
		return nil
	}
	return v.fsRoot.Close()
}

// Root 返回规范化后的 Vault 根目录绝对路径。
func (v *Vault) Root() string {
	return v.root
}

// ValidateRoot 检查当前路径 v.root 是否仍指向打开时的同一底层目录，
// 若根目录已被外部移动、删除或替换则返回 ErrVaultMoved。
func (v *Vault) ValidateRoot() error {
	curInfo, err := os.Stat(v.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrVaultMoved
		}
		return err
	}
	if !os.SameFile(v.rootInfo, curInfo) {
		return ErrVaultMoved
	}
	return nil
}

// MetaDir 返回 Vault 内的 .cella 绝对路径。
func (v *Vault) MetaDir() string {
	return filepath.Join(v.root, MetaDirName)
}

// EnsureMetaDir 在 Vault 边界内校验并创建 .cella 目录（拒绝软链或联接点），
// 并在缺少 .gitignore 时原子写入默认忽略规则（不覆盖用户修改）。
func (v *Vault) EnsureMetaDir() error {
	if err := v.checkMetaDir(true); err != nil {
		return err
	}
	giRel := path.Join(MetaDirName, ".gitignore")
	if _, err := v.fsRoot.Lstat(giRel); errors.Is(err, os.ErrNotExist) {
		return v.writeAtomicInRoot(giRel, []byte(defaultMetaGitignore), 0o644)
	} else if err != nil {
		return err
	}
	return nil
}

// ReadMetaFile 经由 *os.Root 句柄安全读取 .cella/<name>（不跟随软链，带体积上限保护），
// 保证即使 Vault 根目录在外部被移动，配置读写仍与文档读写保持一致。
func (v *Vault) ReadMetaFile(name string, maxBytes int64) ([]byte, error) {
	if !isSafeMetaFileName(name) {
		return nil, ErrInvalidPath
	}
	if err := v.checkMetaDir(false); err != nil {
		return nil, err
	}
	rel := path.Join(MetaDirName, name)
	fi, err := v.fsRoot.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !fi.Mode().IsRegular() {
		return nil, ErrInvalidPath
	}
	f, err := v.fsRoot.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrInvalidPath
	}
	return readLimitedFrom(f, maxBytes)
}

// WriteMetaFile 经由 *os.Root 句柄安全原子写入 .cella/<name>（拒绝软链目标）。
func (v *Vault) WriteMetaFile(name string, data []byte) error {
	if !isSafeMetaFileName(name) {
		return ErrInvalidPath
	}
	if err := v.EnsureMetaDir(); err != nil {
		return err
	}
	rel := path.Join(MetaDirName, name)
	if fi, err := v.fsRoot.Lstat(rel); err == nil {
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || fi.IsDir() {
			return ErrInvalidPath
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return v.writeAtomicInRoot(rel, data, 0o644)
}

// RemoveMetaFile 经由 *os.Root 句柄安全删除 .cella/<name>（如清理损坏的派生索引快照），
// 拒绝删除目录或符号链接，文件不存在时幂等返回 nil。
func (v *Vault) RemoveMetaFile(name string) error {
	if !isSafeMetaFileName(name) {
		return ErrInvalidPath
	}
	if err := v.checkMetaDir(false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	rel := path.Join(MetaDirName, name)
	fi, err := v.fsRoot.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || fi.IsDir() {
		return ErrInvalidPath
	}
	if err := v.fsRoot.Remove(rel); errors.Is(err, os.ErrNotExist) {
		return nil
	} else {
		return err
	}
}

func (v *Vault) checkMetaDir(create bool) error {
	fi, err := v.fsRoot.Lstat(MetaDirName)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !create {
			return os.ErrNotExist
		}
		return v.fsRoot.Mkdir(MetaDirName, 0o755)
	case err != nil:
		return err
	default:
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return ErrSymlinkEscape
		}
		if !fi.IsDir() {
			return fmt.Errorf("%w: %s 不是目录", ErrInvalidPath, MetaDirName)
		}
		return nil
	}
}

func isSafeMetaFileName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00:")
}

// CleanDocPath 将文档相对路径规范化为以 '/' 分隔的相对路径，
// 拒绝绝对路径、逃逸路径、Windows 盘符/ADS/保留设备名、尾随点或空格以及 .cella/.git 保留目录。
func CleanDocPath(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, '\x00') {
		return "", ErrInvalidPath
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if strings.HasPrefix(p, "/") {
		return "", ErrInvalidPath
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", ErrInvalidPath
	}
	if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", ErrInvalidPath
	}

	for seg := range strings.SplitSeq(cleaned, "/") {
		if !isSafePathSegment(seg) {
			return "", ErrInvalidPath
		}
	}
	return cleaned, nil
}

func isSafePathSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	for i := range len(seg) {
		ch := seg[i]
		if ch < 0x20 || ch == 0x7f || ch == ':' {
			return false
		}
	}
	last := seg[len(seg)-1]
	if last == '.' || last == ' ' {
		return false
	}

	lower := strings.ToLower(seg)
	if lower == MetaDirName || lower == ".git" {
		return false
	}

	base := lower
	if before, _, ok := strings.Cut(lower, "."); ok {
		base = before
	}
	switch base {
	case "con", "prn", "aux", "nul",
		"com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9",
		"lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
		return false
	}
	return true
}

// Resolve 将规范化相对路径解析为 Vault 内安全的绝对路径，拒绝逃出根目录的软链与联接点。
func (v *Vault) Resolve(docPath string) (string, error) {
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return "", err
	}
	if _, err := v.resolveTargetRel(cleaned); err != nil {
		return "", err
	}
	return filepath.Join(v.root, filepath.FromSlash(cleaned)), nil
}

// IsReadOnly 检查 Vault 内已有常规文件是否处于只读权限（Unix 无写权限位或 Windows 只读属性）。
// 路径无效、不存在或为目录时返回 false，避免误判。
func (v *Vault) IsReadOnly(docPath string) bool {
	if v == nil || v.fsRoot == nil {
		return false
	}
	cleaned, err := CleanDocPath(docPath)
	if err != nil {
		return false
	}
	targetRel, err := v.resolveTargetRel(cleaned)
	if err != nil {
		return false
	}
	info, err := v.fsRoot.Stat(targetRel)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o222 == 0
}

type pathToken struct {
	name     string
	fromLink bool // 标识该段来自软链 Readlink 展开，用于区分悬空软链与目录软链下的正常新建文件
}

// resolveTargetRel 完全经由 *os.Root 句柄按 POSIX 逐段语义解析路径：
// 不提前 path.Clean（避免 d/../x 误折叠），在已解析前缀上处理 ".."，
// 并在目标已存在时通过内核 os.SameFile 交叉校核，确保写盘目标与系统解析完全一致。
func (v *Vault) resolveTargetRel(cleaned string) (string, error) {
	rawParts := strings.Split(cleaned, "/")
	queue := make([]pathToken, len(rawParts))
	for i, p := range rawParts {
		queue[i] = pathToken{name: p}
	}

	curRel := ""
	hops := 0

	for len(queue) > 0 {
		tok := queue[0]
		queue = queue[1:]

		switch tok.name {
		case "", ".":
			continue
		case "..":
			if curRel == "" {
				return "", ErrSymlinkEscape
			}
			curRel = path.Dir(curRel)
			if curRel == "." {
				curRel = ""
			}
			continue
		}

		if !isSafePathSegment(tok.name) {
			if tok.fromLink {
				return "", ErrSymlinkEscape
			}
			return "", ErrInvalidPath
		}

		nextRel := tok.name
		if curRel != "" {
			nextRel = path.Join(curRel, tok.name)
		}

		fi, err := v.fsRoot.Lstat(nextRel)
		if errors.Is(err, os.ErrNotExist) {
			if tok.fromLink {
				// 软链目标本身不存在（悬空软链）不可安全跟随。
				return "", ErrSymlinkEscape
			}
			// 合法目录（含合法目录软链）下尚未创建的新文件路径段。
			rem := nextRel
			for _, rest := range queue {
				if rest.fromLink || !isSafePathSegment(rest.name) {
					return "", ErrSymlinkEscape
				}
				rem = path.Join(rem, rest.name)
			}
			return CleanDocPath(rem)
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeIrregular != 0 {
			return "", ErrSymlinkEscape
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return "", ErrSymlinkEscape
			}
			linkTarget, err := v.fsRoot.Readlink(nextRel)
			if err != nil {
				return "", fmt.Errorf("%w: %v", ErrSymlinkEscape, err)
			}
			targetParts, err := splitSymlinkTarget(linkTarget)
			if err != nil {
				return "", err
			}
			// 相对软链基于其所在目录 curRel 展开，不提前 path.Clean，保持精确 POSIX 语义。
			expanded := make([]pathToken, 0, len(targetParts)+len(queue))
			for _, seg := range targetParts {
				expanded = append(expanded, pathToken{name: seg, fromLink: true})
			}
			expanded = append(expanded, queue...)
			queue = expanded
			continue
		}

		if len(queue) > 0 && !fi.IsDir() {
			// 中间路径段不是目录（如 file.md/../x.md），按操作系统语义拒绝继续穿越。
			return "", ErrInvalidPath
		}

		curRel = nextRel
	}

	if curRel == "" {
		return "", ErrInvalidPath
	}

	// 内核一致性交叉校核：确认 *os.Root 内核解析与 curRel 指向同一底层文件，且不忽略 ENOTDIR 等内核报错。
	if origInfo, err := v.fsRoot.Stat(cleaned); err == nil {
		targetInfo, tErr := v.fsRoot.Stat(curRel)
		if tErr != nil || !os.SameFile(origInfo, targetInfo) {
			return "", ErrSymlinkEscape
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", ErrInvalidPath
	}
	return curRel, nil
}

func splitSymlinkTarget(target string) ([]string, error) {
	if target == "" || strings.ContainsRune(target, '\x00') || strings.ContainsRune(target, ':') {
		return nil, ErrSymlinkEscape
	}
	if filepath.IsAbs(target) || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\") {
		return nil, ErrSymlinkEscape
	}
	if runtime.GOOS == "windows" {
		target = strings.ReplaceAll(target, "\\", "/")
	} else if strings.ContainsRune(target, '\\') {
		// 非 Windows 平台反斜杠是合法文件名字符，不可转成 '/' 避免软链别名写错文件。
		return nil, ErrSymlinkEscape
	}
	return strings.Split(target, "/"), nil
}
