package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"cella/internal/core/config"
	"cella/internal/core/vault"
	"cella/internal/core/workspace"
)

func openTestVault(t *testing.T) *vault.Vault {
	t.Helper()
	v, err := vault.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = v.Close() })
	return v
}

func TestVaultRegistryRoundTripAndCorruptFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vaults.json")

	reg, err := config.LoadVaultRegistry(path)
	if err != nil || len(reg.Recent) != 0 {
		t.Fatalf("missing file load = (%+v, %v)", reg, err)
	}

	v1 := filepath.Join(t.TempDir(), "v1")
	v2 := filepath.Join(t.TempDir(), "v2")
	reg.TouchRecent(v1)
	reg.TouchRecent(v2)
	reg.TouchRecent(v1)
	if err := config.SaveVaultRegistry(path, reg); err != nil {
		t.Fatal(err)
	}

	loaded, err := config.LoadVaultRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Recent) != 2 || loaded.Recent[0] != v1 || loaded.Recent[1] != v2 {
		t.Fatalf("loaded recent = %+v", loaded.Recent)
	}

	if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	fallback, err := config.LoadVaultRegistry(path)
	if err == nil || len(fallback.Recent) != 0 {
		t.Fatalf("corrupt fallback = (%+v, %v)", fallback, err)
	}
}

func TestVaultConfigRoundTripAndFallback(t *testing.T) {
	v := openTestVault(t)
	raw := `{"appearance":{"theme":"future-theme","uiFont":"WindowsOnlyFont","readingWidth":860},"editor":{"autoSave":false},"vault":{"assetsDir":".git/hooks"},"extensions":{"typst":true}}`
	if err := v.WriteMetaFile("config.json", []byte(raw)); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadVaultConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Appearance.Theme.ResolvedTheme() != config.ThemeSystem || cfg.Vault.AssetsDir != "assets" {
		t.Fatalf("invalid theme or assets fallback: %+v", cfg)
	}

	// 修改阅读宽度后重新打开，未知主题、异机字体和显式关闭的自动保存都应保留。
	cfg.Appearance.ReadingWidth = 640
	if err := config.SaveVaultConfig(v, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadVaultConfig(v)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Appearance.ReadingWidth != 640 || loaded.Appearance.Theme != "future-theme" ||
		loaded.Appearance.UIFont != "WindowsOnlyFont" || loaded.Editor.AutoSave || !loaded.Extensions["typst"] {
		t.Fatalf("config changed during round trip: %+v", loaded)
	}

	// Go 1.27 encoding/json/v2 下，顶层 null 与嵌套 null 均不得静默清零默认布尔/宽度。
	if err := v.WriteMetaFile("config.json", []byte("null")); err != nil {
		t.Fatal(err)
	}
	if def, err := config.LoadVaultConfig(v); err == nil || !def.Editor.AutoSave || def.Appearance.ReadingWidth != 720 {
		t.Fatalf("top-level null config = (%+v, %v)", def, err)
	}

	if err := v.WriteMetaFile("config.json", []byte(`{"appearance":null,"editor":null}`)); err != nil {
		t.Fatal(err)
	}
	if def, err := config.LoadVaultConfig(v); err != nil || !def.Editor.AutoSave || def.Appearance.ReadingWidth != 720 {
		t.Fatalf("nested null config zeroed defaults: (%+v, %v)", def, err)
	}
}

func TestVaultStateRoundTripAndCorruptFallback(t *testing.T) {
	v := openTestVault(t)
	st := config.DefaultVaultState()
	st.SidebarWidth = 300
	st.ActivePaneID = 2
	st.PaneTree = &workspace.PaneState{
		Axis:  workspace.SplitAxisHorizontal,
		Share: 0.5,
		First: &workspace.PaneState{
			ID:     1,
			Tabs:   []workspace.TabState{{DocPath: "notes/a.md", ViewMode: "wysiwyg", ScrollY: 12}},
			Active: 0,
		},
		Second: &workspace.PaneState{
			ID: 2,
			Tabs: []workspace.TabState{
				{DocPath: "notes/a.md", ViewMode: "source", ScrollY: 340},
				{DocPath: "notes/c.md"},
			},
			Active: 0,
		},
	}
	st.DocViews["notes/a.md"] = config.DocViewState{ScrollY: 120, ViewMode: "source"}

	if err := config.SaveVaultState(v, st); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadVaultState(v)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, st) {
		t.Fatalf("loaded multi-pane state = %+v, want %+v", loaded, st)
	}

	if err := v.WriteMetaFile("state.json", []byte("null")); err != nil {
		t.Fatal(err)
	}
	if fb, err := config.LoadVaultState(v); err == nil || !fb.SidebarOpen || fb.SidebarWidth != workspace.SidebarDefaultWidth {
		t.Fatalf("null state fallback = (%+v, %v)", fb, err)
	}
}
