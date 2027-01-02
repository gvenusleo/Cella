package ui

import (
	"fmt"
	"strings"

	"cella/internal/app"
	"cella/internal/core/config"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type settingsNavItem struct {
	id    string
	label string
	icon  *theme.Icon
}

var settingsNavItems = []settingsNavItem{
	{"general", "通用", theme.IconSliders},
	{"appearance", "外观", theme.IconPalette},
	{"editor", "编辑", theme.IconEdit},
	{"vault", "文件与知识库", theme.IconFolder},
	{"extensions", "内置扩展", theme.IconBlocks},
	{"shortcuts", "快捷键", theme.IconKeyboard},
	{"about", "关于", theme.IconInfo},
}

func settingsCategoryTitle(id string) string {
	for _, item := range settingsNavItems {
		if item.id == id {
			return item.label
		}
	}
	return "通用"
}

type shortcutEntry struct {
	group  string
	action string
	keys   string
	caps   []string
}

func platformShortcuts() []shortcutEntry {
	cmdCap, shiftCap, altCap := "Ctrl", "Shift", "Alt"
	replaceCaps := []string{cmdCap, altCap, "F"}
	if ui.Cmd == ui.Super {
		cmdCap, shiftCap, altCap = "⌘", "⇧", "⌥"
		replaceCaps = []string{altCap, cmdCap, "F"}
	}
	return []shortcutEntry{
		{"窗口与导航", "切换左侧栏", "cmd+\\ ctrl+\\ ⌘\\", []string{cmdCap, "\\"}},
		{"窗口与导航", "切换右侧检视抽屉", "cmd+shift+\\ ctrl+shift+\\ ⌘⇧\\ inspector outline backlinks", []string{cmdCap, shiftCap, "\\"}},
		{"窗口与导航", "快速打开笔记", "cmd+p ctrl+p ⌘p quick open", []string{cmdCap, "P"}},
		{"窗口与导航", "全局全文检索", "cmd+shift+f ctrl+shift+f ⌘⇧f global search", []string{cmdCap, shiftCap, "F"}},
		{"窗口与导航", "打开命令面板", "cmd+shift+p ctrl+shift+p ⌘⇧p command palette", []string{cmdCap, shiftCap, "P"}},
		{"窗口与导航", "向右拆分窗格", "cmd+d ctrl+d ⌘d split horizontal", []string{cmdCap, "D"}},
		{"窗口与导航", "向下拆分窗格", "cmd+shift+d ctrl+shift+d ⌘⇧d split vertical", []string{cmdCap, shiftCap, "D"}},
		{"窗口与导航", "打开设置窗口", "cmd+, ctrl+, ⌘,", []string{cmdCap, ","}},
		{"查找与替换", "页内查找", "cmd+f ctrl+f ⌘f find", []string{cmdCap, "F"}},
		{"查找与替换", "页内替换", "cmd+alt+f ctrl+alt+f ⌥⌘f replace", replaceCaps},
		{"查找与替换", "下一查找命中", "cmd+g ctrl+g ⌘g find next", []string{cmdCap, "G"}},
		{"查找与替换", "上一查找命中", "cmd+shift+g ctrl+shift+g ⌘⇧g find prev", []string{cmdCap, shiftCap, "G"}},
		{"文档与标签", "新建笔记", "cmd+n ctrl+n ⌘n", []string{cmdCap, "N"}},
		{"文档与标签", "保存当前文档", "cmd+s ctrl+s ⌘s", []string{cmdCap, "S"}},
		{"文档与标签", "切换源码模式", "cmd+/ ctrl+/ ⌘/ markdown source", []string{cmdCap, "/"}},
		{"文档与标签", "关闭当前标签", "cmd+w ctrl+w ⌘w", []string{cmdCap, "W"}},
		{"文档与标签", "切换上一标签", "cmd+shift+[ ctrl+shift+[ ⌘⇧[", []string{cmdCap, shiftCap, "["}},
		{"文档与标签", "切换下一标签", "cmd+shift+] ctrl+shift+] ⌘⇧]", []string{cmdCap, shiftCap, "]"}},
		{"文档与标签", "按序号切换标签", "cmd+1 cmd+9 ctrl+1 ⌘1 ⌘9", []string{cmdCap, "1–9"}},
		{"Markdown 编辑", "加粗", "cmd+b ctrl+b ⌘b bold strong", []string{cmdCap, "B"}},
		{"Markdown 编辑", "斜体", "cmd+i ctrl+i ⌘i italic emphasis", []string{cmdCap, "I"}},
		{"Markdown 编辑", "行内代码", "cmd+e ctrl+e ⌘e code inline", []string{cmdCap, "E"}},
		{"Markdown 编辑", "删除线", "cmd+shift+x ctrl+shift+x ⌘⇧x strike", []string{cmdCap, shiftCap, "X"}},
		{"Markdown 编辑", "插入链接", "cmd+k ctrl+k ⌘k link", []string{cmdCap, "K"}},
		{"Markdown 编辑", "跳转双链或链接", "cmd+click ctrl+click ⌘+单击 link wikilink", []string{cmdCap, "单击"}},
		{"Markdown 编辑", "段内换行 / 单元格换行", "shift+enter ⇧↩ soft break", []string{shiftCap, "↩"}},
		{"Markdown 编辑", "跳转链接 / 切换待办 / 跳出代码块 / 表格插行", "cmd+enter ⌘↩ link task code table", []string{cmdCap, "↩"}},
		{"Markdown 编辑", "删除表格当前行", "cmd+shift+backspace ⌘⇧⌫ table delete row", []string{cmdCap, shiftCap, "⌫"}},
		{"Markdown 编辑", "跳出表格另起段落", "alt+enter ⌥↩ table exit", []string{altCap, "↩"}},
		{"Markdown 编辑", "列表缩进 / 表格下一格", "tab indent table next", []string{"Tab"}},
		{"Markdown 编辑", "列表退层 / 表格上一格", "shift+tab ⇧tab outdent table prev", []string{shiftCap, "Tab"}},
	}
}

type settingEntry struct {
	id         string
	category   string
	section    string
	title      string
	desc       string
	keywords   string
	isModified func(*Projection) bool
	reset      func(*Projection)
	control    func(*Projection)
}

func settingEntries(dismissPopups ui.Reader[uint64]) []settingEntry {
	return []settingEntry{
		{
			id:       "general.vault",
			category: "general",
			section:  "知识库",
			title:    "当前知识库",
			desc:     "切换其他本地知识库目录，所有笔记与配置均以开放文件存储",
			keywords: "vault workspace 目录 知识库 切换",
			control: func(proj *Projection) {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(proj.VaultName).Style(
						s.FontSize(theme.FontUISmall),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
					)
					settingsActionBtn("切换目录…", func() {
						if proj.Actions.PickVaultFolder != nil {
							proj.Actions.PickVaultFolder()
						}
					})
				})
			},
		},
		{
			id:       "general.autosave",
			category: "general",
			section:  "保存与安全",
			title:    "自动保存",
			desc:     "编辑停顿后经单飞串行队列原子落盘，遇到外部修改冲突时自动暂停",
			keywords: "autosave save editor 自动保存 落盘 冲突 编辑",
			isModified: func(proj *Projection) bool {
				return !proj.AutoSave.Get()
			},
			reset: func(proj *Projection) {
				proj.Ctrl.Dispatch(app.SetAutoSaveCmd{Enabled: true})
			},
			control: func(proj *Projection) {
				renderAutoSaveSwitch(proj)
			},
		},
		{
			id:       "appearance.theme",
			category: "appearance",
			section:  "主题配色",
			title:    "配色模式",
			desc:     "默认跟随系统切换晴昼与夜岩，也可固定为宣纸",
			keywords: "theme dark light day paper night 主题 配色 深色 浅色 晴昼 宣纸 夜岩",
			isModified: func(proj *Projection) bool {
				return proj.ThemeMode.Get().ResolvedTheme() != config.ThemeSystem
			},
			reset: func(proj *Projection) {
				proj.Ctrl.Dispatch(app.SetThemeCmd{Mode: config.ThemeSystem})
			},
			control: func(proj *Projection) {
				modes := [4]config.ThemeMode{
					config.ThemeSystem,
					config.ThemeDay,
					config.ThemePaper,
					config.ThemeNight,
				}
				modeIndex := func(cur config.ThemeMode) int {
					for i, m := range modes {
						if m == cur {
							return i
						}
					}
					return 0
				}
				renderSegmentedControl(
					"配色模式",
					[]string{"跟随系统", "晴昼", "宣纸", "夜岩"},
					modeIndex(proj.ThemeMode.Peek().ResolvedTheme()),
					func() int { return modeIndex(proj.ThemeMode.Get().ResolvedTheme()) },
					func(i int) {
						if i >= 0 && i < len(modes) {
							proj.Ctrl.Dispatch(app.SetThemeCmd{Mode: modes[i]})
						}
					},
				)
			},
		},
		{
			id:       "appearance.uifont",
			category: "appearance",
			section:  "字体",
			title:    "界面字体",
			desc:     "默认跟随系统无衬线字体（macOS 苹方 / SF Pro）",
			keywords: "font ui typography 界面 字体",
			isModified: func(proj *Projection) bool {
				return strings.TrimSpace(proj.UIFont.Get()) != ""
			},
			reset: func(proj *Projection) {
				empty := ""
				proj.Ctrl.Dispatch(app.SetFontsCmd{UIFont: &empty})
			},
			control: func(proj *Projection) {
				renderFontSelect(proj.UIFont, "系统默认", "界面字体", false, dismissPopups, func(v string) {
					proj.Ctrl.Dispatch(app.SetFontsCmd{UIFont: &v})
				})
			},
		},
		{
			id:       "appearance.prosefont",
			category: "appearance",
			section:  "字体",
			title:    "正文阅读字体",
			desc:     "用于笔记正文与长文阅读，默认跟随界面字体",
			keywords: "font prose reading serif 正文 阅读 字体",
			isModified: func(proj *Projection) bool {
				return strings.TrimSpace(proj.ProseFont.Get()) != ""
			},
			reset: func(proj *Projection) {
				empty := ""
				proj.Ctrl.Dispatch(app.SetFontsCmd{ProseFont: &empty})
			},
			control: func(proj *Projection) {
				renderFontSelect(proj.ProseFont, "跟随界面字体", "正文阅读字体", false, dismissPopups, func(v string) {
					proj.Ctrl.Dispatch(app.SetFontsCmd{ProseFont: &v})
				})
			},
		},
		{
			id:       "appearance.monofont",
			category: "appearance",
			section:  "字体",
			title:    "等宽代码字体",
			desc:     "用于代码块与纯源码视图，默认跟随系统等宽字体",
			keywords: "font mono code 等宽 代码 字体",
			isModified: func(proj *Projection) bool {
				return strings.TrimSpace(proj.MonoFont.Get()) != ""
			},
			reset: func(proj *Projection) {
				empty := ""
				proj.Ctrl.Dispatch(app.SetFontsCmd{MonoFont: &empty})
			},
			control: func(proj *Projection) {
				renderFontSelect(proj.MonoFont, "系统等宽", "等宽代码字体", true, dismissPopups, func(v string) {
					proj.Ctrl.Dispatch(app.SetFontsCmd{MonoFont: &v})
				})
			},
		},
		{
			id:       "editor.readingwidth",
			category: "editor",
			section:  "阅读排版",
			title:    "阅读列宽度",
			desc:     "正文区域居中最大宽度，兼顾专注阅读与宽屏",
			keywords: "width reading layout 宽度 排版 阅读列 640 720 860",
			isModified: func(proj *Projection) bool {
				return proj.ReadingWidth.Get() != 720
			},
			reset: func(proj *Projection) {
				proj.Ctrl.Dispatch(app.SetReadingWidthCmd{Width: 720})
			},
			control: func(proj *Projection) {
				widths := [4]int{640, 720, 860, 0}
				widthIndex := func(cur int) int {
					for i, w := range widths {
						if w == cur {
							return i
						}
					}
					return 1
				}
				renderSegmentedControl(
					"阅读列宽度",
					[]string{"紧凑 640", "标准 720", "宽栏 860", "铺满"},
					widthIndex(proj.ReadingWidth.Peek()),
					func() int { return widthIndex(proj.ReadingWidth.Get()) },
					func(i int) {
						if i >= 0 && i < len(widths) {
							proj.Ctrl.Dispatch(app.SetReadingWidthCmd{Width: widths[i]})
						}
					},
				)
			},
		},
		{
			id:       "vault.assetsdir",
			category: "vault",
			section:  "附件与资源",
			title:    "附件存放目录",
			desc:     "相对知识库根目录，粘贴图片与导入附件将落盘至该目录",
			keywords: "assets attachment image folder 附件 图片 目录",
			isModified: func(proj *Projection) bool {
				return proj.AssetsDir.Get() != "assets"
			},
			reset: func(proj *Projection) {
				proj.Ctrl.Dispatch(app.SetAssetsDirCmd{Dir: "assets"})
			},
			control: func(proj *Projection) {
				draft := ui.NewSignal(proj.AssetsDir.Peek())
				ui.Watch(proj.AssetsDir.Get, func(v, _ string) {
					draft.Set(v)
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.TextInput(draft).
						Placeholder("assets").
						OnSubmit(func() {
							proj.Ctrl.Dispatch(app.SetAssetsDirCmd{Dir: draft.Peek()})
						}).
						Label("附件目录").
						Style(s.Width(136), s.Height(26))
					settingsActionBtn("更新", func() {
						proj.Ctrl.Dispatch(app.SetAssetsDirCmd{Dir: draft.Peek()})
					})
				})
			},
		},
		{
			id:       "vault.root",
			category: "vault",
			section:  "存储位置",
			title:    "知识库目录",
			desc:     "在系统文件管理器中查看当前打开的本地知识库文件夹",
			keywords: "vault root finder directory 知识库 路径 访达 目录",
			control: func(proj *Projection) {
				settingsActionBtn("显示目录", func() {
					proj.Ctrl.Dispatch(app.RevealVaultMetaCmd{})
				})
			},
		},
		{
			id:       "vault.config",
			category: "vault",
			section:  "存储位置",
			title:    "知识库配置文件",
			desc:     "位于 .cella/config.json，采用开放 JSON 格式并纳入跨设备同步",
			keywords: "config json .cella 配置文件 同步",
			control: func(proj *Projection) {
				settingsActionBtn("显示文件", func() {
					proj.Ctrl.Dispatch(app.RevealVaultMetaCmd{RelPath: "config.json"})
				})
			},
		},
		{
			id:       "vault.rebuild-index",
			category: "vault",
			section:  "索引与缓存",
			title:    "重建知识库索引",
			desc:     "删除 .cella/index.bin 派生缓存并全量重新扫描当前知识库（不影响任何原始文档）",
			keywords: "index rebuild cache search backlink 索引 重建 缓存 全文搜索 反链",
			control: func(proj *Projection) {
				settingsActionBtn("立即重建", func() {
					proj.Ctrl.Dispatch(app.RebuildIndexCmd{})
				})
			},
		},
	}
}

type settingsPageKey struct {
	tab       string
	searching bool
}

type settingsScrollKey struct {
	tab            string
	settingsQuery  string
	shortcutsQuery string
}

// NewSettingsView 构建带原生红绿灯的独立设置窗口视图（严格对齐 Winc 独立设置窗口，docs/ui.md §5.4）。
func NewSettingsView(proj *Projection) func() {
	return func() {
		c := ui.Current()
		titleBar := c.TitleBar()
		bindWindowTheme(c, proj)
		prefetchSystemFonts()

		var searchEl ui.Element
		bodyScroll := ui.NewScrollState()
		dismissPopups := ui.NewSignal(uint64(0))
		dismissAllPopups := func() {
			dismissPopups.Set(dismissPopups.Peek() + 1)
		}
		// 滚动正文时关闭已展开的自定义下拉弹层，避免弹层越过固定 46 DIP 顶栏浮出窗口外。
		ui.Watch(bodyScroll.Y, func(y, prev float32) {
			if y != prev {
				dismissAllPopups()
			}
		})
		// 切换设置分类或修改设置/快捷键搜索词时回到顶部，避免停留在上一次结果的滚动偏移处。
		ui.Watch(func() settingsScrollKey {
			sq := strings.TrimSpace(proj.SettingsQuery.Get())
			if sq != "" {
				return settingsScrollKey{settingsQuery: sq}
			}
			tab := proj.SettingsTab.Get()
			var kq string
			if tab == "shortcuts" {
				kq = strings.TrimSpace(proj.ShortcutsQuery.Get())
			}
			return settingsScrollKey{tab: tab, shortcutsQuery: kq}
		}, func(_, _ settingsScrollKey) {
			bodyScroll.ScrollTo(0, 0)
		})

		// 独立设置窗口级快捷键：⌘W 关闭设置窗，⌘F 先关弹层再聚焦搜索框，Esc 优先清空搜索其次关闭窗口（忽略长按连发）。
		ui.Shortcut(ui.Cmd, ui.KeyW, func() {
			closeSettingsWindow(proj)
		})
		ui.Shortcut(ui.Cmd, ui.KeyF, func() {
			dismissAllPopups()
			if searchEl.Valid() {
				searchEl.Focus()
			}
		})
		// 同步接收原生菜单栏 CmdOrCtrl+F 转发过来的设置窗搜索聚焦请求（规避跨平台菜单加速键拦截窗口级 Shortcut）。
		ui.Watch(proj.FocusSettingsSearchSeq.Get, func(seq, prev uint64) {
			if seq != prev {
				dismissAllPopups()
				if searchEl.Valid() {
					searchEl.Focus()
				}
			}
		})
		ui.Shortcut(0, ui.KeyEscape, func() {
			if c.ShortcutRepeated() {
				return
			}
			if proj.SettingsQuery.Peek() != "" {
				proj.SettingsQuery.Set("")
				return
			}
			if proj.SettingsTab.Peek() == "shortcuts" && proj.ShortcutsQuery.Peek() != "" {
				proj.ShortcutsQuery.Set("")
				return
			}
			closeSettingsWindow(proj)
		})

		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Background(s.Palette.Surface),
		).Children(func() {
			// 左侧 200 DIP 导航栏（group_bg）：macOS 留出顶部 46 DIP 交通灯拖动带，其余平台紧凑留白。
			ui.Column().Style(
				s.Width(theme.SettingsNavW),
				s.NoShrink(true),
				s.Height(s.Fill),
				s.Dynamic(func() s.Attr {
					return s.Background(paletteOf(c).GroupBg)
				}),
			).Children(func() {
				ui.Box().DragWindow().Style(
					s.Width(s.Fill),
					s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						tb := titleBar.Get()
						if tb.Left > 0 {
							return s.Height(max(tb.Height, theme.SettingsHeaderH))
						}
						return s.Height(14)
					}),
				)

				// Winc 风格左侧顶部「搜索设置」框。
				ui.Box().Style(s.Width(s.Fill), s.Padding(0, 10, 10, 10), s.NoShrink(true)).Children(func() {
					renderSettingsSearchBox(proj.SettingsQuery, "搜索设置", "搜索设置", &searchEl)
				})

				// 可滚动分类列表。
				ui.ScrollView().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
					s.Padding(0, 10, 12, 10),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
						for _, item := range settingsNavItems {
							renderSettingsNavItem(proj, item)
						}
					})
				})
			})

			// 左右分栏 1 DIP 极细竖线（MyGo 原生 ui.Divider，对齐 Winc draw_standalone）。
			ui.Divider().Style(
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					return s.Background(paletteOf(c).Separator)
				}),
			)

			// 右侧内容区（card）：顶部 46 DIP 面包屑顶栏（仅滚动后浮现底线）+ 可滚动设置正文（最大宽 680 DIP 居中）。
			ui.Column().Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Height(s.Fill),
				s.Dynamic(func() s.Attr {
					return s.Background(paletteOf(c).Card)
				}),
			).Children(func() {
				renderSettingsTopBar(proj, titleBar, bodyScroll)

				ui.ScrollView().TrackScroll(bodyScroll).Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
					s.Padding(16, 20, 28, 20),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Column().Style(
							s.Width(s.Fill),
							s.MaxWidth(theme.SettingsBodyMaxW),
							s.Gap(18),
						).Children(func() {
							// 按 (tab, searching) 切换页面，避免搜索或交互时无谓销毁重挂载整页。
							ui.DynamicOn(func() settingsPageKey {
								searching := strings.TrimSpace(proj.SettingsQuery.Get()) != ""
								if searching {
									return settingsPageKey{searching: true}
								}
								return settingsPageKey{tab: proj.SettingsTab.Get()}
							}, func(k settingsPageKey) {
								if k.searching {
									renderSettingsSearchResults(proj, dismissPopups)
									return
								}
								switch k.tab {
								case "appearance":
									renderAppearancePage(proj, dismissPopups)
								case "editor":
									renderCategorySettings(proj, "editor", dismissPopups)
								case "vault":
									renderCategorySettings(proj, "vault", dismissPopups)
								case "extensions":
									renderExtensionsPage(proj)
								case "shortcuts":
									renderShortcutsPage(proj)
								case "about":
									renderAboutPage()
								default:
									renderCategorySettings(proj, "general", dismissPopups)
								}
							})
						})
					})
				})
			})
		})
	}
}

func closeSettingsWindow(proj *Projection) {
	proj.Ctrl.Dispatch(app.SetSettingsOpenCmd{Open: false})
	if proj.Actions.CloseSettingsWindow != nil {
		proj.Actions.CloseSettingsWindow()
	}
}

func renderSettingsTopBar(proj *Projection, titleBar ui.Reader[ui.TitleBar], bodyScroll *ui.ScrollState) {
	c := ui.Current()
	ui.Row().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(12),
		s.BorderWidth(0, 0, 1, 0),
		s.Dynamic(func() s.Attr {
			tb := titleBar.Get()
			h := max(tb.Height, theme.SettingsHeaderH)
			rightPad := float32(18)
			if tb.Right > 0 {
				rightPad = max(rightPad, tb.Right+10)
			}
			// 对齐 Winc：滚动量为 0 时不显示顶栏底线，仅正文滚动后浮现。
			borderCol := s.Transparent
			if bodyScroll.Y() > 1 {
				borderCol = paletteOf(c).Separator
			}
			return s.Of(
				s.Height(h),
				s.Padding(0, rightPad, 0, 20),
				s.BorderColor(borderCol),
			)
		}),
	).Children(func() {
		// 左侧面包屑与中间空白原生可拖动窗口。
		ui.Row().DragWindow().Style(
			s.Grow(1),
			s.Height(s.Fill),
			s.Align(s.Center),
			s.Gap(6),
		).Children(func() {
			ui.Text("设置").Style(
				s.FontSize(theme.FontUIRegular),
				s.TextColor(s.Palette.TextMuted),
				s.NoWrap(true),
			)
			ui.Icon(theme.IconChevronRight.StaticSVG()).Style(
				s.Width(11),
				s.Height(11),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr { return s.TextColor(paletteOf(c).TextDim) }),
			)
			ui.Text(func() string {
				if strings.TrimSpace(proj.SettingsQuery.Get()) != "" {
					return "搜索结果"
				}
				return settingsCategoryTitle(proj.SettingsTab.Get())
			}).Style(
				s.FontSize(theme.FontUIRegular),
				s.FontWeight(s.Medium),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
			)
		})

		// 快捷键页在顶栏右侧嵌入独立搜索框（对齐 Winc keys.rs，窄窗叠加右侧系统控件时自动收缩避让）。
		ui.Show(func() bool {
			return strings.TrimSpace(proj.SettingsQuery.Get()) == "" && proj.SettingsTab.Get() == "shortcuts"
		}, func() {
			ui.Box().Style(s.Basis(220), s.MaxWidth(220), s.MinWidth(110), s.Shrink(1)).Children(func() {
				renderSettingsSearchBox(proj.ShortcutsQuery, "搜索快捷键", "搜索快捷键", nil)
			})
		})
	})
}

func renderSettingsSearchBox(
	query *ui.Signal[string],
	placeholder string,
	label string,
	ref *ui.Element,
) {
	c := ui.Current()
	// 复用 MyGo 原生 ui.SearchField：自带放大镜、清空按钮、Esc 先清字与 RoleSearch 语义。
	inp := ui.SearchField(query).
		Placeholder(placeholder).
		Label(label).
		FocusRing(false).
		Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Height(28),
			s.Padding(5, 24, 5, 28),
			s.Radius(theme.RadiusRow),
			s.BorderWidth(0),
			s.FontSize(theme.FontUIRegular),
			s.TextColor(s.Palette.Text),
			s.Dynamic(func() s.Attr {
				return s.Background(paletteOf(c).SelectedInactive)
			}),
		)
	if ref != nil {
		inp.Ref(ref)
	}
}

func renderSettingsNavItem(proj *Projection, item settingsNavItem) {
	c := ui.Current()
	hovered := ui.NewSignal(false)
	ui.ButtonBase().
		Label(item.label).
		OnHover(hovered.Set).
		OnClick(func() {
			proj.SettingsQuery.Set("")
			proj.Ctrl.Dispatch(app.SetSettingsOpenCmd{Open: true, Tab: item.id})
		}).
		Style(
			s.Width(s.Fill),
			s.Height(28),
			s.Padding(0, 10),
			s.Gap(8),
			s.Radius(theme.RadiusTab),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Dynamic(func() s.Attr {
				p := paletteOf(c)
				searching := strings.TrimSpace(proj.SettingsQuery.Get()) != ""
				if !searching && proj.SettingsTab.Get() == item.id {
					return s.Of(
						s.Background(p.SelectedInactive),
						s.TextColor(p.Text),
						s.Hover(s.Background(p.SelectedInactive)),
					)
				}
				return s.TextColor(p.Text)
			}),
		).
		Children(func() {
			item.icon.View(theme.IconOptions{
				Size:    14,
				Hovered: hovered,
				ColorFn: func() s.Color {
					p := paletteOf(c)
					searching := strings.TrimSpace(proj.SettingsQuery.Get()) != ""
					if !searching && proj.SettingsTab.Get() == item.id {
						return p.Text
					}
					if hovered.Get() {
						return p.Text
					}
					return p.TextMuted
				},
			})
			ui.Text(item.label).Style(s.FontSize(theme.FontUIRegular), s.NoWrap(true))
		})
}

func renderCategorySettings(proj *Projection, category string, dismissPopups ui.Reader[uint64]) {
	var sections []string
	grouped := make(map[string][]settingEntry)
	for _, entry := range settingEntries(dismissPopups) {
		if entry.category != category {
			continue
		}
		if _, ok := grouped[entry.section]; !ok {
			sections = append(sections, entry.section)
		}
		grouped[entry.section] = append(grouped[entry.section], entry)
	}
	for _, sec := range sections {
		rows := grouped[sec]
		settingsSection(sec, func() {
			for i, entry := range rows {
				if i > 0 {
					settingsDivider()
				}
				renderSettingEntryRow(proj, entry)
			}
		})
	}
}

func renderAppearancePage(proj *Projection, dismissPopups ui.Reader[uint64]) {
	entries := settingEntries(dismissPopups)
	var themeEntry settingEntry
	var fontEntries []settingEntry
	for _, e := range entries {
		if e.id == "appearance.theme" {
			themeEntry = e
		} else if e.category == "appearance" && e.section == "字体" {
			fontEntries = append(fontEntries, e)
		}
	}

	settingsSection("主题配色", func() {
		renderSettingEntryRow(proj, themeEntry)
		settingsDivider()
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(14, 14, 12, 14),
			s.Gap(18),
			s.Wrap(true),
		).Children(func() {
			renderThemePreviewCard(proj, "晴昼", config.ThemeDay, theme.Day)
			renderThemePreviewCard(proj, "宣纸", config.ThemePaper, theme.Paper)
			renderThemePreviewCard(proj, "夜岩", config.ThemeNight, theme.Night)
		})
	})

	settingsSection("字体", func() {
		for i, entry := range fontEntries {
			if i > 0 {
				settingsDivider()
			}
			renderSettingEntryRow(proj, entry)
		}
	})
}

func renderSettingsSearchResults(proj *Projection, dismissPopups ui.Reader[uint64]) {
	// 按归一化后的搜索词重建结果，避免输入末尾空格无谓销毁重挂载搜索结果中的下拉控件。
	ui.DynamicOn(func() string {
		return strings.ToLower(strings.TrimSpace(proj.SettingsQuery.Get()))
	}, func(q string) {
		rawQuery := strings.TrimSpace(proj.SettingsQuery.Peek())
		var (
			matchedSections []string
			grouped         = make(map[string][]settingEntry)
		)
		for _, entry := range settingEntries(dismissPopups) {
			hay := strings.ToLower(entry.title + " " + entry.desc + " " + entry.keywords + " " + entry.section + " " + settingsCategoryTitle(entry.category))
			if !strings.Contains(hay, q) {
				continue
			}
			sec := settingsCategoryTitle(entry.category) + " › " + entry.section
			if _, ok := grouped[sec]; !ok {
				matchedSections = append(matchedSections, sec)
			}
			grouped[sec] = append(grouped[sec], entry)
		}

		var matchedKeys []shortcutEntry
		for _, sc := range platformShortcuts() {
			hay := strings.ToLower(sc.action + " " + sc.keys + " " + sc.group + " 快捷键 shortcut key")
			if strings.Contains(hay, q) {
				matchedKeys = append(matchedKeys, sc)
			}
		}

		if len(matchedSections) == 0 && len(matchedKeys) == 0 {
			ui.Box().Style(s.Width(s.Fill), s.Padding(12, 4)).Children(func() {
				ui.Text(fmt.Sprintf("没有与「%s」匹配的设置项", rawQuery)).Style(
					s.FontSize(theme.FontUIRegular),
					s.TextColor(s.Palette.TextMuted),
				)
			})
			return
		}

		for _, sec := range matchedSections {
			rows := grouped[sec]
			settingsSection(sec, func() {
				for i, entry := range rows {
					if i > 0 {
						settingsDivider()
					}
					renderSettingEntryRow(proj, entry)
				}
			})
		}

		if len(matchedKeys) > 0 {
			settingsSection("快捷键", func() {
				for i, sc := range matchedKeys {
					if i > 0 {
						settingsDivider()
					}
					renderShortcutRow(sc)
				}
			})
		}
	})
}

func renderSettingEntryRow(proj *Projection, entry settingEntry) {
	c := ui.Current()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(11, 14),
		s.Gap(16),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			// 标题行锁定 16 DIP 高度：恢复默认按钮保持 22×22 舒适热区并沿文字视觉中心自然向留白溢出，
			// 显隐时不撑高行高、不引起标题与说明间距跳动（参考 Winc title.rs）。
			ui.Row().Style(s.Height(16), s.Align(s.Center), s.Gap(2)).Children(func() {
				ui.Text(entry.title).Style(
					s.FontSize(theme.FontUIRegular),
					s.TextColor(s.Palette.Text),
				)
				if entry.isModified != nil && entry.reset != nil {
					ui.Show(func() bool { return entry.isModified(proj) }, func() {
						resetHovered := ui.NewSignal(false)
						ui.ButtonBase().
							Label("恢复"+entry.title+"默认值").
							Tooltip("恢复默认").
							OnHover(resetHovered.Set).
							OnClick(func() { entry.reset(proj) }).
							Style(
								s.Width(22),
								s.Height(22),
								s.Radius(theme.RadiusRow),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
								s.Hover(s.Background(s.Palette.SurfaceHover)),
							).
							Children(func() {
								theme.IconRotateCcw.View(theme.IconOptions{
									Size:    12,
									Hovered: resetHovered,
									ColorFn: func() s.Color {
										if resetHovered.Get() {
											return s.Palette.Accent
										}
										return paletteOf(c).TextDim
									},
								})
							})
					})
				}
			})
			if entry.desc != "" {
				ui.Text(entry.desc).Style(
					s.FontSize(theme.FontUISmall),
					s.LineHeight(theme.LineUISmall),
					s.TextColor(s.Palette.TextMuted),
				)
			}
		})
		if entry.control != nil {
			entry.control(proj)
		}
	})
}

func renderAutoSaveSwitch(proj *Projection) {
	sig := ui.NewSignal(proj.AutoSave.Peek())
	ui.Watch(proj.AutoSave.Get, func(v, _ bool) {
		sig.Set(v)
	})
	ui.Switch(sig, "").
		Label("自动保存").
		OnChange(func() {
			proj.Ctrl.Dispatch(app.SetAutoSaveCmd{Enabled: sig.Peek()})
		})
}

func renderExtensionsPage(proj *Projection) {
	manifests := proj.Ctrl.ExtRegistry().Manifests()
	settingsSection("内置扩展清单", func() {
		if len(manifests) == 0 {
			ui.Box().Style(s.Padding(14, 14)).Children(func() {
				ui.Text("当前为基础窗口与控制流阶段，Markdown、Typst、阅读标注、画板与数据库等内置扩展将在后续步骤按需接入，未启用时零占位").Style(
					s.FontSize(theme.FontUIRegular),
					s.LineHeight(theme.LineUIRegular),
					s.TextColor(s.Palette.TextMuted),
				)
			})
			return
		}
		for i, m := range manifests {
			if i > 0 {
				settingsDivider()
			}
			status := "已启用"
			if !proj.Ctrl.ExtRegistry().IsEnabled(m.ID) {
				status = "未启用"
			}
			if m.Core {
				status += "（核心内置）"
			}
			renderSettingEntryRow(proj, settingEntry{
				title: m.Name,
				desc:  m.Description,
				control: func(_ *Projection) {
					ui.Text(status).Style(s.FontSize(theme.FontUISmall), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
				},
			})
		}
	})
}

func renderShortcutsPage(proj *Projection) {
	ui.Dynamic(func() {
		q := strings.ToLower(strings.TrimSpace(proj.ShortcutsQuery.Get()))
		var groups []string
		grouped := make(map[string][]shortcutEntry)
		for _, sc := range platformShortcuts() {
			if q != "" {
				hay := strings.ToLower(sc.action + " " + sc.keys + " " + sc.group)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			if _, ok := grouped[sc.group]; !ok {
				groups = append(groups, sc.group)
			}
			grouped[sc.group] = append(grouped[sc.group], sc)
		}
		if len(groups) == 0 {
			ui.Box().Style(s.Width(s.Fill), s.Padding(12, 4)).Children(func() {
				ui.Text("没有匹配的快捷键命令").Style(
					s.FontSize(theme.FontUIRegular),
					s.TextColor(s.Palette.TextMuted),
				)
			})
			return
		}
		for _, g := range groups {
			rows := grouped[g]
			settingsSection(g, func() {
				for i, sc := range rows {
					if i > 0 {
						settingsDivider()
					}
					renderShortcutRow(sc)
				}
			})
		}
	})
}

func renderShortcutRow(sc shortcutEntry) {
	c := ui.Current()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(10, 14),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Text(sc.action).Style(s.FontSize(theme.FontUIRegular), s.TextColor(s.Palette.Text))
		ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			for _, capText := range sc.caps {
				ui.Box().Style(
					s.MinWidth(22),
					s.Height(21),
					s.Padding(0, 6),
					s.Radius(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Dynamic(func() s.Attr {
						p := paletteOf(c)
						return s.Of(
							s.Background(p.Card),
							s.BorderWidth(1),
							s.BorderColor(p.Border),
						)
					}),
				).Children(func() {
					ui.Text(capText).Style(
						s.FontSize(theme.FontUISmall),
						s.TextColor(s.Palette.Text),
						s.NoWrap(true),
					)
				})
			}
		})
	})
}

func renderAboutPage() {
	c := ui.Current()
	// 居中产品头部（对齐 Winc about.rs）。
	ui.Column().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Padding(14, 0, 10, 0),
		s.Gap(8),
	).Children(func() {
		badgeHovered := ui.NewSignal(false)
		ui.Box().
			OnHover(badgeHovered.Set).
			Style(
				s.Width(52),
				s.Height(52),
				s.Radius(14),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					return s.Of(s.Background(p.TabFill), s.BorderWidth(1), s.BorderColor(p.Separator))
				}),
			).
			Children(func() {
				theme.IconVault.View(theme.IconOptions{
					Size:    26,
					Color:   s.Palette.Accent,
					Hovered: badgeHovered,
				})
			})
		ui.Text("Cella").Style(s.FontSize(18), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
		ui.ButtonBase().
			Label("复制版本信息").
			Tooltip("点击复制版本信息").
			OnClick(func() {
				c.WriteClipboard("Cella 0.0.1 (Go 1.27.5 · MyGo 1.0)")
				c.Toast("已复制版本信息")
			}).
			Style(
				s.Padding(2, 8),
				s.Radius(theme.RadiusRow),
				s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
			).
			Children(func() {
				ui.Text("版本 0.0.1").Style(s.FontSize(theme.FontUISmall))
			})
	})

	settingsSection("设计理念", func() {
		renderSettingEntryRow(nil, settingEntry{
			title: "本地优先与开放文件",
			desc:  "所有笔记、配置与工作区状态均以开放文本与标准 JSON 存储在本地知识库中，无云端绑定",
		})
		settingsDivider()
		renderSettingEntryRow(nil, settingEntry{
			title: "纯原生跨平台渲染",
			desc:  "基于 Go 1.27 与 MyGo 1.0 原生窗口与细粒度信号构建，零 Electron 与 WebView 开销",
		})
	})

	type ackItem struct {
		title string
		desc  string
		repo  string
		url   string
	}
	acks := []ackItem{
		{
			title: "MyGo",
			desc:  "跨平台纯原生 Go GUI 与文本渲染底层框架",
			repo:  "egoist/mygo",
			url:   "https://github.com/egoist/mygo",
		},
		{
			title: "Winc",
			desc:  "界面层次、双岛布局与编辑器交互参考",
			repo:  "DEEIX-AI/Winc",
			url:   "https://github.com/DEEIX-AI/Winc",
		},
		{
			title: "Kubai Icons",
			desc:  "线性图标集与微动效原语（MIT 许可）",
			repo:  "kubai087/kubai-icons",
			url:   "https://github.com/kubai087/kubai-icons",
		},
	}

	settingsSection("致谢", func() {
		for i, item := range acks {
			if i > 0 {
				settingsDivider()
			}
			renderSettingEntryRow(nil, settingEntry{
				title: item.title,
				desc:  item.desc,
				control: func(_ *Projection) {
					linkHovered := ui.NewSignal(false)
					ui.ButtonBase().
						Label("访问 "+item.title+" GitHub 主页").
						Tooltip(item.url).
						OnHover(linkHovered.Set).
						OnClick(func() {
							c.OpenURL(item.url)
						}).
						Style(
							s.Height(26),
							s.Padding(0, 8),
							s.Gap(4),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							s.TextColor(s.Palette.TextMuted),
							s.NoWrap(true),
							s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
							s.Pressed(s.Background(s.Palette.SurfacePressed)),
						).
						Children(func() {
							ui.Text(item.repo).Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
							theme.IconArrowUpRight.View(theme.IconOptions{
								Size:       12,
								Color:      s.Palette.TextMuted,
								HoverColor: s.Palette.Text,
								Hovered:    linkHovered,
							})
						})
				},
			})
		}
	})
}

// renderThemePreviewCard 用目标主题真实色板绘制微缩双岛窗口（参考 Winc settings/themes.rs）。
func renderThemePreviewCard(
	proj *Projection,
	name string,
	mode config.ThemeMode,
	sample theme.Palette,
) {
	c := ui.Current()
	isSelected := func() bool {
		return paletteOf(c).Card == sample.Card
	}

	ui.ButtonBase().
		Label(name+"主题预览").
		OnClick(func() {
			proj.Ctrl.Dispatch(app.SetThemeCmd{Mode: mode})
		}).
		Style(
			s.Direction(s.Vertical),
			s.Align(s.Center),
			s.Gap(6),
			s.Padding(0),
		).
		Children(func() {
			ui.Box().Style(
				s.Padding(2),
				s.Radius(theme.RadiusTab+2),
				s.BorderWidth(2),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					if isSelected() {
						return s.BorderColor(p.Accent)
					}
					return s.BorderColor(s.Transparent)
				}),
			).Children(func() {
				ui.Row().Style(
					s.Width(144),
					s.Height(82),
					s.Padding(5),
					s.Gap(5),
					s.Radius(theme.RadiusRow),
					s.Background(sample.Frame),
					s.BorderWidth(1),
					s.BorderColor(sample.PopupBorder),
				).Children(func() {
					ui.Column().Style(
						s.Width(38),
						s.Height(s.Fill),
						s.Radius(3.5),
						s.Background(sample.Card),
						s.Padding(5, 4),
						s.Gap(4),
					).Children(func() {
						ui.Row().Style(s.Gap(2.5), s.Padding(0, 0, 2, 0)).Children(func() {
							for range 3 {
								ui.Box().Style(s.Width(3.5), s.Height(3.5), s.Radius(1.75), s.Background(sample.TextDim))
							}
						})
						ui.Box().Style(s.Width(20), s.Height(2.5), s.Radius(1), s.Background(sample.TextMuted))
						ui.Box().Style(s.Width(s.Fill), s.Height(7), s.Radius(2), s.Background(sample.CurrentFile), s.Align(s.Center), s.Padding(0, 2.5)).Children(func() {
							ui.Box().Style(s.Width(18), s.Height(2.5), s.Radius(1), s.Background(sample.Text))
						})
						ui.Box().Style(s.Width(22), s.Height(2.5), s.Radius(1), s.Background(sample.TextMuted))
					})

					ui.Column().Style(
						s.Grow(1),
						s.Height(s.Fill),
						s.Radius(3.5),
						s.Background(sample.Card),
						s.Padding(5, 6),
						s.Gap(6),
					).Children(func() {
						ui.Box().Style(
							s.Width(36),
							s.Height(8),
							s.Radius(2.5),
							s.Background(sample.TabFill),
							s.Align(s.Center),
							s.Padding(0, 4),
						).Children(func() {
							ui.Box().Style(s.Width(20), s.Height(2.5), s.Radius(1), s.Background(sample.Text))
						})
						ui.Column().Style(s.Gap(4), s.Padding(2, 5, 0, 5)).Children(func() {
							ui.Box().Style(s.Width(36), s.Height(3.5), s.Radius(1.5), s.Background(sample.Text))
							ui.Box().Style(s.Width(64), s.Height(2.5), s.Radius(1), s.Background(sample.TextMuted))
							ui.Box().Style(s.Width(56), s.Height(2.5), s.Radius(1), s.Background(sample.TextMuted))
							ui.Box().Style(s.Width(40), s.Height(2.5), s.Radius(1), s.Background(sample.Accent))
						})
					})
				})
			})

			ui.Text(name).Style(
				s.FontSize(theme.FontUISmall),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					if isSelected() {
						return s.Of(s.TextColor(p.Text), s.FontWeight(s.Medium))
					}
					return s.TextColor(p.TextMuted)
				}),
			)
		})
}

// renderSegmentedControl 基于 MyGo 原生 SegmentedBase 实现带键盘方向键、无障碍单选组与柔和浮起态的分段控件。
func renderSegmentedControl(label string, labels []string, initial int, current func() int, onSelect func(int)) {
	c := ui.Current()
	selected := ui.NewSignal(initial)
	ui.Watch(current, func(v, _ int) {
		selected.Set(v)
	})

	seg := ui.SegmentedBase(selected)
	seg.Group.
		Label(label).
		OnChange(func() {
			onSelect(selected.Peek())
		}).
		Style(
			s.Padding(2),
			s.Gap(2),
			s.Radius(theme.RadiusTab),
			s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				return s.Background(paletteOf(c).SegmentTrack)
			}),
		).
		Children(func() {
			for i, optLabel := range labels {
				seg.Segment().
					Label(optLabel).
					Style(
						s.Height(24),
						s.Padding(0, 10),
						s.Radius(theme.RadiusRow),
						s.FontSize(theme.FontUISmall),
						s.NoWrap(true),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
						s.Dynamic(func() s.Attr {
							p := paletteOf(c)
							if selected.Get() == i {
								return s.Of(
									s.Background(p.SegmentRaised),
									s.BorderWidth(1),
									s.BorderColor(p.SegmentEdge),
									s.TextColor(p.Text),
									s.FontWeight(s.Medium),
									s.Hover(s.Background(p.SegmentRaised)),
								)
							}
							return s.Of(
								s.BorderWidth(1),
								s.BorderColor(s.Transparent),
								s.TextColor(p.TextMuted),
							)
						}),
					).
					Children(func() {
						ui.Text(optLabel)
					})
			}
		})
}

func settingsSection(title string, content func()) {
	c := ui.Current()
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		if title != "" {
			ui.Text(title).Style(
				s.FontSize(theme.FontUISmall),
				s.TextColor(s.Palette.TextMuted),
				s.Padding(0, 0, 0, 2),
			)
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Radius(theme.RadiusCard),
			s.Dynamic(func() s.Attr {
				return s.Background(paletteOf(c).GroupBg)
			}),
		).Children(content)
	})
}

func settingsDivider() {
	c := ui.Current()
	ui.Box().Style(s.Width(s.Fill), s.Padding(0, 14)).Children(func() {
		ui.Divider().Style(s.Dynamic(func() s.Attr {
			return s.Background(paletteOf(c).Separator)
		}))
	})
}

func settingsActionBtn(label string, onClick func()) {
	ui.Button(label).
		OnClick(onClick).
		Style(
			s.Height(26),
			s.Padding(0, 10),
			s.Radius(theme.RadiusRow),
			s.FontSize(theme.FontUISmall),
		)
}
