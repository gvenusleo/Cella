package ui

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"cella/internal/app"
	"cella/internal/core/index"
	"cella/internal/core/text"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxFindMatches = 5000

// ComputeFindMatches 在归一化缓冲区原文中执行页内查找（支持区分大小写、全词与正则表达式），
// 返回至多 maxFindMatches 条非重叠左闭右开 UTF-8 字节区间（用于界面高亮）及可选的正则语法错误信息。
func ComputeFindMatches(src, query string, caseSensitive, wholeWord, isRegex bool) ([]FindMatch, string) {
	return computeFindMatches(src, query, caseSensitive, wholeWord, isRegex, maxFindMatches)
}

func computeFindMatches(src, query string, caseSensitive, wholeWord, isRegex bool, limit int) ([]FindMatch, string) {
	if query == "" || src == "" {
		return nil, ""
	}
	if isRegex {
		pat := query
		if !caseSensitive {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, "正则无效"
		}
		// 整串匹配保证 ^ / $ / \b / \B 语义准确；过滤零宽匹配后再按 Unicode 边界校验全词并按需应用上限。
		locs := re.FindAllStringIndex(src, -1)
		initCap := len(locs)
		if limit > 0 {
			initCap = min(initCap, limit)
		}
		out := make([]FindMatch, 0, initCap)
		for _, loc := range locs {
			if loc[1] <= loc[0] {
				continue
			}
			if wholeWord && !isWholeWordMatch(src, loc[0], loc[1]) {
				continue
			}
			out = append(out, FindMatch{Start: loc[0], End: loc[1]})
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		return out, ""
	}

	var out []FindMatch
	if caseSensitive {
		pos := 0
		for pos < len(src) && (limit <= 0 || len(out) < limit) {
			rel := strings.Index(src[pos:], query)
			if rel < 0 {
				break
			}
			mS := pos + rel
			mE := mS + len(query)
			if !wholeWord || isWholeWordMatch(src, mS, mE) {
				out = append(out, FindMatch{Start: mS, End: mE})
				pos = mE
			} else {
				_, sz := utf8.DecodeRuneInString(src[mS:])
				pos = mS + max(1, sz)
			}
		}
		return out, ""
	}

	// 不区分大小写：单次预处理 + 单趟 O(N) 线性折叠扫描，兼顾大文档无卡顿与全量替换。
	index.FindAllSubstringFold(src, query, limit, func(mS, mE int) bool {
		if wholeWord && !isWholeWordMatch(src, mS, mE) {
			return false
		}
		out = append(out, FindMatch{Start: mS, End: mE})
		return true
	})
	return out, ""
}

func isWholeWordMatch(src string, start, end int) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(src[:start])
		if isFindWordRune(prev) {
			return false
		}
	}
	if end < len(src) {
		next, _ := utf8.DecodeRuneInString(src[end:])
		if isFindWordRune(next) {
			return false
		}
	}
	return true
}

func isFindWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// BuildReplaceChanges 为页内单处替换或全部替换构造精确的非重叠 []text.Change（正则模式按完整全文展开捕获组）。
func BuildReplaceChanges(src string, targets []FindMatch, query, replacement string, caseSensitive, wholeWord, isRegex bool) []text.Change {
	if len(targets) == 0 {
		return nil
	}
	var (
		re     *regexp.Regexp
		subMap map[[2]int][]int
	)
	if isRegex {
		pat := query
		if !caseSensitive {
			pat = "(?i)" + pat
		}
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil
		}
		allSubs := re.FindAllStringSubmatchIndex(src, -1)
		subMap = make(map[[2]int][]int, len(allSubs))
		for _, sub := range allSubs {
			if len(sub) >= 2 && sub[1] > sub[0] {
				subMap[[2]int{sub[0], sub[1]}] = sub
			}
		}
	}
	changes := make([]text.Change, 0, len(targets))
	for _, m := range targets {
		if m.Start < 0 || m.End > len(src) || m.Start >= m.End {
			continue
		}
		if wholeWord && !isWholeWordMatch(src, m.Start, m.End) {
			continue
		}
		ins := replacement
		if re != nil {
			if sub := subMap[[2]int{m.Start, m.End}]; sub != nil {
				ins = string(re.ExpandString(nil, replacement, src, sub))
			} else if sub := re.FindStringSubmatchIndex(src[m.Start:m.End]); sub != nil {
				ins = string(re.ExpandString(nil, replacement, src[m.Start:m.End], sub))
			}
		}
		changes = append(changes, text.Change{
			Start:  m.Start,
			End:    m.End,
			Insert: ins,
		})
	}
	return changes
}

func (p *Projection) refreshPaneFindMatches(pp *PaneProjection) {
	if pp == nil {
		return
	}
	docPath := pp.DocPath.Peek()
	sess := p.Ctrl.Session(docPath)
	if sess == nil || sess.Buf == nil || !pp.FindOpen.Peek() {
		pp.FindMatches.Set(nil)
		pp.FindMatchesSeq.Set(pp.FindMatchesSeq.Peek() + 1)
		pp.FindRegexErr.Set("")
		pp.FindCurrentIdx.Set(0)
		return
	}
	src := sess.Buf.String()
	matches, errMsg := ComputeFindMatches(
		src,
		pp.FindQuery.Peek(),
		pp.FindCaseSensitive.Peek(),
		pp.FindWholeWord.Peek(),
		pp.FindRegex.Peek(),
	)
	pp.FindRegexErr.Set(errMsg)
	pp.FindMatches.Set(matches)
	pp.FindMatchesSeq.Set(pp.FindMatchesSeq.Peek() + 1)
	cur := pp.FindCurrentIdx.Peek()
	if len(matches) == 0 {
		pp.FindCurrentIdx.Set(0)
	} else if cur < 0 || cur >= len(matches) {
		// 优先定位到当前光标之后的首个匹配，更符合编辑器查找习惯。
		cursor := pp.CursorByte.Peek()
		next := 0
		for i, m := range matches {
			if m.Start >= cursor {
				next = i
				break
			}
		}
		pp.FindCurrentIdx.Set(next)
	}
}

// StepFindInPane 在指定窗格的页内查找结果中向前或向后循环步进，并通知编辑器滚入视野。
func (p *Projection) StepFindInPane(pp *PaneProjection, delta int) {
	if pp == nil || !pp.FindOpen.Peek() {
		return
	}
	matches := pp.FindMatches.Peek()
	if len(matches) == 0 {
		return
	}
	cur := pp.FindCurrentIdx.Peek()
	next := (cur + delta%len(matches) + len(matches)) % len(matches)
	pp.FindCurrentIdx.Set(next)
	pp.FindScrollSeq.Set(pp.FindScrollSeq.Peek() + 1)
}

// ReplaceInPane 对指定窗格执行单处或全部替换，统一经 ReplaceDocMatchesCmd 交由控制器按文档类型处理。
func (p *Projection) ReplaceInPane(pp *PaneProjection, replaceAll bool) {
	if pp == nil || pp.DocLocked.Peek() {
		return
	}
	docPath := pp.DocPath.Peek()
	sess := p.Ctrl.Session(docPath)
	if sess == nil || sess.Buf == nil {
		return
	}
	matches := pp.FindMatches.Peek()
	if len(matches) == 0 {
		return
	}

	src := sess.Buf.String()
	query := pp.FindQuery.Peek()
	caseSens := pp.FindCaseSensitive.Peek()
	wholeWord := pp.FindWholeWord.Peek()
	isRegex := pp.FindRegex.Peek()

	var targets []FindMatch
	if replaceAll {
		// 全部替换不受 5,000 条界面高亮展示上限截断，完整覆盖全部匹配并保持单步撤销。
		allMatches, errMsg := computeFindMatches(src, query, caseSens, wholeWord, isRegex, 0)
		if errMsg != "" || len(allMatches) == 0 {
			return
		}
		targets = allMatches
	} else {
		curIdx := pp.FindCurrentIdx.Peek()
		if curIdx < 0 || curIdx >= len(matches) {
			curIdx = 0
		}
		targets = matches[curIdx : curIdx+1]
	}

	changes := BuildReplaceChanges(
		src,
		targets,
		query,
		pp.FindReplaceText.Peek(),
		caseSens,
		wholeWord,
		isRegex,
	)
	if len(changes) == 0 {
		return
	}

	last := changes[len(changes)-1]
	afterCaret := last.Start + len(last.Insert)
	if len(changes) > 1 {
		delta := 0
		for _, ch := range changes[:len(changes)-1] {
			delta += len(ch.Insert) - (ch.End - ch.Start)
		}
		afterCaret = last.Start + delta + len(last.Insert)
	}
	p.Ctrl.Dispatch(app.ReplaceDocMatchesCmd{
		OriginPaneID: pp.ID,
		DocPath:      docPath,
		Changes:      changes,
		BeforeSel:    text.Selection{Anchor: targets[0].Start, Head: targets[0].End},
		AfterSel:     text.Caret(afterCaret),
	})

	p.refreshPaneFindMatches(pp)
	if !replaceAll {
		// 单次替换后前进到替身之后的下一处匹配（避免如 "foo" -> "foo_v2" 原地死循环）。
		updated := pp.FindMatches.Peek()
		if len(updated) > 0 {
			nextIdx := 0
			for i, m := range updated {
				if m.Start >= afterCaret {
					nextIdx = i
					break
				}
			}
			pp.FindCurrentIdx.Set(nextIdx)
		}
		pp.FindScrollSeq.Set(pp.FindScrollSeq.Peek() + 1)
	}
}

// renderPaneFindBar 渲染 Winc 风格的内容岛右上角悬浮查找与替换条（⌘F / ⌥⌘F，不顶推正文排版）。
func renderPaneFindBar(proj *Projection, pp *PaneProjection) {
	c := ui.Current()

	ui.Watch(func() [4]string {
		if !pp.FindOpen.Get() {
			return [4]string{}
		}
		var flags string
		if pp.FindCaseSensitive.Get() {
			flags += "C"
		}
		if pp.FindWholeWord.Get() {
			flags += "W"
		}
		if pp.FindRegex.Get() {
			flags += "R"
		}
		return [4]string{"open", pp.DocPath.Get(), pp.FindQuery.Get(), flags}
	}, func(cur, prev [4]string) {
		if cur[0] == "open" {
			proj.refreshPaneFindMatches(pp)
			if cur[2] != prev[2] || cur[3] != prev[3] {
				pp.FindScrollSeq.Set(pp.FindScrollSeq.Peek() + 1)
			}
		}
	})

	ui.Show(pp.FindOpen, func() {
		var findIn *ui.TextInputElement

		focusPane := func() {
			if proj.ActivePaneID.Peek() != pp.ID {
				proj.Ctrl.Dispatch(app.FocusPaneCmd{PaneID: pp.ID})
			}
		}

		closeBar := func() {
			pp.FindOpen.Set(false)
			pp.FindMatches.Set(nil)
			pp.FindMatchesSeq.Set(pp.FindMatchesSeq.Peek() + 1)
			pp.FindRegexErr.Set("")
			pp.FindRestoreFocus.Set(pp.FindRestoreFocus.Peek() + 1)
		}

		ui.Watch(pp.FindFocusSeq.Get, func(seq, prev uint64) {
			if seq != prev && findIn != nil && findIn.Valid() {
				c.Post(func() {
					if findIn != nil && findIn.Valid() {
						findIn.Focus()
					}
				})
			}
		})

		ui.Column().
			Role(ui.RoleToolbar).
			Label("页内查找与替换").
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress {
					focusPane()
				}
			}).
			OnKey(func(ev ui.KeyEvent) bool {
				if ev.Key == ui.KeyEscape && ev.Mods == 0 {
					closeBar()
					return true
				}
				return false
			}).
			Style(
				s.Position(s.Absolute),
				s.Top(8),
				s.Right(14),
				s.ZIndex(18),
				s.Width(416),
				s.MaxWidth(s.Percent(92)),
				s.Padding(6, 8),
				s.Gap(6),
				s.Radius(theme.RadiusPopup),
				s.Dynamic(func() s.Attr {
					p := paletteOf(c)
					return s.Of(
						s.Background(p.Popup),
						s.BorderWidth(1),
						s.BorderColor(p.PopupBorder),
						s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: p.Shadow}),
					)
				}),
			).
			Children(func() {
				// 第一行：展开替换箭头 + 查找输入框 + 计数 + Aa/ab/.* + 上/下 + 关闭。
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.ButtonBase().
						Label("切换替换行").
						Tooltip("切换替换  "+ui.ShortcutText(ui.Cmd|ui.Alt, ui.KeyF)).
						Disabled(pp.DocLocked).
						OnClick(func() {
							pp.FindReplaceOpen.Set(!pp.FindReplaceOpen.Peek())
						}).
						Style(
							s.Width(22),
							s.Height(24),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.NoShrink(true),
							s.TextColor(s.Palette.TextMuted),
							s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
						).
						Children(func() {
							ui.Show(pp.FindReplaceOpen, func() {
								ui.Icon(theme.IconChevronDown.StaticSVG()).Style(s.Width(12), s.Height(12))
							}, func() {
								ui.Icon(theme.IconChevronRight.StaticSVG()).Style(s.Width(12), s.Height(12))
							})
						})

					// 查找输入框外盒（内含输入框与右侧紧凑匹配计数）。
					ui.Row().Style(
						s.Grow(1),
						s.MinWidth(96),
						s.Height(26),
						s.Padding(0, 6),
						s.Gap(4),
						s.Radius(theme.RadiusRow),
						s.Align(s.Center),
						s.Dynamic(func() s.Attr {
							p := paletteOf(c)
							borderCol := p.Border
							if pp.FindRegexErr.Get() != "" {
								borderCol = p.Error
							}
							return s.Of(
								s.Background(p.Card),
								s.BorderWidth(1),
								s.BorderColor(borderCol),
							)
						}),
					).Children(func() {
						findIn = ui.TextInput(pp.FindQuery).
							Placeholder("查找…").
							OnSubmit(func() {
								proj.StepFindInPane(pp, 1)
							})
						findIn.
							Label("查找内容").
							AutoFocus().
							FocusRing(false).
							OnFocus(func(focused bool) {
								if focused {
									focusPane()
								}
							}).
							OnKey(func(ev ui.KeyEvent) bool {
								if ev.Key == ui.KeyEscape {
									closeBar()
									return true
								}
								if ev.Key == ui.KeyEnter && ev.Mods == ui.Shift {
									proj.StepFindInPane(pp, -1)
									return true
								}
								return false
							}).
							Style(
								s.Grow(1),
								s.MinWidth(0),
								s.Height(24),
								s.Padding(0),
								s.Background(s.Transparent),
								s.BorderWidth(0),
								s.FontSize(theme.FontUIRegular),
								s.TextColor(s.Palette.Text),
							)

						ui.Text(func() string {
							if errStr := pp.FindRegexErr.Get(); errStr != "" {
								return errStr
							}
							q := pp.FindQuery.Get()
							if q == "" {
								return ""
							}
							n := len(pp.FindMatches.Get())
							if n == 0 {
								return "无匹配"
							}
							return fmt.Sprintf("%d/%d", pp.FindCurrentIdx.Get()+1, n)
						}).Role(ui.RoleStatus).Style(
							s.FontSize(11),
							s.NoWrap(true),
							s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								p := paletteOf(c)
								if pp.FindRegexErr.Get() != "" || (pp.FindQuery.Get() != "" && len(pp.FindMatches.Get()) == 0) {
									return s.TextColor(p.Error)
								}
								return s.TextColor(p.TextDim)
							}),
						)
					})

					renderFindOptionToggle(c, "Aa", "区分大小写", pp.FindCaseSensitive)
					renderFindOptionToggle(c, "ab", "全词匹配", pp.FindWholeWord)
					renderFindOptionToggle(c, ".*", "正则表达式", pp.FindRegex)

					// 上一个 / 下一个 / 关闭。
					noMatches := func() bool { return len(pp.FindMatches.Get()) == 0 }
					ui.ButtonBase().
						Label("上一处匹配").
						Tooltip("上一处  " + ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyG)).
						Disabled(noMatches).
						OnClick(func() { proj.StepFindInPane(pp, -1) }).
						Style(findToolBtnStyle()).
						Children(func() {
							ui.Icon(theme.IconChevronDown.StaticSVG()).Style(s.Width(12), s.Height(12), s.Rotate(180))
						})

					ui.ButtonBase().
						Label("下一处匹配").
						Tooltip("下一处  " + ui.ShortcutText(ui.Cmd, ui.KeyG)).
						Disabled(noMatches).
						OnClick(func() { proj.StepFindInPane(pp, 1) }).
						Style(findToolBtnStyle()).
						Children(func() {
							ui.Icon(theme.IconChevronDown.StaticSVG()).Style(s.Width(12), s.Height(12))
						})

					ui.ButtonBase().
						Label("关闭查找条").
						Tooltip("关闭  Esc").
						OnClick(closeBar).
						Style(findToolBtnStyle()).
						Children(func() {
							ui.Icon(theme.IconClose.StaticSVG()).Style(s.Width(11), s.Height(11))
						})
				})

				// 第二行：按需展开的替换输入与操作按钮。
				ui.Show(pp.FindReplaceOpen, func() {
					noMatches := func() bool { return len(pp.FindMatches.Get()) == 0 || pp.DocLocked.Get() }
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Box().Style(s.Width(22), s.NoShrink(true))
						ui.Row().Style(
							s.Grow(1),
							s.MinWidth(96),
							s.Height(26),
							s.Padding(0, 6),
							s.Radius(theme.RadiusRow),
							s.Align(s.Center),
							s.Dynamic(func() s.Attr {
								p := paletteOf(c)
								return s.Of(s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border))
							}),
						).Children(func() {
							replIn := ui.TextInput(pp.FindReplaceText).
								Placeholder("替换为…").
								OnSubmit(func() {
									proj.ReplaceInPane(pp, false)
								})
							replIn.
								Label("替换内容").
								FocusRing(false).
								OnFocus(func(focused bool) {
									if focused {
										focusPane()
									}
								}).
								OnKey(func(ev ui.KeyEvent) bool {
									if ev.Key == ui.KeyEscape {
										closeBar()
										return true
									}
									return false
								}).
								Style(
									s.Grow(1),
									s.MinWidth(0),
									s.Height(24),
									s.Padding(0),
									s.Background(s.Transparent),
									s.BorderWidth(0),
									s.FontSize(theme.FontUIRegular),
									s.TextColor(s.Palette.Text),
								)
						})

						ui.ButtonBase().
							Label("替换当前匹配").
							Disabled(noMatches).
							OnClick(func() { proj.ReplaceInPane(pp, false) }).
							Style(findReplaceActionStyle(c)).
							Children(func() {
								ui.Text("替换").Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
							})

						ui.ButtonBase().
							Label("全部替换").
							Disabled(noMatches).
							OnClick(func() { proj.ReplaceInPane(pp, true) }).
							Style(findReplaceActionStyle(c)).
							Children(func() {
								ui.Text("全部替换").Style(s.FontSize(theme.FontUISmall), s.NoWrap(true))
							})
					})
				})
			})
	})
}

func renderFindOptionToggle(c *ui.Context, badge, label string, sig *ui.Signal[bool]) {
	ui.ButtonBase().
		Label(label).
		Tooltip(label).
		OnClick(func() { sig.Set(!sig.Peek()) }).
		Style(
			s.Width(24),
			s.Height(24),
			s.Radius(theme.RadiusRow),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Dynamic(func() s.Attr {
				p := paletteOf(c)
				if sig.Get() {
					return s.Of(s.Background(p.Selected), s.TextColor(p.Accent), s.Hover(s.Background(p.Selected)))
				}
				return s.TextColor(p.TextMuted)
			}),
		).
		Children(func() {
			ui.Text(badge).Style(s.FontSize(11), s.FontWeight(s.Medium), s.NoWrap(true))
		})
}

func findToolBtnStyle() s.Attr {
	return s.Of(
		s.Width(22),
		s.Height(24),
		s.Radius(theme.RadiusRow),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.4)),
	)
}

func findReplaceActionStyle(c *ui.Context) s.Attr {
	return s.Of(
		s.Height(26),
		s.Padding(0, 8),
		s.Radius(theme.RadiusRow),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
		s.Disabled(s.Opacity(0.4)),
		s.Dynamic(func() s.Attr {
			p := paletteOf(c)
			return s.Of(s.Background(p.GroupBg), s.BorderWidth(1), s.BorderColor(p.Separator))
		}),
	)
}
