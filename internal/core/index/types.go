// Package index 实现纯 Go（零 GUI、零具体文档语法依赖）的双层派生索引、
// 中英文增量全文倒排检索、模糊快速打开、双链解析消歧与紧凑二进制快照持久化。
package index

import "cella/internal/core/ext"

// FileEntry 记录 Vault 中单个文件在磁盘上的基础元数据（涵盖笔记与图片/附件等所有文件）。
type FileEntry struct {
	Path            string
	Size            int64
	ModTimeUnixNano int64
	SHA256          [32]byte
}

// DocMeta 是合并视图（会话覆盖优先于磁盘基准）下对外暴露的只读文档摘要。
type DocMeta struct {
	Path            string
	Title           string
	Aliases         []string
	Size            int64
	ModTimeUnixNano int64
	SHA256          [32]byte
	Headings        []ext.ExtractedHeading
	Links           []ext.ExtractedLink
	Properties      map[string]any
	PlainSegments   []ext.PlainSegment
	CJKChars        int
	LatinWords      int
	TotalChars      int
	FromOverlay     bool
}

// Backlink 表示指向某目标文档的一条反向链接记录及其上下文摘录。
type Backlink struct {
	SourcePath  string
	SourceTitle string
	Line        int
	Context     string
	Start       int
	End         int
	Target      string
	Anchor      string
	Embed       bool
	Wiki        bool
}

// QuickOpenHit 表示 ⌘P 快速打开或 [[ 双链补全的候选命中项。
type QuickOpenHit struct {
	Path         string
	Title        string
	MatchedAlias string
	Score        int
	MatchedIn    string   // "name" | "title" | "alias" | "path"
	MatchBytes   [][2]int // 命中字段中的 UTF-8 字节高亮区间
}

// SearchHit 表示 ⇧⌘F 全局全文检索的单条命中结果。
type SearchHit struct {
	Path        string
	Title       string
	BlockStart  int
	Snippet     string
	MatchedTerm string // 实际在最佳摘要段命中的查询词，供跳转后精准定位
	MatchStart  int    // Snippet 中首个命中词的起始字节偏移
	MatchEnd    int    // Snippet 中首个命中词的结束字节偏移
	Score       int
}

// ResolveResult 描述单条链接在当前索引合并视图下的目标解析状态。
type ResolveResult struct {
	TargetPath     string // 解析到的 Vault 规范化相对路径（未解析或外链时为空）
	Anchor         string // 目标片段锚点（不含 #）
	Exists         bool   // 指向的 Vault 内部文件是否存在
	SameDoc        bool   // 是否为当前文档内锚点（[[#标题]] 或 #标题）
	IsExternal     bool   // 是否为 http(s)/mailto 等外部链接
	UnresolvedWiki bool   // true 表示未解析的 Wiki 笔记双链（允许 ⌘+单击新建）
	BrokenLocal    bool   // true 表示指向不存在本地文件的普通链接或嵌入
}
