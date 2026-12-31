package config

import (
	json "encoding/json/v2"
	"errors"
	"maps"
	"os"

	"cella/internal/core/vault"
)

// ThemeMode 表示外观主题模式。
type ThemeMode string

const (
	ThemeSystem ThemeMode = "system"
	ThemeDay    ThemeMode = "day"
	ThemePaper  ThemeMode = "paper"
	ThemeNight  ThemeMode = "night"
)

// ResolvedTheme 将未知的主题取值在运行期安全回退为 ThemeSystem，不改写原始配置。
func (m ThemeMode) ResolvedTheme() ThemeMode {
	switch m {
	case ThemeSystem, ThemeDay, ThemePaper, ThemeNight:
		return m
	default:
		return ThemeSystem
	}
}

// AppearanceConfig 保存外观与字体偏好。跨平台缺失字体仅运行期回退，不覆写配置。
type AppearanceConfig struct {
	Theme        ThemeMode `json:"theme"`
	UIFont       string    `json:"uiFont,omitempty"`
	ProseFont    string    `json:"proseFont,omitempty"`
	MonoFont     string    `json:"monoFont,omitempty"`
	ReadingWidth int       `json:"readingWidth"` // 640 / 720 / 860 / 0（铺满）
}

// EditorConfig 保存编辑器交互偏好。
type EditorConfig struct {
	AutoSave bool `json:"autoSave"`
}

// VaultSettings 保存知识库级目录与附件规则。
type VaultSettings struct {
	AssetsDir string `json:"assetsDir"`
}

// VaultConfig 对应 Vault 内的 .cella/config.json（纳入同步）。
type VaultConfig struct {
	Appearance AppearanceConfig `json:"appearance"`
	Editor     EditorConfig     `json:"editor"`
	Vault      VaultSettings    `json:"vault"`
	Extensions map[string]bool  `json:"extensions"`
}

// rawVaultConfig 使用指针字段解码，防止 Go 1.27 encoding/json/v2 对 null 字段静默清零默认值。
type rawVaultConfig struct {
	Appearance *struct {
		Theme        *ThemeMode `json:"theme"`
		UIFont       *string    `json:"uiFont"`
		ProseFont    *string    `json:"proseFont"`
		MonoFont     *string    `json:"monoFont"`
		ReadingWidth *int       `json:"readingWidth"`
	} `json:"appearance"`
	Editor *struct {
		AutoSave *bool `json:"autoSave"`
	} `json:"editor"`
	Vault *struct {
		AssetsDir *string `json:"assetsDir"`
	} `json:"vault"`
	Extensions map[string]bool `json:"extensions"`
}

// DefaultVaultConfig 返回开箱即用的默认知识库配置。
func DefaultVaultConfig() VaultConfig {
	return VaultConfig{
		Appearance: AppearanceConfig{
			Theme:        ThemeSystem,
			ReadingWidth: 720,
		},
		Editor: EditorConfig{
			AutoSave: true,
		},
		Vault: VaultSettings{
			AssetsDir: "assets",
		},
		Extensions: map[string]bool{},
	}
}

// ExtensionEnabled 查询指定扩展是否启用；未配置时返回 defaultEnabled。
func (c VaultConfig) ExtensionEnabled(id string, defaultEnabled bool) bool {
	if enabled, ok := c.Extensions[id]; ok {
		return enabled
	}
	return defaultEnabled
}

// LoadVaultConfig 经由 Vault 的 *os.Root 句柄读取 .cella/config.json；缺失或损坏时回退默认值并返回读取错误。
func LoadVaultConfig(v *vault.Vault) (VaultConfig, error) {
	cfg := DefaultVaultConfig()
	data, err := readVaultMetaBytes(v, configFileName)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if !isJSONObject(data) {
		return cfg, ErrInvalidJSONFormat
	}

	var raw rawVaultConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return DefaultVaultConfig(), err
	}
	if raw.Appearance != nil {
		if raw.Appearance.Theme != nil {
			cfg.Appearance.Theme = *raw.Appearance.Theme
		}
		if raw.Appearance.UIFont != nil {
			cfg.Appearance.UIFont = *raw.Appearance.UIFont
		}
		if raw.Appearance.ProseFont != nil {
			cfg.Appearance.ProseFont = *raw.Appearance.ProseFont
		}
		if raw.Appearance.MonoFont != nil {
			cfg.Appearance.MonoFont = *raw.Appearance.MonoFont
		}
		if raw.Appearance.ReadingWidth != nil {
			cfg.Appearance.ReadingWidth = *raw.Appearance.ReadingWidth
		}
	}
	if raw.Editor != nil && raw.Editor.AutoSave != nil {
		cfg.Editor.AutoSave = *raw.Editor.AutoSave
	}
	if raw.Vault != nil && raw.Vault.AssetsDir != nil {
		cfg.Vault.AssetsDir = *raw.Vault.AssetsDir
	}
	if raw.Extensions != nil {
		cfg.Extensions = maps.Clone(raw.Extensions)
	}
	cfg.normalize()
	return cfg, nil
}

// SaveVaultConfig 经由 Vault 的 *os.Root 句柄将知识库配置原子写入 .cella/config.json。
func SaveVaultConfig(v *vault.Vault, cfg VaultConfig) error {
	cfg.normalize()
	return writeVaultMetaJSON(v, configFileName, cfg)
}

func (c *VaultConfig) normalize() {
	if c.Appearance.Theme == "" {
		c.Appearance.Theme = ThemeSystem
	}
	switch c.Appearance.ReadingWidth {
	case 0, 640, 720, 860:
	default:
		c.Appearance.ReadingWidth = 720
	}
	if cleaned, err := vault.CleanDocPath(c.Vault.AssetsDir); err == nil {
		c.Vault.AssetsDir = cleaned
	} else {
		c.Vault.AssetsDir = "assets"
	}
	if c.Extensions == nil {
		c.Extensions = map[string]bool{}
	} else {
		c.Extensions = maps.Clone(c.Extensions)
	}
}
