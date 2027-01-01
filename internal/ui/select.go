package ui

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	selectTriggerW float32 = 204
	selectPopupW   float32 = 256
	selectMaxListH float32 = 250
)

type selectOption struct {
	Value   string // 持久化值（空串通常代表默认回退项）
	Label   string // 展示名称
	Badge   string // 可选右侧弱化标记（如 "等宽" / "未安装"）
	Warning bool   // 标记是否以警示色渲染（如跨设备同步的缺失字体）
}

type searchableSelectConfig struct {
	Label        string
	Placeholder  string
	SearchPrompt string
	EmptyText    string
	LoadingText  string
	Value        ui.Reader[string]
	Options      ui.Reader[[]selectOption]
	Loading      ui.Reader[bool]
	DismissSeq   ui.Reader[uint64]
	OnSelect     func(value string)
}

var (
	sysFontsMu      sync.Mutex
	sysFontsLoaded  bool
	sysFontsLoading bool
	sysFontsCache   []ui.FontFamily
	sysFontsWaiters []func([]ui.FontFamily)
)

// prefetchSystemFonts 在后台一次性枚举并缓存系统已安装字体族，避免首次点击字体下拉时阻塞主线程。
func prefetchSystemFonts() {
	sysFontsMu.Lock()
	if sysFontsLoaded || sysFontsLoading {
		sysFontsMu.Unlock()
		return
	}
	sysFontsLoading = true
	sysFontsMu.Unlock()

	go func() {
		list := ui.FontFamilies()
		sysFontsMu.Lock()
		sysFontsCache = list
		sysFontsLoaded = true
		sysFontsLoading = false
		waiters := sysFontsWaiters
		sysFontsWaiters = nil
		sysFontsMu.Unlock()

		for _, notify := range waiters {
			notify(list)
		}
	}()
}

// useSystemFonts 返回响应式的系统字体列表与加载态信号；组件卸载后跳过回传，避免向已卸载视图投递。
func useSystemFonts(c *ui.Context) (*ui.Signal[[]ui.FontFamily], *ui.Signal[bool]) {
	sysFontsMu.Lock()
	if sysFontsLoaded {
		cached := sysFontsCache
		sysFontsMu.Unlock()
		return ui.NewSignalFunc(cached, slices.Equal), ui.NewSignal(false)
	}

	fonts := ui.NewSignalFunc([]ui.FontFamily(nil), slices.Equal)
	loading := ui.NewSignal(true)
	alive := new(atomic.Bool)
	alive.Store(true)

	sysFontsWaiters = append(sysFontsWaiters, func(list []ui.FontFamily) {
		if !alive.Load() {
			return
		}
		c.Post(func() {
			if !alive.Load() {
				return
			}
			fonts.Set(list)
			loading.Set(false)
		})
	})
	needStart := !sysFontsLoading
	sysFontsMu.Unlock()

	ui.OnCleanup(func() {
		alive.Store(false)
	})
	if needStart {
		prefetchSystemFonts()
	}
	return fonts, loading
}

// renderFontSelect 渲染字体设置专用的自定义置顶搜索下拉组件，支持后台字体加载、
// 等宽字体置顶排序（preferMono）以及跨设备同步缺失字体的无损保留。
func renderFontSelect(
	sig *ui.Signal[string],
	defaultLabel string,
	label string,
	preferMono bool,
	dismissSeq ui.Reader[uint64],
	apply func(string),
) {
	c := ui.Current()
	families, loading := useSystemFonts(c)

	// 规范化展示与匹配值：去除首尾空白并按忽略大小写对齐已安装规范字族名，
	// 防止手改或跨平台同步的 config.json 出现空白行或重复「未安装」条目，同时不改写原配置。
	resolvedVal := ui.NewMemo(func() string {
		return resolveFontValue(families.Get(), sig.Get())
	})

	options := ui.NewMemoFunc(func() []selectOption {
		return buildFontOptions(families.Get(), resolvedVal.Get(), defaultLabel, preferMono, loading.Get())
	}, slices.Equal)

	renderSearchableSelect(searchableSelectConfig{
		Label:        label,
		Placeholder:  defaultLabel,
		SearchPrompt: "搜索字体…",
		EmptyText:    "未找到匹配的字体",
		LoadingText:  "正在加载系统字体…",
		Value:        resolvedVal,
		Options:      options,
		Loading:      loading,
		DismissSeq:   dismissSeq,
		OnSelect:     apply,
	})
}

func resolveFontValue(families []ui.FontFamily, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, f := range families {
		if strings.EqualFold(f.Name, trimmed) {
			return f.Name
		}
	}
	return trimmed
}

func buildFontOptions(
	families []ui.FontFamily,
	current string,
	defaultLabel string,
	preferMono bool,
	loading bool,
) []selectOption {
	out := make([]selectOption, 0, len(families)+2)
	out = append(out, selectOption{Value: "", Label: defaultLabel})

	hasCurrent := current == ""
	for _, f := range families {
		if strings.EqualFold(f.Name, current) {
			hasCurrent = true
			break
		}
	}
	if !hasCurrent {
		badge := ""
		warn := false
		if !loading {
			badge = "未安装"
			warn = true
		}
		out = append(out, selectOption{
			Value:   current,
			Label:   current,
			Badge:   badge,
			Warning: warn,
		})
	}

	seen := make(map[string]struct{}, len(families)+1)
	if !hasCurrent {
		seen[strings.ToLower(current)] = struct{}{}
	}
	appendFamily := func(f ui.FontFamily, badge string) {
		if f.Name == "" {
			return
		}
		key := strings.ToLower(f.Name)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, selectOption{
			Value: f.Name,
			Label: f.Name,
			Badge: badge,
		})
	}

	if preferMono {
		for _, f := range families {
			if f.Monospaced {
				appendFamily(f, "等宽")
			}
		}
		for _, f := range families {
			if !f.Monospaced {
				appendFamily(f, "")
			}
		}
		return out
	}

	for _, f := range families {
		appendFamily(f, "")
	}
	return out
}

// popupSurfaceAttr 返回所有自定义弹层（搜索下拉、知识库切换、更多操作菜单）统一的卡片表面样式。
func popupSurfaceAttr(c *ui.Context) s.Attr {
	p := paletteOf(c)
	return s.Of(
		s.Background(p.Popup),
		s.BorderWidth(1),
		s.BorderColor(p.PopupBorder),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: p.Shadow}),
	)
}

// popupOptionRowAttr 返回弹层选项行统一的背景态：选中/光标高亮行使用中性浅灰 CurrentFile，
// 其余行保持透明底并在悬停时呈现 SurfaceHover（与文件树、设置导航保持同一静室视觉语言）。
func popupOptionRowAttr(c *ui.Context, activePill bool) s.Attr {
	if !activePill {
		return s.Attr{}
	}
	bg := paletteOf(c).CurrentFile
	return s.Of(s.Background(bg), s.Hover(s.Background(bg)))
}

// popupOptionLabelAttr 返回弹层选项主文字统一样式：当前已生效项以 Accent 强调色 + Medium 字重标示，
// 与中性灰底的光标高亮天然正交，主文字在晴昼/宣纸/夜岩三套主题下均满足 WCAG AA 对比度。
func popupOptionLabelAttr(c *ui.Context, isCurrent bool) s.Attr {
	p := paletteOf(c)
	if isCurrent {
		return s.Of(s.TextColor(p.Accent), s.FontWeight(s.Medium))
	}
	return s.TextColor(p.Text)
}

// renderSearchableSelect 渲染 Cella 风格的自定义下拉选择器：
// 触发器为纯按钮（不可在框内输入），点击后以 PopoverBase 展开带固定置顶搜索栏与虚拟化列表的浮层。
func renderSearchableSelect(cfg searchableSelectConfig) {
	c := ui.Current()
	open := ui.NewSignal(false)

	if cfg.DismissSeq != nil {
		ui.Watch(cfg.DismissSeq.Get, func(seq, prev uint64) {
			if seq != prev && open.Peek() {
				open.Set(false)
			}
		})
	}

	displayLabel := func() string {
		val := cfg.Value.Get()
		opts := cfg.Options.Get()
		if idx := slices.IndexFunc(opts, func(it selectOption) bool { return it.Value == val }); idx >= 0 {
			return opts[idx].Label
		}
		if val == "" {
			return cfg.Placeholder
		}
		return val
	}

	trigger := ui.ButtonBase().
		Role(ui.RolePopUpButton).
		Label(cfg.Label).
		Value(displayLabel).
		TooltipTruncated().
		OnClick(func() {
			open.Set(!open.Peek())
		}).
		OnKey(func(ev ui.KeyEvent) bool {
			if !open.Peek() && ev.Mods == 0 && (ev.Key == ui.KeyDown || ev.Key == ui.KeyUp) {
				open.Set(true)
				return true
			}
			return false
		}).
		Style(
			s.Width(selectTriggerW),
			s.Height(28),
			s.Padding(0, 8, 0, 10),
			s.Gap(6),
			s.Radius(theme.RadiusRow),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				p := paletteOf(c)
				if open.Get() {
					return s.Of(
						s.Background(s.Palette.Surface),
						s.BorderColor(p.Accent),
						s.Hover(s.Background(s.Palette.Surface), s.BorderColor(p.Accent)),
					)
				}
				return s.Of(
					s.Background(s.Palette.Surface),
					s.BorderColor(s.Palette.Border),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.BorderStrong)),
					s.Pressed(s.Background(s.Palette.SurfacePressed)),
				)
			}),
		).
		Children(func() {
			ui.Text(displayLabel).Style(
				s.FontSize(theme.FontUIRegular),
				s.SingleLine(true),
				s.Grow(1),
				s.MinWidth(0),
				s.TextColor(s.Palette.Text),
			)
			ui.Icon(theme.IconChevronsUpDown.StaticSVG()).Style(
				s.Width(12),
				s.Height(12),
				s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true),
			)
		})

	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		renderSearchableSelectPopup(c, panel, cfg, open)
	}, ui.Placement{
		Side:           ui.SideBottom,
		Align:          s.End,
		Offset:         4,
		SwallowOutside: true,
	})
}

func renderSearchableSelectPopup(
	c *ui.Context,
	panel ui.Element,
	cfg searchableSelectConfig,
	open *ui.Signal[bool],
) {
	query := ui.NewSignal("")
	highlighted := ui.NewSignal(cfg.Value.Peek())
	var (
		listEl          *ui.ListElement[selectOption, string]
		searchInputEl   ui.Element
		initialScrolled bool
	)

	filtered := ui.NewMemoFunc(func() []selectOption {
		return filterSelectOptions(cfg.Options.Get(), query.Get())
	}, slices.Equal)

	highlightIndex := func(list []selectOption) int {
		cur := highlighted.Peek()
		return slices.IndexFunc(list, func(it selectOption) bool { return it.Value == cur })
	}

	moveHighlight := func(idx int, align s.Alignment) bool {
		list := filtered.Peek()
		if len(list) == 0 {
			highlighted.Set("")
			return false
		}
		if idx < 0 || idx >= len(list) {
			idx = 0
		}
		highlighted.Set(list[idx].Value)
		if listEl != nil && listEl.Valid() {
			listEl.ScrollTo(idx, align)
			return true
		}
		return false
	}

	commit := func(val string) {
		open.Set(false)
		if cfg.OnSelect != nil {
			cfg.OnSelect(val)
		}
	}

	type selectWatchState struct {
		query   string
		loading bool
		list    []selectOption
	}
	ui.WatchFunc(func() selectWatchState {
		loading := cfg.Loading != nil && cfg.Loading.Get()
		return selectWatchState{
			query:   strings.TrimSpace(query.Get()),
			loading: loading,
			list:    filtered.Get(),
		}
	}, func(cur, prev selectWatchState) {
		if len(cur.list) == 0 {
			highlighted.Set("")
			return
		}
		if cur.query != prev.query {
			initialScrolled = true
			moveHighlight(0, s.Start)
			return
		}
		// 首次展开或异步字体到达后优先居中定位当前已生效项；仅在 listEl 实际完成滚动后才锁定 initialScrolled。
		if idx := highlightIndex(cur.list); idx >= 0 {
			if !initialScrolled && !cur.loading && moveHighlight(idx, s.Center) {
				initialScrolled = true
			}
			return
		}
		if curIdx := slices.IndexFunc(cur.list, func(it selectOption) bool { return it.Value == cfg.Value.Peek() }); curIdx >= 0 {
			if moveHighlight(curIdx, s.Center) && !cur.loading {
				initialScrolled = true
			}
			return
		}
		moveHighlight(0, s.Start)
	}, func(a, b selectWatchState) bool {
		return a.query == b.query && a.loading == b.loading && slices.Equal(a.list, b.list)
	})

	// 直接以 panel 作为纵向弹层容器（不套冗余 Column），确保窗口受限时列表随面板高度同步收缩、不裁切末行。
	panel.Style(
		s.Direction(s.Vertical),
		s.Width(selectPopupW),
		s.Padding(0),
		s.Radius(theme.RadiusPopup),
		s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			return popupSurfaceAttr(c)
		}),
	)

	// 菜单内置顶搜索栏：固定 36 DIP 且不可收缩，点击留白区域自动将焦点交回输入框。
	ui.Row().
		OnClick(func() {
			if searchInputEl.Valid() {
				searchInputEl.Focus()
			}
		}).
		Style(
			s.Width(s.Fill),
			s.Height(36),
			s.NoShrink(true),
			s.Padding(0, 8, 0, 10),
			s.Gap(6),
			s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0),
			s.Dynamic(func() s.Attr {
				return s.BorderColor(paletteOf(c).Separator)
			}),
		).
		Children(func() {
			ui.Icon(theme.IconSearch.StaticSVG()).KeepFocus().Style(
				s.Width(13),
				s.Height(13),
				s.NoShrink(true),
				s.Dynamic(func() s.Attr { return s.TextColor(paletteOf(c).TextDim) }),
			)
			ui.TextInput(query).
				Placeholder(cfg.SearchPrompt).
				OnSubmit(func() {
					list := filtered.Peek()
					if len(list) == 0 {
						return
					}
					idx := highlightIndex(list)
					if idx < 0 {
						idx = 0
					}
					commit(list[idx].Value)
				}).
				Ref(&searchInputEl).
				Label(cfg.Label+"搜索").
				FocusRing(false).
				AutoFocus().
				OnKey(func(ev ui.KeyEvent) bool {
					if ev.Key == ui.KeyTab {
						open.Set(false)
						return true
					}
					if ev.Key == ui.KeyEscape && ev.Mods == 0 {
						if ev.Repeat {
							return true
						}
						if query.Peek() != "" {
							query.Set("")
							return true
						}
						open.Set(false)
						return true
					}
					if ev.Mods != 0 {
						return false
					}
					list := filtered.Peek()
					if len(list) == 0 {
						return false
					}
					switch ev.Key {
					case ui.KeyDown:
						idx := highlightIndex(list)
						next := 0
						if idx >= 0 {
							next = (idx + 1) % len(list)
						}
						moveHighlight(next, 0)
						return true
					case ui.KeyUp:
						idx := highlightIndex(list)
						next := len(list) - 1
						if idx >= 0 {
							next = (idx - 1 + len(list)) % len(list)
						}
						moveHighlight(next, 0)
						return true
					}
					return false
				}).
				Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(26),
					s.Padding(0),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.FontSize(theme.FontUIRegular),
					s.TextColor(s.Palette.Text),
				)
			ui.Show(func() bool { return query.Get() != "" }, func() {
				ui.ButtonBase().
					KeepFocus().
					TabStop(false).
					Label("清空搜索").
					OnClick(func() {
						query.Set("")
					}).
					Style(
						s.Width(18),
						s.Height(18),
						s.Radius(theme.RadiusRow),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
						s.TextColor(s.Palette.TextMuted),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					).
					Children(func() {
						ui.Icon(theme.IconClose.StaticSVG()).Style(s.Width(11), s.Height(11))
					})
			})
		})

	// 虚拟化选项列表：外包可收缩 KeepFocus 容器提供固定 4 DIP 上下留白，避免受钳制时底部行被裁切且点击边缘不丢焦。
	ui.Show(func() bool { return len(filtered.Get()) > 0 }, func() {
		ui.Box().
			KeepFocus().
			Style(
				s.Direction(s.Vertical),
				s.Width(s.Fill),
				s.MinHeight(0),
				s.Shrink(1),
				s.Overflow(s.Clip),
				s.Padding(4, 0),
			).
			Children(func() {
				listEl = ui.List(
					filtered,
					func(it selectOption) string { return it.Value },
					func(it selectOption, r ui.ListRow) {
						isCurrent := func() bool { return cfg.Value.Get() == it.Value }
						r.Element().OnClick(func() {
							commit(it.Value)
						})
						ui.Row().Style(
							s.Width(s.Fill),
							s.Height(28),
							s.Padding(0, 8),
							s.Gap(6),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
							s.Dynamic(func() s.Attr {
								return popupOptionRowAttr(c, r.Selected())
							}),
						).Children(func() {
							ui.Text(it.Label).TooltipTruncated().Style(
								s.FontSize(theme.FontUIRegular),
								s.SingleLine(true),
								s.Grow(1),
								s.MinWidth(0),
								s.Dynamic(func() s.Attr {
									return popupOptionLabelAttr(c, isCurrent())
								}),
							)
							if it.Badge != "" {
								ui.Text(it.Badge).Style(
									s.FontSize(theme.FontUISmall),
									s.NoShrink(true),
									s.Dynamic(func() s.Attr {
										p := paletteOf(c)
										if it.Warning {
											return s.TextColor(p.Warning)
										}
										return s.TextColor(p.TextMuted)
									}),
								)
							}
						})
					},
				).
					KeepFocus().
					Select(highlighted).
					RowHeight(30).
					RowStyle(s.Padding(1, 5)).
					RowLabel(func(it selectOption) string { return it.Label })
				listEl.Role(ui.RoleListBox)
				listEl.SelectionColor(s.Transparent)
				listEl.Label(cfg.Label+"选项列表").
					FocusRing(false).
					Style(
						s.Width(s.Fill),
						s.MinHeight(0),
						s.Shrink(1),
						s.Dynamic(func() s.Attr {
							h := min(selectMaxListH, float32(len(filtered.Get()))*30)
							return s.Height(h)
						}),
					)
				// 首次挂载且数据已就绪时将当前已选字族居中滚入视口；后台仍在加载时留待 WatchFunc 完成后再滚动。
				c.Post(func() {
					if initialScrolled || (cfg.Loading != nil && cfg.Loading.Peek()) {
						return
					}
					if listEl != nil && listEl.Valid() {
						if idx := highlightIndex(filtered.Peek()); idx > 0 {
							initialScrolled = true
							listEl.ScrollTo(idx, s.Center)
						}
					}
				})
			})
	}, func() {
		listEl = nil
		ui.Box().
			KeepFocus().
			Style(s.Width(s.Fill), s.Padding(18, 12), s.Align(s.Center)).
			Children(func() {
				ui.Text(func() string {
					if cfg.Loading != nil && cfg.Loading.Get() && cfg.LoadingText != "" {
						return cfg.LoadingText
					}
					return cfg.EmptyText
				}).Style(
					s.FontSize(theme.FontUIRegular),
					s.TextColor(s.Palette.TextMuted),
				)
			})
	})

	// 后台字体枚举进行中且列表已有默认项时，在底端展示轻态加载提示，避免用户误以为只有默认选项。
	ui.Show(func() bool {
		return cfg.Loading != nil && cfg.Loading.Get() && cfg.LoadingText != "" && len(filtered.Get()) > 0
	}, func() {
		ui.Box().
			KeepFocus().
			Style(
				s.Width(s.Fill),
				s.NoShrink(true),
				s.Padding(6, 10),
				s.BorderWidth(1, 0, 0, 0),
				s.Dynamic(func() s.Attr {
					return s.BorderColor(paletteOf(c).Separator)
				}),
			).
			Children(func() {
				ui.Text(cfg.LoadingText).Style(
					s.FontSize(theme.FontUISmall),
					s.TextColor(s.Palette.TextMuted),
				)
			})
	})
}

func filterSelectOptions(options []selectOption, rawQuery string) []selectOption {
	q := strings.ToLower(strings.TrimSpace(rawQuery))
	if q == "" {
		return options
	}
	type scored struct {
		opt   selectOption
		score int
	}
	var hits []scored
	for _, opt := range options {
		lowerLabel := strings.ToLower(opt.Label)
		lowerBadge := strings.ToLower(opt.Badge)
		lowerVal := lowerLabel
		if opt.Value != opt.Label {
			lowerVal = strings.ToLower(opt.Value)
		}
		score := 0
		switch {
		case lowerLabel == q || (lowerVal != "" && lowerVal == q):
			score = 3
		case strings.HasPrefix(lowerLabel, q) || (lowerVal != "" && strings.HasPrefix(lowerVal, q)):
			score = 2
		case strings.Contains(lowerLabel, q) || strings.Contains(lowerVal, q) || strings.Contains(lowerBadge, q):
			score = 1
		}
		if score > 0 {
			hits = append(hits, scored{opt: opt, score: score})
		}
	}
	slices.SortStableFunc(hits, func(a, b scored) int {
		return cmp.Compare(b.score, a.score)
	})
	out := make([]selectOption, len(hits))
	for i, h := range hits {
		out[i] = h.opt
	}
	return out
}
