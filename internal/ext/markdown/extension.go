// Package markdown 实现 Cella 自研所见即所得 Markdown 编辑器的纯 Go 领域内核（零 GUI 依赖）：
// 文档快照与增量解析封装、字符级双向 SourceMap、Winc 对齐的光标级局部 Reveal 与基础编辑事务。
package markdown

import (
	"context"

	"cella/internal/core/ext"
)

const (
	// ExtensionID 是 Markdown 核心内置扩展的稳定标识。
	ExtensionID = "cella.markdown"
	// DocKind 是 Markdown 文档在 core/ext 与 ui.ViewRegistry 中共享的稳定类型键。
	DocKind ext.DocKind = "markdown"
	// CmdToggleSourceMode 标识 ⌘/ 所见即所得与纯源码视图切换命令（与 app.CmdToggleSourceMode 统一）。
	CmdToggleSourceMode = "view.toggle-source-mode"
)

// Extension 实现 core/ext.Extension，向微内核注册 Markdown 会话工厂与视图切换命令。
type Extension struct{}

// NewExtension 创建 Markdown 核心内置扩展实例。
func NewExtension() *Extension {
	return &Extension{}
}

// Manifest 返回 Markdown 核心扩展元数据（Core=true，运行期不可关闭）。
func (*Extension) Manifest() ext.Manifest {
	return ext.Manifest{
		ID:             ExtensionID,
		Name:           "Markdown 编辑器",
		Description:    "所见即所得局部 Reveal 排印与纯源码双模式编辑器",
		DefaultEnabled: true,
		Core:           true,
		Extensions:     []string{".md", ".markdown"},
	}
}

// Activate 向宿主注册 Markdown 会话工厂、索引提取器、链接改写器与快捷键命令。
func (*Extension) Activate(_ context.Context, host ext.Host) error {
	host.RegisterSessionFactory(sessionFactory{})
	host.RegisterIndexExtractor(indexExtractor{})
	host.RegisterLinkRewriter(linkRewriter{})
	host.RegisterCommand(ext.CommandSpec{
		ID:       CmdToggleSourceMode,
		Title:    "切换所见即所得 / 源码视图",
		Keywords: "markdown source wysiwyg 源码 模式 所见即所得 视图",
		Shortcut: "⌘/",
		Category: "视图",
	})
	return nil
}

// Deactivate 释放扩展资源（无后台常驻资源）。
func (*Extension) Deactivate() error { return nil }

type sessionFactory struct{}

func (sessionFactory) DocKind() ext.DocKind { return DocKind }
func (sessionFactory) Extensions() []string { return []string{".md", ".markdown"} }
func (sessionFactory) Open(_ ext.ContentSource) (ext.DocSession, error) {
	return docSession{}, nil
}

type docSession struct{}

func (docSession) Kind() ext.DocKind { return DocKind }
func (docSession) Close() error      { return nil }
