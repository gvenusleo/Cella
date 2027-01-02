package markdown

import (
	"slices"

	"cella/internal/core/text"
)

// ImageObjectRune 作为行内图片在可见文本流中的占位符（U+FFFC，供 MyGo ObjectWidth/ObjectHeight 预留空间）。
const ImageObjectRune = "\uFFFC"

// maxNesting 限制引用、列表与折叠块的最大嵌套层数，避免恶意构造文本引发栈溢出。
const maxNesting = 100

// BlockKind 区分文档模型中的顶层与容器子块类型。
type BlockKind uint8

const (
	BlockParagraph BlockKind = iota
	BlockHeading
	BlockCode
	BlockMath
	BlockHTML
	BlockQuote
	BlockList
	BlockTable
	BlockRule
	BlockFootnote
	BlockFrontmatter
	BlockBlankLine
	BlockLinkDef
	BlockDetails
)

// AlertKind 区分 GitHub Alert 提示块语义类型。
type AlertKind uint8

const (
	AlertNone AlertKind = iota
	AlertNote
	AlertTip
	AlertImportant
	AlertWarning
	AlertCaution
)

// Title 返回 GitHub Alert 的英文默认标题。
func (a AlertKind) Title() string {
	switch a {
	case AlertNote:
		return "Note"
	case AlertTip:
		return "Tip"
	case AlertImportant:
		return "Important"
	case AlertWarning:
		return "Warning"
	case AlertCaution:
		return "Caution"
	default:
		return ""
	}
}

// Align 区分 GFM 表格列对齐方式。
type Align uint8

const (
	AlignNone Align = iota
	AlignLeft
	AlignCenter
	AlignRight
)

// InlineStyle 为行内文本片段的样式位掩码。
type InlineStyle uint32

const (
	StyleStrong InlineStyle = 1 << iota
	StyleEmphasis
	StyleStrike
	StyleCode
	StyleLink
	StyleWikiLink
	StyleImage
	StyleEmbed
	StyleMath
	StyleHTML
	StyleFootnoteRef
	StyleSyntax
	StylePreedit
	StyleKbd
	StyleMark
	StyleSup
	StyleSub
)

// Anchor 建立渲染可见文字字节偏移与块内原文字节偏移之间的紧凑对照。
// Len > 0 表示从 Text 起的 Len 个字节与 Source 起逐字节相同；
// Len == 0 表示由原文生成的映射点（如软换行空格、实体解码、脚注角标、图片 U+FFFC 或 IME 组字）。
type Anchor struct {
	Text   uint32
	Source uint32
	Len    uint32
}

// SourceMap 是按 Text 与 Source 均单调不减排列的紧凑锚点列表。
type SourceMap []Anchor

// Push 追加一段映射，自动合并与前一条首尾相接的逐字节一致区段。
func (m *SourceMap) Push(textOff, srcOff, length uint32) {
	if length > 0 && len(*m) > 0 {
		last := &(*m)[len(*m)-1]
		if last.Len > 0 && last.Text+last.Len == textOff && last.Source+last.Len == srcOff {
			last.Len += length
			return
		}
	}
	*m = append(*m, Anchor{Text: textOff, Source: srcOff, Len: length})
}

// SourceAt 将渲染可见文本中的 UTF-8 字节偏移映射为块内相对原文字节偏移。
func (m SourceMap) SourceAt(textOff int) int {
	if len(m) == 0 {
		return 0
	}
	if textOff <= 0 {
		return int(m[0].Source)
	}
	// 找到最后一个 a.Text <= textOff 的锚点。
	idx, ok := slices.BinarySearchFunc(m, uint32(textOff), func(a Anchor, target uint32) int {
		if a.Text < target {
			return -1
		}
		if a.Text > target {
			return 1
		}
		return 0
	})
	if ok {
		// 若同一 Text 位置存在多个 Len==0 锚点，取最后一个（更靠近后续真实文本）。
		for idx+1 < len(m) && m[idx+1].Text == uint32(textOff) {
			idx++
		}
	} else {
		if idx == 0 {
			return int(m[0].Source)
		}
		idx--
	}
	a := m[idx]
	delta := min(max(0, textOff-int(a.Text)), int(a.Len))
	return int(a.Source) + delta
}

// SourceEndAt 将非空可见片段的右边界 textEnd 映射为紧贴该片段末尾的块内原文字节偏移，
// 避免在语法间隙前跳到下一个锚点的起始位置。
func (m SourceMap) SourceEndAt(textEnd int) int {
	if len(m) == 0 || textEnd <= 0 {
		return 0
	}
	idx, _ := slices.BinarySearchFunc(m, uint32(textEnd), func(a Anchor, target uint32) int {
		if a.Text < target {
			return -1
		}
		return 1
	})
	if idx == 0 {
		return int(m[0].Source)
	}
	a := m[idx-1]
	delta := min(max(0, textEnd-int(a.Text)), int(a.Len))
	return int(a.Source) + delta
}

// TextAt 将块内相对原文字节偏移映射为渲染可见文本中的 UTF-8 字节偏移（钳制在 [0, textLen]）。
func (m SourceMap) TextAt(srcOff, textLen int) int {
	if len(m) == 0 || textLen <= 0 {
		return 0
	}
	if srcOff <= int(m[0].Source) {
		return min(int(m[0].Text), textLen)
	}
	for i := range m {
		a := m[i]
		s0 := int(a.Source)
		s1 := s0 + int(a.Len)
		if a.Len > 0 {
			if srcOff < s0 {
				// 落在前一个锚点与本锚点之间的隐藏语法间隙中。
				return min(int(a.Text), textLen)
			}
			if srcOff <= s1 {
				return min(int(a.Text)+(srcOff-s0), textLen)
			}
		} else {
			if srcOff < s0 {
				return min(int(a.Text), textLen)
			}
			if srcOff == s0 {
				// 优先向后检查是否有紧随其后的相同 Source 锚点（如组字或图片后的文本）。
				if i+1 < len(m) && int(m[i+1].Source) == srcOff {
					continue
				}
				return min(int(a.Text), textLen)
			}
		}
	}
	last := m[len(m)-1]
	return min(int(last.Text+last.Len), textLen)
}

// Run 描述 Inline.Text[Start:End] 上的一段样式化文本或内联对象。
type Run struct {
	Start   int
	End     int
	Style   InlineStyle
	Dest    string // 链接 URL 或图片路径
	Title   string // 链接/图片标题
	Target  string // Wiki 双链或嵌入的目标笔记/资源名
	Anchor  string // Wiki 双链锚点（#标题）
	Box     uint32 // 非零值标识独立行内代码 / <kbd> 圆角组
	Object  bool   // true 表示 U+FFFC 行内图片占位
	AltText string // 图片替代文字
}

// SyntaxSpan 记录某行内语法元素在块内相对原文中的完整起止范围，供光标局部 Reveal 判定触碰。
type SyntaxSpan struct {
	Start   int
	End     int
	Style   InlineStyle
	Image   bool   // 图片触碰时保留下方图片渲染
	Own     bool   // 脚注引用等生成型元素，触碰时用原文替代生成徽标
	Dest    string // 关联的目标地址（图片/链接）
	AltText string
}

// Inline 是单个段落、标题或单元格解析后的可见文本流与双向源码映射。
type Inline struct {
	Text         string
	Runs         []Run
	Map          SourceMap
	SourceOffset int          // 第一个原文锚点相对块起点的偏移
	Elements     []SyntaxSpan // 所有含语法记号的行内元素范围（相对块起点）
}

// LineSpan 记录代码块、公式块、HTML 块或 Frontmatter 中单行在原文中的字节范围。
type LineSpan struct {
	Start      int  // 行首字节偏移（含缩进）
	End        int  // 行尾字节偏移（不含 \n）
	LineEnd    int  // 含行尾 \n 的结束偏移
	IsFence    bool // 是否为围栏首行或闭合行
	ContentOff int  // 剥离缩进后的内容起始偏移
}

// ListItem 描述有序、无序或任务列表中的单个条目。
type ListItem struct {
	Start      int
	End        int
	Task       *bool // nil 表示普通列表项，非 nil 表示任务项勾选态
	TaskSource int   // `[` 在原文中的绝对字节偏移
	Bare       bool  // 尚未输入正文字符的裸列表项
	Blocks     []Block
}

// TableRow 描述 GFM 表格中的一行。
type TableRow struct {
	Start      int
	End        int
	Header     bool
	Cells      []Inline
	CellRanges [][2]int // 与 Cells 一一对应的单元格绝对字节范围 [cStart, cEnd)
}

// FrontmatterProp 表示文档顶部 YAML Frontmatter 中提取出的单条属性（标量或单层列表）。
type FrontmatterProp struct {
	Key       string
	Value     string   // IsList 为 false 时的标量文本
	Items     []string // IsList 为 true 时的列表项（行内 `[a, b]` 或多行 `- item`）
	IsList    bool
	LineStart int // 该属性行在原文中的起始绝对字节偏移（点击属性行展开 YAML 时光标直接落至对应行）
	LineEnd   int // 该属性行在原文中的结束绝对字节偏移
}

// Block 是不可变文档快照中的结构块节点。
type Block struct {
	Kind  BlockKind
	Start int // 完整源码行起始绝对字节偏移
	End   int // 完整源码结束绝对字节偏移（不含块尾多余空行）
	Line  int // 0-based 起始行号

	// 标题
	Level int // 1..6

	// 段落 / 标题 / 空行 / 引用定义
	Inline Inline

	// 代码块 / 公式块 / HTML 块 / Frontmatter
	Lang            string
	Fenced          bool
	CodeText        string
	CodeLines       []LineSpan
	FrontmatterBody string
	FrontProps      []FrontmatterProp // 简单标量与单层列表 Frontmatter 属性（无重框纵向属性区）

	// 引用 / GitHub Alert / 脚注 / 折叠块
	Alert    AlertKind
	Label    string
	Summary  string
	Open     bool
	Children []Block

	// 列表
	Ordered     bool
	StartNumber int
	Tight       bool
	Items       []ListItem

	// 表格
	Aligns []Align
	Rows   []TableRow
}

// LeafKind 标识叶子块在 Reveal 与编辑交互中的语义类别。
type LeafKind uint8

const (
	LeafProse LeafKind = iota
	LeafTable
	LeafCode
	LeafMath
	LeafHTML
	LeafRule
	LeafFrontmatter
	LeafBlankLine
	LeafLinkDef
)

// LeafRange 按起点升序且互不重叠地覆盖文档中的每个可编辑叶子块。
type LeafRange struct {
	Start        int      // 叶子块在全文中的起始字节偏移（行首）
	End          int      // 叶子块在全文中的结束字节偏移
	ContentStart int      // 剥离列表/引用首行前缀后的内容起点（便于 ←/→ 跳过隐藏前缀）
	Kind         LeafKind // 叶子块类型
	BlockIndex   int      // 所属顶层 Block 下标
	HeadingLevel int      // 若为标题，记录 1..6
	Bare         bool     // 是否为空项或裸标记
}

// Document 是供视图层与编辑层只读消费的不可变 Markdown 文档快照。
type Document struct {
	Revision    uint64
	Len         int
	Blocks      []Block
	BlockHashes []uint64
	Ranges      []text.ByteRange
	Lines       []int
	Leaves      []LeafRange
	LinkDefs    string
}

// Drift 记录自 Document.Revision 以来在后台解析尚未返回前已提交的事务序列，
// 用于把旧快照的 Ranges/Leaves 安全映射到当前 Buffer 坐标并对齐到 UTF-8 字符边界。
type Drift struct {
	BaseRevision uint64
	Txs          []text.Transaction
}

// Reset 清空漂移队列并绑定到新文档版本。
func (d *Drift) Reset(rev uint64) {
	d.BaseRevision = rev
	d.Txs = d.Txs[:0]
}

// Push 记录一次在当前基准文档之后提交的事务。
func (d *Drift) Push(tx text.Transaction) {
	if len(tx.Changes) == 0 {
		return
	}
	d.Txs = append(d.Txs, tx)
}

// Empty 报告当前是否存在尚未被解析吸收的偏移漂移。
func (d *Drift) Empty() bool {
	return d == nil || len(d.Txs) == 0
}

// MapPos 将旧快照中的字节偏移映射到当前缓冲坐标并钳制到合法 UTF-8 字符边界。
func (d *Drift) MapPos(pos int, biasRight bool, buf *text.Buffer) int {
	cur := pos
	if d != nil {
		for _, tx := range d.Txs {
			cur = tx.MapOffset(cur, biasRight)
		}
	}
	if buf != nil {
		cur = clampInt(cur, 0, buf.Len())
		cur = buf.SnapToRuneBoundary(cur, false)
	}
	return max(0, cur)
}

// MapRange 将旧快照中的字节区间映射到当前缓冲坐标并钳制到合法 UTF-8 边界。
func (d *Drift) MapRange(r text.ByteRange, buf *text.Buffer) text.ByteRange {
	s := d.MapPos(r.Start, false, buf)
	e := d.MapPos(r.End, true, buf)
	if e < s {
		e = s
	}
	return text.ByteRange{Start: s, End: e}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
