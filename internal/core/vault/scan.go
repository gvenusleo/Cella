package vault

import (
	"cmp"
	"context"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// Node 表示 Vault 文件树中的一个目录或文件条目。
type Node struct {
	Path     string // 相对 Vault 根的 '/' 分隔路径，保证 CleanDocPath(Path) == Path
	Name     string
	IsDir    bool
	Size     int64
	ModTime  time.Time
	Children []*Node
}

// Scan 经由 *os.Root 句柄递归扫描 Vault 目录，支持上下文取消；
// 忽略隐藏目录（含 .cella、.git）、无法由 CleanDocPath 无歧义表示的文件名（如含反斜杠）、
// 非常规节点（FIFO/设备/联接点）以及目录软链，保证与读写始终指向同一知识库目录。
func (v *Vault) Scan(ctx context.Context) ([]*Node, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return v.scanDir(ctx, "")
}

func (v *Vault) scanDir(ctx context.Context, relDir string) ([]*Node, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	openRel := "."
	if relDir != "" {
		openRel = relDir
	}
	dirFile, err := v.fsRoot.Open(openRel)
	if err != nil {
		return nil, err
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return nil, readErr
	}

	nodes := make([]*Node, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		// 跳过隐藏条目以及包含路径分隔符（含 Unix 下合法的反斜杠）的文件名，防止路径规范化别名写错文件。
		if strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\") {
			continue
		}

		childRel := name
		if relDir != "" {
			childRel = path.Join(relDir, name)
		}
		if cleaned, err := CleanDocPath(childRel); err != nil || cleaned != childRel {
			continue
		}

		mode := entry.Type()
		if mode&os.ModeIrregular != 0 {
			continue
		}

		var (
			isDir   bool
			size    int64
			modTime time.Time
		)

		switch {
		case mode&os.ModeSymlink != 0:
			targetRel, err := v.resolveTargetRel(childRel)
			if err != nil {
				continue
			}
			if hasHiddenSegment(targetRel) {
				continue
			}
			rinfo, err := v.fsRoot.Stat(targetRel)
			if err != nil || !rinfo.Mode().IsRegular() {
				// 跳过目录软链以防重复节点、遮蔽真实目录或软链 DAG 膨胀。
				continue
			}
			size = rinfo.Size()
			modTime = rinfo.ModTime()
		case mode.IsDir():
			info, err := entry.Info()
			if err != nil {
				continue
			}
			isDir = true
			modTime = info.ModTime()
		case mode.IsRegular():
			info, err := entry.Info()
			if err != nil {
				continue
			}
			size = info.Size()
			modTime = info.ModTime()
		default:
			continue
		}

		node := &Node{
			Path:    childRel,
			Name:    name,
			IsDir:   isDir,
			Size:    size,
			ModTime: modTime,
		}

		if isDir {
			children, err := v.scanDir(ctx, childRel)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			node.Children = children
		}

		nodes = append(nodes, node)
	}

	slices.SortFunc(nodes, func(a, b *Node) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return nodes, nil
}

func hasHiddenSegment(relSlash string) bool {
	for seg := range strings.SplitSeq(relSlash, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}
