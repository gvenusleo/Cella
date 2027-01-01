// Package theme 集中定义 Cella 的设计 Token、三套护眼色板（晴昼 / 宣纸 / 夜岩）、
// 衍生色推导公式、核心几何常量与统一线性图标集（docs/ui.md 单一真相源）。
package theme

import "cella/internal/core/workspace"

// 核心几何常量（逻辑像素 DIP，详见 docs/ui.md §2.2）。
const (
	IslandMargin      float32 = workspace.DefaultIslandGap // 6 DIP
	IslandGap         float32 = workspace.DefaultIslandGap // 6 DIP
	RadiusIsland      float32 = 10
	TopBarHeight      float32 = 40
	TopLeftChromeH    float32 = IslandMargin + TopBarHeight // 46 DIP（顶部 6 DIP 边距 + 40 DIP 顶栏带）
	SidebarHeaderH    float32 = 32
	SidebarBtnSize    float32 = 28
	SidebarBtnGap     float32 = 8
	ButtonSmall       float32 = 24
	TabHeight         float32 = 26
	TabInset          float32 = 7 // (TopBarHeight - TabHeight) / 2
	TabWidthMin       float32 = 84
	TabWidthMax       float32 = 180
	TabGap            float32 = 4
	TabDividerH       float32 = 14
	RadiusTab         float32 = 8
	SidebarDefault    float32 = workspace.SidebarDefaultWidth
	SidebarMin        float32 = workspace.SidebarMinWidth
	SidebarMax        float32 = workspace.SidebarMaxWidth
	ContentMin        float32 = 360
	SplitPaneMin      float32 = workspace.MinSplitWidth
	SplitPaneMinH     float32 = workspace.MinSplitHeight
	InspectorDefault  float32 = workspace.InspectorDefaultWidth
	InspectorMin      float32 = workspace.InspectorMinWidth
	InspectorMax      float32 = workspace.InspectorMaxWidth
	TreeRowHeight     float32 = 24
	TreeIndent        float32 = 16
	RadiusRow         float32 = 6
	RadiusPopup       float32 = 10
	RadiusCard        float32 = 12
	RadiusSelection   float32 = 4
	ScrollbarThumb    float32 = 6
	SettingsWinW      int     = 800
	SettingsWinH      int     = 560
	SettingsMinW      int     = 640
	SettingsMinH      int     = 420
	SettingsNavW      float32 = 200
	SettingsHeaderH   float32 = 46
	SettingsBodyMaxW  float32 = 680
	SettingsLightX    float32 = 20
	SettingsLightY    float32 = 16
	PickerMaxW        float32 = 560
	OverlayEdgeMargin float32 = 24 // 浮层四周最小留白，min(max, win - 48)
	TrafficLightX     float32 = 20 // IslandMargin(6) + 14，与顶栏内边距齐平
	TrafficLightY     float32 = 19 // 垂直居中于 y = 6..46 的 40 DIP 顶栏带（center = 26）
	WindowMinW        int     = 720
	WindowMinH        int     = 480
	WindowDefaultW    int     = 1200
	WindowDefaultH    int     = 800
)

// 全应用基础字号与行高基准（docs/ui.md §4.2）。
const (
	FontUIRegular float32 = 13
	LineUIRegular float32 = 1.5
	FontUISmall   float32 = 12
	LineUISmall   float32 = 1.4
	FontInitials  float32 = 10
	FontProse     float32 = 16
	LineProse     float32 = 1.75
	FontMono      float32 = 14
	LineMono      float32 = 1.5
)
