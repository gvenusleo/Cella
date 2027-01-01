# Cella 开发约定

Cella 是使用 Go 与 MyGo 构建的本地优先、纯原生跨平台个人知识库软件。

## 权威设计文档

改动架构边界、数据契约、编辑器模型、扩展接口或 UI 规范前，先更新对应设计文档再修改实现；全部文档统一索引见 [docs/README.md](docs/README.md)：

- 顶层架构、分层依赖、Vault 数据契约、工作区与扩展机制见 [docs/architecture.md](docs/architecture.md)。
- UI/UX 空间布局、主题 Token、基础排印与扩展视觉准入见 [docs/ui.md](docs/ui.md)。
- 自研 Markdown 编辑器内核、局部 Reveal 与排印交互见 [docs/modules/01-markdown-editor.md](docs/modules/01-markdown-editor.md)。
- 分阶段开发计划与验收门禁见 [docs/roadmap.md](docs/roadmap.md)。

## 工程红线

- **依赖隔离**：`internal/core/*`、`internal/app` 与扩展的领域包严禁导入 MyGo GUI 层（`mygo`、`mygo/ui`）或 `internal/ui`（仅 `internal/ext/markdown/parser*.go` 允许内部薄封装无 GUI 依赖的 `mygo/ui/markdown/parser`）；`internal/ui` 只做只读投影与输入到 `Command` 的翻译；`internal/ext/*` 之间禁止直接互引。
- **界面状态**只在主线程读写。慢操作在后台执行，结果通过 `Window.Update` 回到主线程。视图也可在启动任务前取得 `c := ui.Current()`，随后用 `c.Post` 回传结果。解析、索引与渲染等只读快照任务按 `VaultGen` / `DocID` / `Revision` 丢弃过期结果。同一文档的磁盘保存严格串行，成功回执按 `VaultGen` / `SessionID` 更新已落盘基准（不因内存版本前进丢弃），失败回执保留未保存态并释放队列。
- **MyGo 1.0 视图**每次挂载时构建一次。用 `ui.Signal` 表示视图状态，`ui.Memo` 派生显示值，在属性绑定中读取信号。动态结构用 `ui.Show`、`ui.For`、`ui.Dynamic`，列表以稳定 ID 为键。元素引用可经 `.Ref(&el)` 在挂载期持有。`Draw` 仅绘制，用 `Peek()` 读取信号，数据变化后由事件处理器或 `ui.Effect` / `ui.Watch` 调用 `el.Repaint()`。组件资源用 `ui.OnCleanup` 释放。

## 编码与验证

- 文档、注释与界面文案使用规范中文书面语，Go 标识符使用英文；注释说明原因与约束，不复述代码。
- 编写或修改 Go 代码时遵循 `.agents/skills/use-modern-go` 和 `.agents/skills/mygo-skills`。在项目根目录执行 `go tool mygo skills get maintenance`，读取与 `go.mod` 锁定版本匹配的维护指南。
- 只在用户明确要求时提交或推送 Git。

### 测试规范

- 测试保持精简，仅覆盖数据安全、并发正确性、核心行为契约与重要缺陷回归，不追求覆盖率指标。
- 优先使用真实组件进行集成测试。复杂算法与独立核心逻辑按需编写单元测试，端到端测试仅覆盖关键用户流程。
- 通过公开接口验证可观察行为与最终状态，尤其要确认操作失败时原有数据未受损。避免依赖实现细节、过度使用模拟对象或跨层重复验证。
- 测试应独立、确定、可重复，优先使用 Go 标准库与临时目录。界面改动按开发计划的验收要求使用 `ui.NewTester` 和真实窗口核验。
- 新增用例前优先补强已有测试，及时清理重复、失效或维护成本高于实际收益的用例。

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `mise run dev` | 启动桌面应用并热重载 |
| `mise run fmt` | 格式化 Go 文件 |
| `mise run fmt-check` | 检查格式 |
| `mise run vet` | 运行 `go vet` 和 `mygo vet` |
| `mise run test` | 运行带竞态检测的 Go 测试 |
| `mise run test-nocgo` | 验证无 cgo 构建与测试 |
| `mise run build` | 编译安装包 |
| `mise run ci` | 运行完整检查 |
