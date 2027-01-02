package theme

import (
	"time"

	"cella/internal/core/config"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Palette 保存 Cella 单套主题的全部基础与衍生语义色，禁止业务视图散落裸十六进制色值。
type Palette struct {
	Dark bool

	// 基础表面与前景 Token（docs/ui.md §3.2）
	Frame      s.Color
	Card       s.Color
	Popup      s.Color
	Text       s.Color
	TextMuted  s.Color
	TextDim    s.Color
	Accent     s.Color
	AccentFill s.Color
	Selection  s.Color
	Error      s.Color
	Warning    s.Color

	// 统一公式推导的交互与结构色（docs/ui.md §3.3，参考 Winc 层次阶梯）
	GroupBg           s.Color
	Separator         s.Color
	Border            s.Color
	PopupBorder       s.Color
	Hover             s.Color
	Pressed           s.Color
	Selected          s.Color
	SelectedInactive  s.Color
	SelectedUnfocused s.Color
	SelectionInactive s.Color
	CurrentFile       s.Color
	SearchMatch       s.Color
	SearchCurrent     s.Color
	LinkUnresolved    s.Color
	LinkBroken        s.Color
	TabFill           s.Color
	TabDivider        s.Color
	SegmentTrack      s.Color
	SegmentRaised     s.Color
	SegmentEdge       s.Color
	AccentText        s.Color
	AccentHover       s.Color
	AccentPressed     s.Color
	BannerErrorBg     s.Color
	BannerWarnBg      s.Color
	Shadow            s.Color
	FileIconMd        s.Color
	FileIconPlain     s.Color
	MdBorder          s.Color
	CodeBg            s.Color
	CodeInlineBg      s.Color
	QuoteBar          s.Color
	TableHeaderBg     s.Color
	TableFrame        s.Color
	TableLine         s.Color
	Caret             s.Color
	AlertNote         s.Color
	AlertTip          s.Color
	AlertImportant    s.Color
	AlertWarning      s.Color
	AlertCaution      s.Color
}

// PaletteKey 将 Cella Palette 挂载到 *ui.Theme，便于自绘与嵌套组件统一读取。
var PaletteKey = ui.NewThemeKey[Palette]()

var (
	// Day 是默认浅色主题「晴昼」。
	Day = derivePalette(Palette{
		Dark:       false,
		Frame:      s.Hex("#E9EBEF"),
		Card:       s.Hex("#FBFBFC"),
		Popup:      s.Hex("#FFFFFF"),
		Text:       s.Hex("#24272E"),
		TextMuted:  s.Hex("#5C6370"),
		TextDim:    s.Hex("#9AA0AB"),
		Accent:     s.Hex("#2B66D2"),
		AccentFill: s.Hex("#2B66D2"),
		Selection:  s.Hex("#C9DCFA"),
		Error:      s.Hex("#C2373A"),
		Warning:    s.Hex("#9A6200"),
	})

	// Paper 是暖纸调浅色主题「宣纸」。
	Paper = derivePalette(Palette{
		Dark:       false,
		Frame:      s.Hex("#EAE6DE"),
		Card:       s.Hex("#F7F4EE"),
		Popup:      s.Hex("#FCFAF6"),
		Text:       s.Hex("#2A2824"),
		TextMuted:  s.Hex("#5F5A52"),
		TextDim:    s.Hex("#9C968C"),
		Accent:     s.Hex("#2A62C8"),
		AccentFill: s.Hex("#2A62C8"),
		Selection:  s.Hex("#D6E0EE"),
		Error:      s.Hex("#BB3434"),
		Warning:    s.Hex("#935C00"),
	})

	// Night 是默认深色主题「夜岩」。
	Night = derivePalette(Palette{
		Dark:       true,
		Frame:      s.Hex("#15171C"),
		Card:       s.Hex("#1B1E24"),
		Popup:      s.Hex("#23272E"),
		Text:       s.Hex("#D4D8DF"),
		TextMuted:  s.Hex("#959CA8"),
		TextDim:    s.Hex("#656C78"),
		Accent:     s.Hex("#78AEF2"),
		AccentFill: s.Hex("#3D6FC4"),
		Selection:  s.Hex("#2C4468"),
		Error:      s.Hex("#F07F7F"),
		Warning:    s.Hex("#E2BA6A"),
	})
)

// Resolve 根据配置主题模式与系统深浅色返回对应的 Cella 语义色板。
func Resolve(mode config.ThemeMode, systemDark bool) Palette {
	switch mode.ResolvedTheme() {
	case config.ThemeDay:
		return Day
	case config.ThemePaper:
		return Paper
	case config.ThemeNight:
		return Night
	default:
		if systemDark {
			return Night
		}
		return Day
	}
}

// Of 从 *ui.Theme 取出挂载的 Cella Palette；缺失时按深浅色安全回退。
func Of(t *ui.Theme) Palette {
	if t != nil {
		if p, ok := PaletteKey.Lookup(t); ok {
			return p
		}
		if t.Dark {
			return Night
		}
	}
	return Day
}

// ToUITheme 将 Cella Palette 映射为 MyGo 1.0 *ui.Theme 并挂载完整 Palette。
func (p Palette) ToUITheme(uiFont string) *ui.Theme {
	var base *ui.Theme
	if p.Dark {
		base = ui.DarkTheme()
	} else {
		base = ui.LightTheme()
	}
	t := *base
	t.Dark = p.Dark
	t.Background = p.Frame
	t.Surface = p.Card
	t.SurfaceHover = p.Hover
	t.SurfacePressed = p.Pressed
	t.Border = p.Border
	t.BorderStrong = p.Card.Mix(p.Text, 0.18)
	t.Text = p.Text
	t.TextMuted = p.TextMuted
	t.Accent = p.AccentFill
	t.AccentHover = p.AccentHover
	t.AccentPressed = p.AccentPressed
	t.AccentText = p.AccentText
	t.Danger = p.Error
	t.Warning = p.Warning
	t.Selection = p.Selection
	t.Focus = p.Accent
	t.FocusRingWidth = 1.5
	t.FocusRingOffset = 1
	t.Radius = RadiusRow
	t.FontSize = FontUIRegular
	t.Font = uiFont
	t.TooltipDelay = 450 * time.Millisecond
	t.ScrollbarWidth = ScrollbarThumb
	t.Scrollbar = p.TextMuted.Alpha(0.24)
	t.MenuHighlight = p.Hover
	t.MenuHighlightText = p.Text
	return PaletteKey.With(&t, p)
}

func derivePalette(p Palette) Palette {
	white := s.Hex("#FFFFFF")
	black := s.Hex("#000000")
	p.AccentText = white

	if !p.Dark {
		// 参照 Winc 透明叠层语义（ink.alpha），确保交互底色与分隔线在 Card / GroupBg / Popup 上对比度一致。
		p.GroupBg = p.Card.Mix(black, 0.03)
		p.Separator = black.Alpha(0.07)
		p.Border = black.Alpha(0.09)
		p.PopupBorder = black.Alpha(0.08)
		p.Hover = black.Alpha(0.045)
		p.Pressed = black.Alpha(0.085)
		p.Selected = p.AccentFill.Alpha(0.16)
		p.SelectedInactive = black.Alpha(0.07)
		p.SelectedUnfocused = p.AccentFill.Alpha(0.08)
		p.SelectionInactive = p.Selection.Mix(black.Mix(p.Card, 0.92), 0.70)
		p.CurrentFile = black.Alpha(0.07)
		p.SearchMatch = s.Hex("#F5C542").Alpha(0.24)
		p.SearchCurrent = s.Hex("#FF9F1C").Alpha(0.58)
		p.LinkUnresolved = p.Accent.Alpha(0.72)
		p.LinkBroken = p.Warning.Mix(p.Error, 0.30)
		p.TabFill = p.AccentFill.Alpha(0.10)
		p.TabDivider = black.Alpha(0.10)
		p.SegmentTrack = black.Alpha(0.055)
		p.SegmentRaised = white
		p.SegmentEdge = black.Alpha(0.08)
		p.AccentHover = p.AccentFill.Mix(black, 0.10)
		p.AccentPressed = p.AccentFill.Mix(black, 0.18)
		p.BannerErrorBg = p.Error.Alpha(0.09)
		p.BannerWarnBg = p.Warning.Alpha(0.10)
		p.Shadow = s.RGBA(0, 0, 0, 0.14)
		p.FileIconMd = s.Hex("#3E70B8")
		p.FileIconPlain = p.TextMuted
		// 以下 Markdown 排印与警示色严格对齐 Winc（winc-typeset/src/lib.rs & winc-theme）。
		p.MdBorder = p.Text.Alpha(0.16)
		p.CodeBg = p.Text.Alpha(0.04)
		p.CodeInlineBg = p.Text.Alpha(0.08)
		p.QuoteBar = p.MdBorder
		p.TableHeaderBg = p.Text.Alpha(0.04)
		p.TableFrame = p.Text.Alpha(0.11)
		p.TableLine = p.Text.Alpha(0.07)
		p.Caret = black
		p.AlertNote = s.Hex("#0969DA")
		p.AlertTip = s.Hex("#1A7F37")
		p.AlertImportant = s.Hex("#8250DF")
		p.AlertWarning = s.Hex("#9A6700")
		p.AlertCaution = s.Hex("#D1242F")
		return p
	}

	p.GroupBg = p.Card.Mix(white, 0.035)
	p.Separator = white.Alpha(0.07)
	p.Border = white.Alpha(0.09)
	p.PopupBorder = white.Alpha(0.10)
	p.Hover = white.Alpha(0.055)
	p.Pressed = white.Alpha(0.095)
	p.Selected = p.AccentFill.Alpha(0.32)
	p.SelectedInactive = white.Alpha(0.10)
	p.SelectedUnfocused = p.AccentFill.Alpha(0.16)
	p.SelectionInactive = p.Selection.Mix(white.Mix(p.Card, 0.88), 0.70)
	p.CurrentFile = white.Alpha(0.08)
	p.SearchMatch = s.Hex("#E8B34A").Alpha(0.20)
	p.SearchCurrent = s.Hex("#FF9F1C").Alpha(0.48)
	p.LinkUnresolved = p.Accent.Alpha(0.74)
	p.LinkBroken = p.Warning.Mix(p.Error, 0.30)
	p.TabFill = p.AccentFill.Alpha(0.24)
	p.TabDivider = white.Alpha(0.08)
	p.SegmentTrack = white.Alpha(0.06)
	p.SegmentRaised = white.Alpha(0.12)
	p.SegmentEdge = white.Alpha(0.12)
	p.AccentHover = p.AccentFill.Mix(white, 0.10)
	p.AccentPressed = p.AccentFill.Mix(white, 0.18)
	p.BannerErrorBg = p.Error.Alpha(0.14)
	p.BannerWarnBg = p.Warning.Alpha(0.14)
	p.Shadow = s.RGBA(0, 0, 0, 0.45)
	p.FileIconMd = s.Hex("#78AEF2")
	p.FileIconPlain = p.TextMuted
	p.MdBorder = p.Text.Alpha(0.20)
	p.CodeBg = p.Text.Alpha(0.05)
	p.CodeInlineBg = p.Text.Alpha(0.12)
	p.QuoteBar = p.MdBorder
	p.TableHeaderBg = p.Text.Alpha(0.06)
	p.TableFrame = p.Text.Alpha(0.14)
	p.TableLine = p.Text.Alpha(0.09)
	p.Caret = white.Mix(p.Text, 0.40)
	p.AlertNote = s.Hex("#4493F8")
	p.AlertTip = s.Hex("#3FB950")
	p.AlertImportant = s.Hex("#AB7DF8")
	p.AlertWarning = s.Hex("#D29922")
	p.AlertCaution = s.Hex("#F85149")
	return p
}
