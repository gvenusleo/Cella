package view

import (
	"cella/internal/app"
	"cella/internal/core/text"
	"cella/internal/ext/markdown"
	"cella/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	tableToolbarH    float32 = 28
	tableToolbarGap  float32 = 6
	tableToolbarEstW float32 = 368
)

type tableToolbarState struct {
	visible    bool
	x          float32
	y          float32
	maxW       float32
	align      markdown.Align
	canDelRow  bool
	canDelCol  bool
	tableStart int
	tableEnd   int
}

// computeTableToolbarState 根据当前排版与视口计算表格悬浮操作条的显隐、坐标及列状态（纯只读，供主线程调用）。
func (st *editorSession) computeTableToolbarState() tableToolbarState {
	if !st.focused || !st.active || st.composing || st.sourceMode || st.locked || st.isParsePending() || st.viewportW <= 0 || st.viewportH <= 0 {
		return tableToolbarState{}
	}
	for _, ent := range st.laid {
		tb := ent.block.tableBar
		if tb == nil {
			continue
		}
		if !st.sel.Empty() && (st.sel.Min() < tb.tableStart || st.sel.Max() > tb.tableEnd) {
			return tableToolbarState{}
		}
		topY := ent.y + tb.rect.Y - st.scrollY
		botY := topY + tb.rect.H
		if botY < 8 || topY > st.viewportH-8 {
			return tableToolbarState{}
		}
		maxW := max(float32(120), st.viewportW-16)
		estW := min(tableToolbarEstW, maxW)
		x := tb.rect.X
		maxX := max(float32(8), st.viewportW-estW-8)
		x = clampF32(x, 8, maxX)
		y := topY - tableToolbarH - tableToolbarGap
		if y < 4 {
			if botY+tableToolbarGap+tableToolbarH <= st.viewportH-4 {
				y = botY + tableToolbarGap
			} else {
				y = 4
			}
		}
		return tableToolbarState{
			visible:    true,
			x:          x,
			y:          y,
			maxW:       maxW,
			align:      tb.align,
			canDelRow:  tb.row > 0,
			canDelCol:  tb.cols > 1,
			tableStart: tb.tableStart,
			tableEnd:   tb.tableEnd,
		}
	}
	return tableToolbarState{}
}

func (b *editorBinding) syncTableToolbar() {
	if b.tableBarSig == nil {
		return
	}
	next := b.st.computeTableToolbarState()
	b.lastTableBar = next
	b.tableBarSig.Set(next)
}

// renderTableToolbar 将表格悬浮操作条挂载为画布的绝对定位兄弟节点，
// 外层容器带 Overflow(Clip) 保障分屏时不越界，所有按钮加 KeepFocus 避免点击时夺走编辑焦点。
func renderTableToolbar(c *ui.Context, binding *editorBinding, barSig *ui.Signal[tableToolbarState]) {
	ui.Show(func() bool { return barSig.Get().visible }, func() {
		ui.Row().
			KeepFocus().
			Role(ui.RoleToolbar).
			Label("表格工具栏").
			Scrollbars(false).
			Style(
				s.Position(s.Absolute),
				s.ZIndex(8),
				s.Height(tableToolbarH),
				s.Overflow(s.ScrollX),
				s.Padding(3),
				s.Gap(2),
				s.Radius(theme.RadiusRow),
				s.Align(s.Center),
				s.Dynamic(func() s.Attr {
					st := barSig.Get()
					p := theme.Of(c.Theme())
					return s.Of(
						s.Left(st.x),
						s.Top(st.y),
						s.MaxWidth(st.maxW),
						s.Background(p.Popup),
						s.BorderWidth(1),
						s.BorderColor(p.PopupBorder),
						s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: p.Shadow}),
					)
				}),
			).
			Children(func() {
				// 第 1 组：当前列对齐方式（左/中/右，再次点击清除对齐）。
				renderTableAlignBtn(c, binding, barSig, markdown.AlignLeft, "左对齐", markdown.TableAlignLeft)
				renderTableAlignBtn(c, binding, barSig, markdown.AlignCenter, "居中对齐", markdown.TableAlignCenter)
				renderTableAlignBtn(c, binding, barSig, markdown.AlignRight, "右对齐", markdown.TableAlignRight)

				renderTableBarSep(c)

				// 第 2 组：插入行 / 插入列。
				renderTableActionBtn(c, "插入行", "插入行  "+ui.ShortcutText(ui.Cmd, ui.KeyEnter), false, nil, func() {
					binding.applyTableChange(markdown.TableRowBelow)
				})
				renderTableActionBtn(c, "插入列", "在右侧插入列", false, nil, func() {
					binding.applyTableChange(markdown.TableColRight)
				})

				renderTableBarSep(c)

				// 第 3 组：删除行 / 删除列。
				renderTableActionBtn(c, "删除行", "删除行  "+ui.ShortcutText(ui.Cmd|ui.Shift, ui.KeyBackspace), false,
					func() bool { return !barSig.Get().canDelRow },
					func() {
						binding.applyTableChange(markdown.TableDeleteRow)
					})
				renderTableActionBtn(c, "删除列", "删除当前列", false,
					func() bool { return !barSig.Get().canDelCol },
					func() {
						binding.applyTableChange(markdown.TableDeleteCol)
					})

				renderTableBarSep(c)

				// 第 4 组：删除整表。
				renderTableActionBtn(c, "删除表格", "删除整张表格", true, nil, func() {
					binding.applyTableDelete()
				})
			})
	})
}

func renderTableBarSep(c *ui.Context) {
	ui.Box().Style(
		s.Width(1),
		s.Height(14),
		s.Margin(0, 2),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			return s.Background(theme.Of(c.Theme()).Separator)
		}),
	)
}

func renderTableAlignBtn(
	c *ui.Context,
	binding *editorBinding,
	barSig *ui.Signal[tableToolbarState],
	align markdown.Align,
	label string,
	kind markdown.TableChangeKind,
) {
	isActive := func() bool { return barSig.Get().align == align }
	ui.ButtonBase().
		KeepFocus().
		TabStop(false).
		Label(label).
		Tooltip(label).
		OnClick(func() {
			if barSig.Peek().align == align {
				binding.applyTableChange(markdown.TableAlignNone)
				return
			}
			binding.applyTableChange(kind)
		}).
		Style(
			s.Width(22),
			s.Height(22),
			s.Radius(4),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Dynamic(func() s.Attr {
				if isActive() {
					bg := theme.Of(c.Theme()).Selected
					return s.Of(s.Background(bg), s.Hover(s.Background(bg)))
				}
				return s.Attr{}
			}),
		).
		Children(func() {
			var iconEl ui.Element
			ui.Watch(isActive, func(_, _ bool) {
				if iconEl.Valid() {
					iconEl.Repaint()
				}
			})
			ui.Box().
				Ref(&iconEl).
				Style(s.Width(14), s.Height(12)).
				Draw(func(p *ui.Painter, box ui.Rect) {
					pal := theme.Of(p.Theme())
					col := pal.TextMuted
					if barSig.Peek().align == align {
						col = pal.Accent
					}
					paintAlignIcon(p, box, align, col)
				})
		})
}

func paintAlignIcon(p *ui.Painter, box ui.Rect, align markdown.Align, col s.Color) {
	widths := [4]float32{12, 8, 12, 9}
	const barH float32 = 1.5
	const gap float32 = 2.0
	startY := box.Y + (box.H-(barH*4+gap*3))/2
	for i, w := range widths {
		x := box.X + 1
		switch align {
		case markdown.AlignCenter:
			x = box.X + (box.W-w)/2
		case markdown.AlignRight:
			x = box.X + box.W - 1 - w
		}
		y := startY + float32(i)*(barH+gap)
		p.Fill(ui.Rect{X: x, Y: y, W: w, H: barH}, col, 0.75)
	}
}

func renderTableActionBtn(
	c *ui.Context,
	textLabel string,
	tooltip string,
	danger bool,
	disabled func() bool,
	onClick func(),
) {
	btn := ui.ButtonBase().
		KeepFocus().
		TabStop(false).
		Label(textLabel).
		Tooltip(tooltip).
		OnClick(onClick).
		Style(
			s.Height(22),
			s.Padding(0, 6),
			s.Radius(4),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
			s.Dynamic(func() s.Attr {
				p := theme.Of(c.Theme())
				if disabled != nil && disabled() {
					return s.Of(s.TextColor(p.TextDim), s.Hover(s.Background(s.Transparent)))
				}
				if danger {
					return s.Of(
						s.TextColor(p.TextMuted),
						s.Hover(s.Background(p.BannerErrorBg), s.TextColor(p.Error)),
					)
				}
				return s.Of(s.TextColor(p.TextMuted), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(p.Text)))
			}),
		)
	if disabled != nil {
		btn.Disabled(disabled)
	}
	btn.Children(func() {
		ui.Text(textLabel).Style(
			s.FontSize(theme.FontUISmall),
			s.NoWrap(true),
		)
	})
}

func (b *editorBinding) applyTableChange(kind markdown.TableChangeKind) bool {
	st := b.st
	if st.locked || st.sourceMode || st.doc == nil || st.buf == nil || st.isParsePending() {
		return false
	}
	if st.composing {
		b.commitComposingAsIs(false)
	}
	caret := st.revealCaret()
	lf, ok := markdown.FindLeafAt(st.doc, &st.drift, st.buf, caret)
	if !ok || lf.Kind != markdown.LeafTable || caret < lf.Start || caret > lf.End {
		return false
	}
	src := st.snapText()
	tblSrc := src[lf.Start:lf.End]
	changes, newCaret, ok := markdown.TableChangeEdits(lf.Start, tblSrc, caret-lf.Start, kind)
	if !ok {
		return false
	}
	if len(changes) == 0 {
		return true
	}
	beforeSel := st.sel
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes:      changes,
		BeforeSel:    beforeSel,
		AfterSel:     text.Caret(lf.Start + newCaret),
		Merge:        text.MergeNone,
	})
	b.syncNow()
	st.clearSoftBreak()
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}

func (b *editorBinding) applyTableDelete() bool {
	st := b.st
	if st.locked || st.sourceMode || st.doc == nil || st.buf == nil || st.isParsePending() {
		return false
	}
	if st.composing {
		b.commitComposingAsIs(false)
	}
	caret := st.revealCaret()
	lf, ok := markdown.FindLeafAt(st.doc, &st.drift, st.buf, caret)
	if !ok || lf.Kind != markdown.LeafTable || caret < lf.Start || caret > lf.End {
		return false
	}
	src := st.snapText()
	delStart, delEnd, newCaret, ok := markdown.TableDeleteRange(src, lf.Start, lf.End)
	if !ok {
		return false
	}
	beforeSel := st.sel
	b.proj.ctrl.Dispatch(app.ApplyDocChangesCmd{
		OriginPaneID: st.paneID,
		DocPath:      st.docPath,
		Changes:      []text.Change{{Start: delStart, End: delEnd}},
		BeforeSel:    beforeSel,
		AfterSel:     text.Caret(newCaret),
		Merge:        text.MergeNone,
	})
	b.syncNow()
	st.clearSoftBreak()
	st.hasGoalX = false
	b.ensureLayoutNow(true)
	st.scrollCaretIntoView()
	b.repaint()
	return true
}
