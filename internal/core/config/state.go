package config

import (
	json "encoding/json/v2"
	"errors"
	"maps"
	"math"
	"os"

	"cella/internal/core/vault"
	"cella/internal/core/workspace"
)

// DocViewState 记录单个文档作为新开标签兜底记忆的非破坏性阅读与视图态。
// 多窗格独立视图态保存在 PaneTree 各标签项（workspace.TabState）中。
type DocViewState struct {
	ScrollY  float32 `json:"scrollY,omitzero"`
	ViewMode string  `json:"viewMode,omitempty"` // "wysiwyg" | "source"
}

// VaultState 对应 Vault 内的 .cella/state.json（本机运行态，不含窗口几何）。
type VaultState struct {
	SidebarOpen    bool                    `json:"sidebarOpen"`
	SidebarWidth   float32                 `json:"sidebarWidth"`
	InspectorOpen  bool                    `json:"inspectorOpen"`
	InspectorWidth float32                 `json:"inspectorWidth"`
	InspectorTab   string                  `json:"inspectorTab,omitempty"`
	ActivePaneID   uint32                  `json:"activePaneId,omitzero"`
	PaneTree       *workspace.PaneState    `json:"paneTree,omitempty"`
	DocViews       map[string]DocViewState `json:"docViews"`
}

type rawVaultState struct {
	SidebarOpen    *bool                   `json:"sidebarOpen"`
	SidebarWidth   *float32                `json:"sidebarWidth"`
	InspectorOpen  *bool                   `json:"inspectorOpen"`
	InspectorWidth *float32                `json:"inspectorWidth"`
	InspectorTab   *string                 `json:"inspectorTab"`
	ActivePaneID   *uint32                 `json:"activePaneId"`
	PaneTree       *workspace.PaneState    `json:"paneTree"`
	DocViews       map[string]DocViewState `json:"docViews"`
}

// DefaultVaultState 返回干净的默认工作区运行态。
func DefaultVaultState() VaultState {
	return VaultState{
		SidebarOpen:    true,
		SidebarWidth:   workspace.SidebarDefaultWidth,
		InspectorOpen:  false,
		InspectorWidth: workspace.InspectorDefaultWidth,
		InspectorTab:   "outline",
		DocViews:       map[string]DocViewState{},
	}
}

// LoadVaultState 经由 Vault 的 *os.Root 句柄读取 .cella/state.json；缺失或损坏时回退默认状态。
func LoadVaultState(v *vault.Vault) (VaultState, error) {
	st := DefaultVaultState()
	data, err := readVaultMetaBytes(v, stateFileName)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if !isJSONObject(data) {
		return st, ErrInvalidJSONFormat
	}

	var raw rawVaultState
	if err := json.Unmarshal(data, &raw); err != nil {
		return DefaultVaultState(), err
	}
	if raw.SidebarOpen != nil {
		st.SidebarOpen = *raw.SidebarOpen
	}
	if raw.SidebarWidth != nil {
		st.SidebarWidth = *raw.SidebarWidth
	}
	if raw.InspectorOpen != nil {
		st.InspectorOpen = *raw.InspectorOpen
	}
	if raw.InspectorWidth != nil {
		st.InspectorWidth = *raw.InspectorWidth
	}
	if raw.InspectorTab != nil {
		st.InspectorTab = *raw.InspectorTab
	}
	if raw.ActivePaneID != nil {
		st.ActivePaneID = *raw.ActivePaneID
	}
	if raw.PaneTree != nil {
		st.PaneTree = raw.PaneTree
	}
	if raw.DocViews != nil {
		st.DocViews = maps.Clone(raw.DocViews)
	}
	st.normalize()
	return st, nil
}

// SaveVaultState 经由 Vault 的 *os.Root 句柄原子写入 .cella/state.json。
func SaveVaultState(v *vault.Vault, st VaultState) error {
	st.normalize()
	return writeVaultMetaJSON(v, stateFileName, st)
}

func (s *VaultState) normalize() {
	if !validWidth(s.SidebarWidth, workspace.SidebarMinWidth, workspace.SidebarMaxWidth) {
		s.SidebarWidth = workspace.SidebarDefaultWidth
	}
	if !validWidth(s.InspectorWidth, workspace.InspectorMinWidth, workspace.InspectorMaxWidth) {
		s.InspectorWidth = workspace.InspectorDefaultWidth
	}
	if s.InspectorTab == "" {
		s.InspectorTab = "outline"
	}
	if s.DocViews == nil {
		s.DocViews = map[string]DocViewState{}
	} else {
		cleaned := make(map[string]DocViewState, len(s.DocViews))
		for k, v := range s.DocViews {
			if f := float64(v.ScrollY); math.IsNaN(f) || math.IsInf(f, 0) || v.ScrollY < 0 {
				v.ScrollY = 0
			}
			cleaned[k] = v
		}
		s.DocViews = cleaned
	}
}

func validWidth(v, lo, hi float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0) && v >= lo && v <= hi
}
