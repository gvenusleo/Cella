// Package ui 实现 Cella 的 MyGo 1.0 Retained + Signal 原生界面壳、
// 只读状态投影、双岛布局、文件树、多标签栏、冲突横幅与设置浮层。
// 本包严禁直接执行文件 I/O 或管理后台并发，仅投影 internal/app 状态并派发 Command。
package ui

import (
	"cella/internal/core/ext"
	"cella/internal/core/workspace"
)

// DocViewRenderer 渲染某类文档在内容岛中的主视图。
type DocViewRenderer func(proj *Projection, paneID workspace.PaneID, docPath string)

type registeredDocView struct {
	extID  string // 空字符串表示内置核心视图（始终可用）
	render DocViewRenderer
}

// ViewRegistry 按稳定 DocKind 将领域文档会话映射到对应的 MyGo 1.0 视图渲染器，
// 渲染前自动核对所属扩展处于启用状态，禁用或未注册时降级至基础纯文本视图。
type ViewRegistry struct {
	views    map[ext.DocKind]registeredDocView
	fallback DocViewRenderer
}

// NewViewRegistry 创建带默认纯文本降级视图的视图注册表。
func NewViewRegistry() *ViewRegistry {
	return &ViewRegistry{
		views:    make(map[ext.DocKind]registeredDocView),
		fallback: renderPlainTextView,
	}
}

// RegisterDocView 绑定文档类型与视图渲染器；extID 非空时受 core/ext 启停隔离约束。
func (r *ViewRegistry) RegisterDocView(kind ext.DocKind, extID string, render DocViewRenderer) {
	if kind == "" || render == nil {
		return
	}
	r.views[kind] = registeredDocView{extID: extID, render: render}
}

// Resolve 根据文档类型与扩展启用状态解析最终视图渲染器。
func (r *ViewRegistry) Resolve(kind ext.DocKind, reg *ext.Registry) DocViewRenderer {
	if ent, ok := r.views[kind]; ok && ent.render != nil {
		if ent.extID == "" || (reg != nil && reg.IsEnabled(ent.extID)) {
			return ent.render
		}
	}
	return r.fallback
}
