// Package ext 定义内置扩展的纯 Go 领域注册契约与生命周期隔离机制，零 GUI 依赖。
// GUI 视图按 DocKind 等稳定标识符在 internal/ui.ViewRegistry 中单独绑定，避免跨层循环依赖。
package ext

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strings"
	"sync"

	"cella/internal/core/text"
)

var (
	// ErrInvalidManifest 表示扩展清单缺少必需字段（如 ID）。
	ErrInvalidManifest = errors.New("ext: 无效的扩展清单")
	// ErrDuplicateExtension 表示尝试注册重复 ID 的扩展。
	ErrDuplicateExtension = errors.New("ext: 扩展 ID 已存在")
	// ErrExtensionNotFound 表示未找到指定 ID 的扩展。
	ErrExtensionNotFound = errors.New("ext: 找不到指定扩展")
	// ErrCoreExtension 表示核心内置扩展不可被关闭。
	ErrCoreExtension = errors.New("ext: 核心扩展不可关闭")
	// ErrBusy 表示扩展正处于激活或停用切换中，拒绝并发或重入操作。
	ErrBusy = errors.New("ext: 扩展正在切换状态")
	// ErrSourceTooLarge 表示流式读取内容超出调用方声明的上限。
	ErrSourceTooLarge = errors.New("ext: 文档内容超过读取上限")
)

// DocKind 标识文档的领域形态，同时作为 ui.ViewRegistry 绑定原生视图的稳定键。
type DocKind string

// IsExternalURL 判断目标字符串是否属于允许外部浏览器/邮件客户端打开的安全外部协议。
// 严禁将 file://、ftp:// 或任意本地协议视作外部安全链接。
func IsExternalURL(dest string) bool {
	lower := strings.ToLower(strings.TrimSpace(dest))
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:")
}

// Manifest 描述内置扩展的元数据与默认启停策略。
type Manifest struct {
	ID             string
	Name           string
	Description    string
	DefaultEnabled bool
	Core           bool     // true 表示本体必需的核心扩展，运行期禁止关闭
	Extensions     []string // 声明处理的文件后缀，如 ".md"、".db.json"
}

// ContentSource 为会话打开与索引提取提供统一文档输入：
// 文本类文档可直接共享 *text.Buffer，小文件可传入 Bytes，大文件可通过 Open 按需流式读取。
type ContentSource struct {
	DocPath string
	Buffer  *text.Buffer
	Bytes   []byte
	Open    func() (io.ReadCloser, error)
}

// ReadBytes 读取文档字节（limit > 0 时强制上限保护）。
func (s ContentSource) ReadBytes(limit int64) ([]byte, error) {
	switch {
	case s.Buffer != nil:
		if limit > 0 && int64(s.Buffer.Len()) > limit {
			return nil, ErrSourceTooLarge
		}
		return []byte(s.Buffer.String()), nil
	case s.Bytes != nil:
		if limit > 0 && int64(len(s.Bytes)) > limit {
			return nil, ErrSourceTooLarge
		}
		return s.Bytes, nil
	case s.Open != nil:
		rc, err := s.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		if limit > 0 && limit < math.MaxInt64 {
			data, err := io.ReadAll(io.LimitReader(rc, limit+1))
			if err != nil {
				return nil, err
			}
			if int64(len(data)) > limit {
				return nil, ErrSourceTooLarge
			}
			return data, nil
		}
		return io.ReadAll(rc)
	default:
		return nil, nil
	}
}

// DocSession 表示已打开文档的领域会话最小契约。
type DocSession interface {
	Kind() DocKind
	Close() error
}

// SessionFactory 按文件后缀创建对应文档的领域会话。
type SessionFactory interface {
	DocKind() DocKind
	Extensions() []string
	Open(src ContentSource) (DocSession, error)
}

// ExtractedHeading 表示从文档中提取出的标题节点。
type ExtractedHeading struct {
	Level      int
	Text       string
	ByteOffset int
}

// ExtractedLink 表示从文档中提取出的出链或嵌入引用，偏移统一为归一化 UTF-8 左闭右开字节区间。
type ExtractedLink struct {
	Target      string // 目标路径或笔记名（不含 #锚点）
	Display     string // 展示文字或别名
	Anchor      string // 可选片段锚点（不含 #）
	Embed       bool   // true 表示图片或 ![[...]] 嵌入
	Wiki        bool   // true 表示 [[...]] / ![[...]] 双链语法
	Start       int    // 完整链接语法起点
	End         int    // 完整链接语法终点
	TargetStart int    // 可改写目标路径起点（引用式正文中调用处为 0，由对应定义行承载改写）
	TargetEnd   int    // 可改写目标路径终点
	Line        int    // 1-based 行号，供反链展示与辅助定位
	Context     string // 限长上下文摘录，供反链面板直接显示
}

// PlainSegment 记录单个文档块的可见纯文本及其在归一化原文中的起始字节偏移，
// 供全文检索截取干净摘要并在跳转后于目标文档附近做局部精准匹配。
type PlainSegment struct {
	BlockStart int
	Text       string
}

// ExtractedDoc 是 IndexExtractor 产出的结构化索引摘要，供 core/index 消费。
type ExtractedDoc struct {
	Title         string
	Aliases       []string
	PlainText     string
	PlainSegments []PlainSegment
	Headings      []ExtractedHeading
	Links         []ExtractedLink
	Properties    map[string]any
}

// IndexExtractor 从文档输入中提取标题、正文、链接与属性供派生索引使用。
type IndexExtractor interface {
	Extensions() []string
	Extract(src ContentSource) (ExtractedDoc, error)
}

// LinkRewriteTarget 描述经 core/index 消歧算出的单条出链改写指令。
type LinkRewriteTarget struct {
	Link    ExtractedLink
	NewDest string // 空字符串表示保持原文不变
}

// LinkRewriter 为支持跨目录移动与重命名自动改链的扩展提供原文事务生成能力，
// 由 core/index 负责目标路径解析与消歧，扩展仅负责对应文档语法的精确原文改写；
// 返回可安全应用的非重叠变更切片以及因校验或语法受限而跳过的目标条数。
type LinkRewriter interface {
	Extensions() []string
	RewriteLinks(src string, targets []LinkRewriteTarget) (changes []text.Change, skipped int)
}

// CommandSpec 描述扩展向命令面板暴露的一条领域命令。
type CommandSpec struct {
	ID       string
	Title    string
	Keywords string
	Shortcut string
	Category string
}

// CreatorSpec 描述扩展向「新建」菜单暴露的一类文档新建器。
type CreatorSpec struct {
	ID         string
	Title      string
	DefaultExt string
	Template   func(name string) []byte
}

// Host 在 Extension.Activate 期间提供受控注册入口；Activate 返回后立即封口不可再用。
type Host interface {
	RegisterSessionFactory(f SessionFactory)
	RegisterIndexExtractor(e IndexExtractor)
	RegisterLinkRewriter(r LinkRewriter)
	RegisterCommand(cmd CommandSpec)
	RegisterCreator(cr CreatorSpec)
}

// Extension 是所有内置扩展必须实现的纯 Go 领域契约。
type Extension interface {
	Manifest() Manifest
	Activate(ctx context.Context, host Host) error
	Deactivate() error
}

type extState uint8

const (
	stateInactive extState = iota
	stateTransitioning
	stateActive
)

type boundFactory struct {
	factory SessionFactory
	exts    []string // 预归一化后的小写后缀
}

type boundExtractor struct {
	extractor IndexExtractor
	exts      []string // 预归一化后的小写后缀
}

type boundRewriter struct {
	rewriter LinkRewriter
	exts     []string // 预归一化后的小写后缀
}

type entry struct {
	ext       Extension
	manifest  Manifest
	state     extState
	cancel    context.CancelFunc
	done      chan struct{}
	factories []boundFactory
	extracts  []boundExtractor
	rewriters []boundRewriter
	commands  []CommandSpec
	creators  []CreatorSpec
}

// Registry 并发安全地管理所有已注册内置扩展的启停状态、可取消上下文与活跃插槽。
type Registry struct {
	mu           sync.RWMutex
	shutdownGen  uint64
	shuttingDown int
	order        []string
	entries      map[string]*entry
}

// NewRegistry 创建空的纯 Go 扩展注册表。
func NewRegistry() *Registry {
	return &Registry{
		entries: make(map[string]*entry),
	}
}

// Register 注册一个内置扩展（初始处于未激活状态，不触发 Activate）。
func (r *Registry) Register(e Extension) error {
	if e == nil {
		return ErrInvalidManifest
	}
	m := e.Manifest()
	m.ID = strings.TrimSpace(m.ID)
	if m.ID == "" {
		return ErrInvalidManifest
	}
	m.Extensions = normalizeExts(m.Extensions)

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[m.ID]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateExtension, m.ID)
	}
	r.order = append(r.order, m.ID)
	r.entries[m.ID] = &entry{
		ext:      e,
		manifest: m,
	}
	return nil
}

// Enable 激活指定扩展并为其派生独立可取消上下文；已处于激活状态时幂等返回 nil。
// Activate 返回后立即封口 Host；若 Activate 失败或期间发生全局停用，自动取消上下文并清理回滚。
func (r *Registry) Enable(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.Lock()
	if r.shuttingDown > 0 {
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrBusy, id)
	}
	ent, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrExtensionNotFound, id)
	}
	if ent.state == stateActive {
		r.mu.Unlock()
		return nil
	}
	if ent.state == stateTransitioning {
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrBusy, id)
	}
	extCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	startGen := r.shutdownGen
	ent.state = stateTransitioning
	ent.cancel = cancel
	ent.done = done
	ent.clearSlots()
	extImpl := ent.ext
	r.mu.Unlock()

	host := &scopedHost{}
	err := extImpl.Activate(extCtx, host)
	host.seal()

	r.mu.Lock()
	if err != nil {
		cancel()
		ent.state = stateInactive
		ent.cancel = nil
		ent.done = nil
		ent.clearSlots()
		close(done)
		r.mu.Unlock()
		return err
	}
	if r.shutdownGen != startGen {
		// 激活期间触发了 DeactivateAll：立即回滚停用，防止产生僵尸活跃扩展。
		ent.cancel = nil
		ent.clearSlots()
		r.mu.Unlock()

		cancel()
		_ = extImpl.Deactivate()

		r.mu.Lock()
		ent.state = stateInactive
		ent.done = nil
		close(done)
		r.mu.Unlock()
		return context.Canceled
	}
	ent.factories = host.factories
	ent.extracts = host.extracts
	ent.rewriters = host.rewriters
	ent.commands = host.commands
	ent.creators = host.creators
	ent.state = stateActive
	ent.done = nil
	close(done)
	r.mu.Unlock()
	return nil
}

// Disable 停用指定扩展、取消其后台上下文并清空全部暴露插槽；核心扩展禁止关闭。
func (r *Registry) Disable(id string) error {
	r.mu.Lock()
	ent, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrExtensionNotFound, id)
	}
	if ent.manifest.Core {
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrCoreExtension, id)
	}
	if ent.state == stateInactive {
		r.mu.Unlock()
		return nil
	}
	if ent.state == stateTransitioning {
		r.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrBusy, id)
	}
	return r.deactivateActiveLocked(ent)
}

// DeactivateAll 在应用退出或切换上下文时按注册逆序停用所有活跃扩展，
// 停用期间拒绝新的 Enable，并取消等待所有在途扩展收口，确保返回后零活跃扩展。
func (r *Registry) DeactivateAll() error {
	r.mu.Lock()
	r.shuttingDown++
	r.shutdownGen++
	ids := slices.Clone(r.order)
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.shuttingDown--
		r.mu.Unlock()
	}()

	var errs []error
	for i := len(ids) - 1; i >= 0; i-- {
		id := ids[i]
		for {
			r.mu.Lock()
			ent := r.entries[id]
			if ent == nil || ent.state == stateInactive {
				r.mu.Unlock()
				break
			}
			if ent.state == stateTransitioning {
				cancel := ent.cancel
				done := ent.done
				r.mu.Unlock()
				if cancel != nil {
					cancel()
				}
				if done != nil {
					<-done
				}
				continue
			}
			if err := r.deactivateActiveLocked(ent); err != nil {
				errs = append(errs, err)
			}
			break
		}
	}
	return errors.Join(errs...)
}

// deactivateActiveLocked 在持有 r.mu 且 ent 处于 stateActive 时执行统一停用流程，返回前释放 r.mu。
func (r *Registry) deactivateActiveLocked(ent *entry) error {
	done := make(chan struct{})
	ent.state = stateTransitioning
	ent.done = done
	cancel := ent.cancel
	ent.cancel = nil
	ent.clearSlots()
	extImpl := ent.ext
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	err := extImpl.Deactivate()

	r.mu.Lock()
	ent.state = stateInactive
	ent.done = nil
	close(done)
	r.mu.Unlock()
	return err
}

// IsEnabled 返回指定扩展当前是否已激活。
func (r *Registry) IsEnabled(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ent, ok := r.entries[id]
	return ok && ent.state == stateActive
}

// Manifests 按注册顺序返回全部扩展清单副本。
func (r *Registry) Manifests() []Manifest {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Manifest, 0, len(r.order))
	for _, id := range r.order {
		m := r.entries[id].manifest
		m.Extensions = slices.Clone(m.Extensions)
		out = append(out, m)
	}
	return out
}

// ActiveIDs 按注册顺序返回当前所有已激活扩展的 ID。
func (r *Registry) ActiveIDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []string
	for _, id := range r.order {
		if r.entries[id].state == stateActive {
			out = append(out, id)
		}
	}
	return out
}

// SessionFactoryForPath 按最长后缀匹配返回活跃扩展中对应路径的会话工厂与所属扩展 ID。
func (r *Registry) SessionFactoryForPath(docPath string) (SessionFactory, string, bool) {
	lowerBase := strings.ToLower(path.Base(strings.ReplaceAll(docPath, "\\", "/")))

	r.mu.RLock()
	defer r.mu.RUnlock()
	var (
		best    SessionFactory
		bestID  string
		bestLen int
	)
	for _, id := range r.order {
		ent := r.entries[id]
		if ent.state != stateActive {
			continue
		}
		for _, bf := range ent.factories {
			if n := matchLongestSuffix(lowerBase, bf.exts); n > bestLen {
				best = bf.factory
				bestID = id
				bestLen = n
			}
		}
	}
	return best, bestID, best != nil
}

// SessionFactoryByKind 按 DocKind 查找活跃扩展注册的会话工厂与所属扩展 ID。
func (r *Registry) SessionFactoryByKind(kind DocKind) (SessionFactory, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range r.order {
		ent := r.entries[id]
		if ent.state != stateActive {
			continue
		}
		for _, bf := range ent.factories {
			if bf.factory.DocKind() == kind {
				return bf.factory, id, true
			}
		}
	}
	return nil, "", false
}

// IndexExtractorForPath 按最长后缀匹配返回活跃扩展中对应路径的索引提取器与所属扩展 ID。
func (r *Registry) IndexExtractorForPath(docPath string) (IndexExtractor, string, bool) {
	lowerBase := strings.ToLower(path.Base(strings.ReplaceAll(docPath, "\\", "/")))

	r.mu.RLock()
	defer r.mu.RUnlock()
	var (
		best    IndexExtractor
		bestID  string
		bestLen int
	)
	for _, id := range r.order {
		ent := r.entries[id]
		if ent.state != stateActive {
			continue
		}
		for _, be := range ent.extracts {
			if n := matchLongestSuffix(lowerBase, be.exts); n > bestLen {
				best = be.extractor
				bestID = id
				bestLen = n
			}
		}
	}
	return best, bestID, best != nil
}

// LinkRewriterForPath 按最长后缀匹配返回活跃扩展中对应路径的链接改写器与所属扩展 ID。
func (r *Registry) LinkRewriterForPath(docPath string) (LinkRewriter, string, bool) {
	lowerBase := strings.ToLower(path.Base(strings.ReplaceAll(docPath, "\\", "/")))

	r.mu.RLock()
	defer r.mu.RUnlock()
	var (
		best    LinkRewriter
		bestID  string
		bestLen int
	)
	for _, id := range r.order {
		ent := r.entries[id]
		if ent.state != stateActive {
			continue
		}
		for _, br := range ent.rewriters {
			if n := matchLongestSuffix(lowerBase, br.exts); n > bestLen {
				best = br.rewriter
				bestID = id
				bestLen = n
			}
		}
	}
	return best, bestID, best != nil
}

// Commands 汇总所有活跃扩展暴露的命令（禁用扩展零暴露）。
func (r *Registry) Commands() []CommandSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []CommandSpec
	for _, id := range r.order {
		ent := r.entries[id]
		if ent.state != stateActive {
			continue
		}
		out = append(out, ent.commands...)
	}
	return out
}

// Creators 汇总所有活跃扩展暴露的新建器（禁用扩展零暴露）。
func (r *Registry) Creators() []CreatorSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []CreatorSpec
	for _, id := range r.order {
		ent := r.entries[id]
		if ent.state != stateActive {
			continue
		}
		out = append(out, ent.creators...)
	}
	return out
}

func (e *entry) clearSlots() {
	e.factories = nil
	e.extracts = nil
	e.rewriters = nil
	e.commands = nil
	e.creators = nil
}

// scopedHost 仅在 Activate 执行期间有效；Activate 返回后立即封口，忽略后续迟到注册。
type scopedHost struct {
	mu        sync.Mutex
	sealed    bool
	factories []boundFactory
	extracts  []boundExtractor
	rewriters []boundRewriter
	commands  []CommandSpec
	creators  []CreatorSpec
}

func (h *scopedHost) seal() {
	h.mu.Lock()
	h.sealed = true
	h.mu.Unlock()
}

func (h *scopedHost) RegisterSessionFactory(f SessionFactory) {
	if f == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sealed {
		return
	}
	h.factories = append(h.factories, boundFactory{
		factory: f,
		exts:    normalizeExts(f.Extensions()),
	})
}

func (h *scopedHost) RegisterIndexExtractor(e IndexExtractor) {
	if e == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sealed {
		return
	}
	h.extracts = append(h.extracts, boundExtractor{
		extractor: e,
		exts:      normalizeExts(e.Extensions()),
	})
}

func (h *scopedHost) RegisterLinkRewriter(r LinkRewriter) {
	if r == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sealed {
		return
	}
	h.rewriters = append(h.rewriters, boundRewriter{
		rewriter: r,
		exts:     normalizeExts(r.Extensions()),
	})
}

func (h *scopedHost) RegisterCommand(cmd CommandSpec) {
	if cmd.ID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sealed {
		return
	}
	h.commands = append(h.commands, cmd)
}

func (h *scopedHost) RegisterCreator(cr CreatorSpec) {
	if cr.ID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sealed {
		return
	}
	h.creators = append(h.creators, cr)
}

func normalizeExts(exts []string) []string {
	out := make([]string, 0, len(exts))
	for _, raw := range exts {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" || e == "." {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		if len(e) <= 1 {
			continue
		}
		out = append(out, e)
	}
	return out
}

// matchLongestSuffix 要求文件基础名拥有非空主干（len(base) > len(ext)），避免误命中 ".md" 等纯点文件。
func matchLongestSuffix(lowerBase string, normalizedExts []string) int {
	best := 0
	for _, e := range normalizedExts {
		if len(e) > best && len(lowerBase) > len(e) && strings.HasSuffix(lowerBase, e) {
			best = len(e)
		}
	}
	return best
}
