package app

import (
	"errors"

	"cella/internal/core/ext"
	"cella/internal/core/workspace"
)

func (c *Controller) splitPane(cmd SplitPaneCmd) {
	if c.scope == nil {
		return
	}
	atPane := cmd.AtPane
	if atPane == 0 {
		atPane = c.ws.ActivePane
	}
	p := c.ws.FindPane(atPane)
	if p == nil {
		return
	}
	c.commitActiveInput()

	docPath := cmd.InitialDocPath
	if docPath == "" {
		if tab := p.ActiveTab(); tab != nil {
			docPath = tab.DocPath
		}
	}
	w, h := cmd.ContentW, cmd.ContentH
	if w <= 0 || h <= 0 {
		c.toast("当前窗口空间尚未就绪，无法拆分窗格")
		return
	}

	newID, err := c.ws.Split(atPane, cmd.Axis, cmd.Before, docPath, w, h, workspace.DefaultIslandGap)
	if err != nil {
		if errors.Is(err, workspace.ErrTooNarrow) {
			c.toast("当前窗口空间不足，无法继续拆分窗格")
		}
		return
	}
	if docPath != "" {
		c.ensureSessionLoaded(newID, docPath)
	}
	c.saveVaultStateAsync()
	c.notify()
}

func (c *Controller) splitMoveTab(cmd SplitMoveTabCmd) {
	if c.scope == nil {
		return
	}
	src := c.ws.FindPane(cmd.FromPane)
	at := c.ws.FindPane(cmd.AtPane)
	if src == nil || at == nil {
		return
	}
	var srcTab *workspace.Tab
	for i := range src.Tabs {
		if src.Tabs[i].ID == cmd.TabID {
			srcTab = &src.Tabs[i]
			break
		}
	}
	if srcTab == nil {
		return
	}
	// 单标签窗格不允许拖向自身边缘拆分（拆出后源窗格立刻变空并合回，属于无意义操作）。
	if cmd.FromPane == cmd.AtPane && len(src.Tabs) <= 1 {
		return
	}

	c.commitActiveInput()

	w, h := cmd.ContentW, cmd.ContentH
	if w <= 0 || h <= 0 {
		c.toast("当前窗口空间尚未就绪，无法拆分窗格")
		return
	}

	if _, err := c.ws.SplitMoveTab(cmd.FromPane, cmd.TabID, cmd.AtPane, cmd.Axis, cmd.Before, w, h, workspace.DefaultIslandGap); err != nil {
		if errors.Is(err, workspace.ErrTooNarrow) {
			c.toast("当前窗口空间不足，无法继续拆分窗格")
		}
		return
	}
	for _, leaf := range c.ws.Leaves() {
		if tab := leaf.ActiveTab(); tab != nil {
			c.ensureSessionLoaded(leaf.ID, tab.DocPath)
		}
	}
	c.saveVaultStateAsync()
	c.notify()
}

func (c *Controller) moveTabToPane(cmd MoveTabToPaneCmd) {
	if c.scope == nil {
		return
	}
	c.commitActiveInput()
	if !c.ws.MoveTabToPane(cmd.FromPane, cmd.TabID, cmd.ToPane, cmd.InsertIdx) {
		return
	}
	for _, leaf := range c.ws.Leaves() {
		if tab := leaf.ActiveTab(); tab != nil {
			c.ensureSessionLoaded(leaf.ID, tab.DocPath)
		}
	}
	c.saveVaultStateAsync()
	c.notify()
}

func (c *Controller) focusPane(paneID workspace.PaneID) {
	if c.scope == nil || paneID == 0 || paneID == c.ws.ActivePane {
		return
	}
	c.commitActiveInput()
	if !c.ws.FocusPane(paneID) {
		return
	}
	if p := c.ws.FindPane(paneID); p != nil {
		if tab := p.ActiveTab(); tab != nil {
			c.ensureSessionLoaded(paneID, tab.DocPath)
		}
	}
	c.saveVaultStateAsync()
	c.notify()
}

func (c *Controller) closePane(paneID workspace.PaneID) {
	if c.scope == nil {
		return
	}
	if paneID == 0 {
		paneID = c.ws.ActivePane
	}
	if len(c.ws.Leaves()) <= 1 {
		return
	}
	p := c.ws.FindPane(paneID)
	if p == nil {
		return
	}
	if len(p.Tabs) == 0 {
		if c.ws.ClosePane(paneID) {
			c.saveVaultStateAsync()
			c.notify()
		}
		return
	}
	// 关闭该窗格所有标签；若有仅此窗格持有的脏文档会走统一异步落盘与确认流程，
	// 全部标签关闭后 workspace.CloseTab 会自动合并移除该空窗格。
	c.requestCloseTabs(paneID, 0)
}

func (c *Controller) toggleViewMode(paneID workspace.PaneID) {
	if c.scope == nil {
		return
	}
	if paneID == 0 {
		paneID = c.ws.ActivePane
	}
	p := c.ws.FindPane(paneID)
	if p == nil {
		return
	}
	tab := p.ActiveTab()
	if tab == nil {
		return
	}
	s := c.sessions[tab.DocPath]
	if s == nil || s.Buf == nil || s.Kind != ext.DocKind("markdown") {
		return
	}
	if tab.ViewMode == workspace.ViewModeSource {
		tab.ViewMode = workspace.ViewModeWYSIWYG
	} else {
		tab.ViewMode = workspace.ViewModeSource
	}
	c.saveVaultStateAsync()
	c.notify()
}
