# Cella

本地优先、纯原生跨平台的个人知识库软件。

> 阶段 1 已完成步骤 1（纯 Go 核心底座）与步骤 2（单向控制流、三套护眼主题与双岛窗口壳）。下一步将按[开发计划](docs/plans/01-foundation-and-markdown.md)实现自研所见即所得 Markdown 编辑器。

## 理念

- **内容优先、本体精简**：界面保持克制留白与低干扰，去除非必要装饰与工具噪音，开箱即用。
- **本地优先、开放文件**：由 Cella 生成和编辑的笔记、标注、画板与数据库均以本地开放文本或类 JSON 文件保存，原始资料保持原格式不变，派生索引可随时重建。
- **微内核与内置扩展**：优先打磨自研所见即所得 Markdown 编辑体验；Typst、阅读与标注（PDF、电子书、网页剪藏）、画板与数据库等能力以内置扩展形态按需启用。

## 设计文档

完整文档目录与索引见 [docs/README.md](docs/README.md)：

- [顶层架构与扩展机制](docs/architecture.md)
- [UI/UX 与视觉排版规范](docs/ui.md)
- [自研 Markdown 编辑器设计](docs/modules/01-markdown-editor.md)
- [开发计划与演进路线](docs/roadmap.md)

## 开发

通过 `mise` 运行工具链与任务：

```sh
mise run dev        # 启动桌面应用（热重载）
mise run fmt-check  # 检查代码格式
mise run vet        # 静态检查（go vet + mygo vet）
mise run test       # 运行竞态测试
mise run build      # 编译安装包
```
