// Command cella 启动 Cella 本地优先个人知识库桌面应用，负责组装纯 Go 控制器、
// MyGo 1.0 主窗口与独立设置窗口、原生应用菜单以及系统文件监听、废纸篓与退出桥接。
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"cella/internal/app"
	"cella/internal/ext/markdown"
	mdview "cella/internal/ext/markdown/view"
	"cella/internal/ui"
	"cella/internal/ui/theme"
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/plugins/automation"
	myui "github.com/egoist/mygo/ui"
)

type desktopHost struct {
	mu          sync.RWMutex
	win         *mygo.Window
	settingsWin *mygo.Window
	toast       func(string)
}

func (h *desktopHost) setWindow(w *mygo.Window) {
	h.mu.Lock()
	h.win = w
	h.mu.Unlock()
}

func (h *desktopHost) setSettingsWindow(w *mygo.Window) {
	h.mu.Lock()
	h.settingsWin = w
	h.mu.Unlock()
}

func (h *desktopHost) getSettingsWindow() *mygo.Window {
	h.mu.RLock()
	w := h.settingsWin
	h.mu.RUnlock()
	return w
}

func (h *desktopHost) Post(fn func()) {
	h.mu.RLock()
	w := h.win
	h.mu.RUnlock()
	if w == nil || w.IsDestroyed() {
		return
	}
	w.Update(fn)
}

func (h *desktopHost) TrashItem(absPath string) error {
	// 严禁在移入废纸篓失败时回退为永久删除（docs/architecture.md §3.4）。
	return mygo.Shell.TrashItem(absPath)
}

func (h *desktopHost) RevealItem(absPath string) error {
	return mygo.Shell.RevealItem(absPath)
}

func (h *desktopHost) WatchVault(ctx context.Context, root string, onBatch func(changes []app.WatchChange, rootRemoved bool)) error {
	watcher, err := mygo.WatchFiles(ctx, root, mygo.FileWatchOptions{
		Recursive: true,
		Debounce:  80 * time.Millisecond,
		MaxDelay:  400 * time.Millisecond,
		Ignore:    shouldIgnoreWatchPath,
	})
	if err != nil {
		return err
	}
	defer watcher.Close()

	for {
		events, err := watcher.Next(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if len(events) == 0 {
			continue
		}
		var (
			changes     []app.WatchChange
			rootRemoved bool
		)
		for _, ev := range events {
			if ev.Path == "." && ev.Op == mygo.FileRemove {
				rootRemoved = true
				continue
			}
			changes = append(changes, app.WatchChange{
				Op:      mapWatchOp(ev.Op),
				Path:    ev.Path,
				OldPath: ev.OldPath,
				IsDir:   ev.IsDir,
			})
		}
		if rootRemoved || len(changes) > 0 {
			onBatch(changes, rootRemoved)
		}
	}
}

func (h *desktopHost) OnCloseReady(quit bool) {
	if sw := h.getSettingsWindow(); sw != nil && !sw.IsDestroyed() {
		sw.Close()
	}
	if quit {
		mygo.App.Quit()
		return
	}
	h.mu.RLock()
	w := h.win
	h.mu.RUnlock()
	if w != nil && !w.IsDestroyed() {
		w.Close()
	}
}

func (h *desktopHost) OnToast(msg string) {
	h.mu.RLock()
	fn := h.toast
	h.mu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

func shouldIgnoreWatchPath(rel string, _ bool) bool {
	rel = strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
	switch {
	case rel == ".git" || strings.HasPrefix(rel, ".git/"):
		return true
	case rel == ".cella/state.json" || rel == ".cella/index.bin":
		return true
	case rel == ".cella/cache" || strings.HasPrefix(rel, ".cella/cache/"):
		return true
	case strings.Contains(rel, "/.cella-tmp-") || strings.HasPrefix(rel, ".cella-tmp-"):
		return true
	default:
		return false
	}
}

func mapWatchOp(op mygo.FileOp) app.WatchOp {
	switch op {
	case mygo.FileCreate:
		return app.WatchCreate
	case mygo.FileRemove:
		return app.WatchRemove
	case mygo.FileRename:
		return app.WatchRename
	default:
		return app.WatchWrite
	}
}

func main() {
	vaultFlag := flag.String("vault", "", "启动时直接打开指定知识库目录")
	flag.Parse()

	preferredVault := strings.TrimSpace(*vaultFlag)
	if preferredVault == "" {
		preferredVault = strings.TrimSpace(os.Getenv("CELLA_VAULT"))
	}

	mygo.App.SetLanguages("zh-Hans")

	host := &desktopHost{}
	ctrl := app.NewController(host, app.Options{})
	if err := ctrl.ExtRegistry().Register(markdown.NewExtension()); err != nil {
		log.Fatalf("注册 Markdown 核心扩展失败：%v", err)
	}
	if err := ctrl.ExtRegistry().Enable(context.Background(), markdown.ExtensionID); err != nil {
		log.Fatalf("激活 Markdown 核心扩展失败：%v", err)
	}
	views := ui.NewViewRegistry()
	views.RegisterDocView(markdown.DocKind, markdown.ExtensionID, mdview.NewRenderer())

	pickVault := func() {
		go func() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Title:             "选择或新建知识库文件夹",
				Directory:         true,
				CreateDirectories: true,
			})
			if err != nil || len(paths) == 0 {
				return
			}
			dir := paths[0]
			host.Post(func() {
				ctrl.Dispatch(app.OpenVaultCmd{Dir: dir})
			})
		}()
	}

	var proj *ui.Projection

	closeSettings := func() {
		if sw := host.getSettingsWindow(); sw != nil && !sw.IsDestroyed() {
			sw.Close()
		}
	}

	// 单实例独立原生设置窗口（带 macOS 红绿灯，对齐 Winc standalone 设置窗口）。
	openSettings := func(tab string) {
		if tab != "" {
			ctrl.Dispatch(app.SetSettingsOpenCmd{Open: true, Tab: tab})
		} else {
			ctrl.Dispatch(app.SetSettingsOpenCmd{Open: true})
		}
		if sw := host.getSettingsWindow(); sw != nil && !sw.IsDestroyed() {
			sw.Show()
			sw.Focus()
			return
		}
		sw := mygo.NewWindow(mygo.WindowOptions{
			Title:                "设置",
			Width:                theme.SettingsWinW,
			Height:               theme.SettingsWinH,
			MinWidth:             theme.SettingsMinW,
			MinHeight:            theme.SettingsMinH,
			StateKey:             "settings",
			TitleBarStyle:        mygo.TitleBarHidden,
			TitleBarHeight:       int(theme.SettingsHeaderH),
			TrafficLightPosition: &mygo.Point{X: int(theme.SettingsLightX), Y: int(theme.SettingsLightY)},
			Content:              myui.View(ui.NewSettingsView(proj)),
		})
		host.setSettingsWindow(sw)
		sw.OnClose(func(_ *mygo.CloseEvent) {
			if host.getSettingsWindow() == sw {
				host.setSettingsWindow(nil)
			}
			ctrl.Dispatch(app.SetSettingsOpenCmd{Open: false})
		})
	}

	proj = ui.NewProjection(ctrl, views, ui.Actions{
		PickVaultFolder:     pickVault,
		OpenSettingsWindow:  openSettings,
		CloseSettingsWindow: closeSettings,
	})

	var sessionEnding bool
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if e.SessionEnding {
			sessionEnding = true
		}
		if !ctrl.RequestQuit(e.SessionEnding) && !e.SessionEnding {
			e.PreventDefault()
		}
	})

	mygo.App.WhenReady(func() {
		// 主窗文档类菜单项统一经 host.Post（Window.Update）批处理，
		// 并在聚焦设置窗或主窗打开模态弹层时拦截，防止快捷键穿透误操作。
		runMainMenuAction := func(win *mygo.Window, fn func()) {
			if sw := host.getSettingsWindow(); sw != nil && win == sw {
				return
			}
			host.Post(func() {
				if !ctrl.VaultOpen() || proj.HasModalOverlay() {
					return
				}
				proj.DismissSidebarPopups()
				fn()
			})
		}

		// 统一检索卡片三模式允许在卡片已展开时互相热切，仅在确认框或文件操作弹窗打开时拦截。
		runPickerMenuAction := func(win *mygo.Window, mode ui.PickerMode) {
			if sw := host.getSettingsWindow(); sw != nil && win == sw {
				return
			}
			host.Post(func() {
				if !ctrl.VaultOpen() || proj.HasBlockingDialog() {
					return
				}
				proj.OpenPicker(mode)
			})
		}

		// 安装与 Winc 风格一致的 macOS / 跨平台原生应用菜单栏。
		mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
			{
				Label: "Cella",
				Submenu: []*mygo.MenuItem{
					{
						Label: "关于 Cella",
						Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
							host.Post(func() { openSettings("about") })
						},
					},
					mygo.Separator(),
					{
						Label:       "设置…",
						Accelerator: "CmdOrCtrl+,",
						Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
							host.Post(func() { openSettings("") })
						},
					},
					mygo.Separator(),
					{Role: mygo.RoleHide},
					{Role: mygo.RoleHideOthers},
					{Role: mygo.RoleUnhide},
					mygo.Separator(),
					{Role: mygo.RoleQuit},
				},
			},
			{
				Label: "文件",
				Submenu: []*mygo.MenuItem{
					{
						Label:       "新建笔记",
						Accelerator: "CmdOrCtrl+N",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								next := ctrl.NextAvailableNotePath("")
								ctrl.Dispatch(app.CreateDocCmd{DocPath: next})
							})
						},
					},
					{
						Label: "新建文件夹…",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.NewFolderParent.Set("")
								proj.NewFolderDraft.Set("")
								proj.NewFolderOpen.Set(true)
							})
						},
					},
					{
						Label:       "打开知识库…",
						Accelerator: "CmdOrCtrl+O",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if sw := host.getSettingsWindow(); sw != nil && win == sw {
								return
							}
							host.Post(func() {
								if proj.HasModalOverlay() {
									return
								}
								pickVault()
							})
						},
					},
					mygo.Separator(),
					{
						Label:       "保存",
						Accelerator: "CmdOrCtrl+S",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								ctrl.Dispatch(app.SaveDocCmd{})
							})
						},
					},
					mygo.Separator(),
					{
						Label:       "关闭",
						Accelerator: "CmdOrCtrl+W",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if sw := host.getSettingsWindow(); sw != nil && win == sw {
								closeSettings()
								return
							}
							runMainMenuAction(win, func() {
								ap := proj.ActivePane()
								if ap == nil {
									return
								}
								tabs := ap.Tabs.Peek()
								idx := ap.ActiveIdx.Peek()
								if idx >= 0 && idx < len(tabs) {
									ctrl.Dispatch(app.CloseTabCmd{
										PaneID: ap.ID,
										TabID:  tabs[idx].ID,
									})
								}
							})
						},
					},
				},
			},
			{Role: mygo.RoleEditMenu},
			{
				Label: "视图",
				Submenu: []*mygo.MenuItem{
					{
						Label:       "切换侧栏",
						Accelerator: "CmdOrCtrl+\\",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdToggleSidebar)
							})
						},
					},
					{
						Label:       "切换右侧检视抽屉",
						Accelerator: "CmdOrCtrl+Shift+\\",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdToggleInspector)
							})
						},
					},
					{
						Label:       "切换源码模式",
						Accelerator: "CmdOrCtrl+/",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdToggleSourceMode)
							})
						},
					},
					mygo.Separator(),
					{
						Label:       "向右拆分窗格",
						Accelerator: "CmdOrCtrl+D",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdSplitHorizontal)
							})
						},
					},
					{
						Label:       "向下拆分窗格",
						Accelerator: "CmdOrCtrl+Shift+D",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdSplitVertical)
							})
						},
					},
					{
						Label: "关闭当前窗格",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdClosePane)
							})
						},
					},
					mygo.Separator(),
					{
						Label:       "快速打开…",
						Accelerator: "CmdOrCtrl+P",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runPickerMenuAction(win, ui.PickerModeQuickOpen)
						},
					},
					{
						Label:       "全库全文检索…",
						Accelerator: "CmdOrCtrl+Shift+F",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runPickerMenuAction(win, ui.PickerModeSearch)
						},
					},
					{
						Label:       "命令面板…",
						Accelerator: "CmdOrCtrl+Shift+P",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runPickerMenuAction(win, ui.PickerModeCommands)
						},
					},
					mygo.Separator(),
					{
						Label:       "页内查找",
						Accelerator: "CmdOrCtrl+F",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							if sw := host.getSettingsWindow(); sw != nil && win == sw {
								host.Post(func() {
									proj.FocusSettingsSearchSeq.Set(proj.FocusSettingsSearchSeq.Peek() + 1)
								})
								return
							}
							runMainMenuAction(win, func() {
								proj.OpenFindInActivePane(false)
							})
						},
					},
					{
						Label:       "页内查找与替换",
						Accelerator: "CmdOrCtrl+Alt+F",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.OpenFindInActivePane(true)
							})
						},
					},
					{
						Label: "过滤文件树",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.OpenTreeFilter()
							})
						},
					},
					mygo.Separator(),
					{
						Label: "重建知识库索引",
						Click: func(_ *mygo.MenuItem, win *mygo.Window) {
							runMainMenuAction(win, func() {
								proj.RunCommand(app.CmdRebuildIndex)
							})
						},
					},
				},
			},
			{Role: mygo.RoleWindowMenu},
		}))

		var win *mygo.Window
		win = mygo.NewWindow(mygo.WindowOptions{
			Title:                "Cella",
			Width:                theme.WindowDefaultW,
			Height:               theme.WindowDefaultH,
			MinWidth:             theme.WindowMinW,
			MinHeight:            theme.WindowMinH,
			StateKey:             "main",
			TitleBarStyle:        mygo.TitleBarHidden,
			TitleBarHeight:       int(theme.TopLeftChromeH),
			TrafficLightPosition: &mygo.Point{X: int(theme.TrafficLightX), Y: int(theme.TrafficLightY)},
			Content: myui.View(func() {
				c := myui.Current()
				host.mu.Lock()
				host.toast = func(msg string) { c.Toast(msg) }
				host.mu.Unlock()
				myui.OnCleanup(func() {
					host.mu.Lock()
					host.toast = nil
					host.mu.Unlock()
				})
				ui.NewShell(proj)()
			}),
		})
		host.setWindow(win)

		win.OnClose(func(e *mygo.CloseEvent) {
			if !ctrl.RequestCloseWindow(sessionEnding) && !sessionEnding {
				e.PreventDefault()
				return
			}
			closeSettings()
		})

		ctrl.TryOpenInitialVault(preferredVault)
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
