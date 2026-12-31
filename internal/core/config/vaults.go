// Package config 负责系统最近 Vault 列表（vaults.json）与 Vault 内
// .cella/config.json、.cella/state.json 的原子持久化与损坏回退，零 GUI 依赖。
package config

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"cella/internal/core/vault"
)

const (
	appConfigDirName   = "Cella"
	vaultsFileName     = "vaults.json"
	configFileName     = "config.json"
	stateFileName      = "state.json"
	maxRecentVaults    = 20
	maxConfigFileBytes = 4 << 20
)

var (
	// ErrInvalidConfigPath 表示配置目录或文件路径非法（如相对路径或指向软链）。
	ErrInvalidConfigPath = errors.New("config: 非法的配置路径")
	// ErrInvalidJSONFormat 表示配置文件内容不是合法 JSON 对象（含顶层 null）。
	ErrInvalidJSONFormat = errors.New("config: 配置文件必须为 JSON 对象")
	// ErrConfigTooLarge 表示配置文件内容超出安全体积上限。
	ErrConfigTooLarge = errors.New("config: 配置文件超过大小上限")
)

// VaultRegistry 保存在系统用户配置目录，仅记录最近打开的 Vault 路径列表。
type VaultRegistry struct {
	Recent []string `json:"recent"`
}

// DefaultVaultsPath 返回当前系统配置目录下 vaults.json 的默认路径。
func DefaultVaultsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, appConfigDirName, vaultsFileName), nil
}

// LoadVaultRegistry 读取 vaults.json；文件不存在或内容损坏时返回空列表与对应错误。
func LoadVaultRegistry(path string) (VaultRegistry, error) {
	cleaned, err := validateAbsFilePath(path)
	if err != nil {
		return VaultRegistry{Recent: []string{}}, err
	}
	data, err := readConfigBytes(cleaned)
	if errors.Is(err, os.ErrNotExist) {
		return VaultRegistry{Recent: []string{}}, nil
	}
	if err != nil {
		return VaultRegistry{Recent: []string{}}, err
	}
	if !isJSONObject(data) {
		return VaultRegistry{Recent: []string{}}, ErrInvalidJSONFormat
	}
	var reg VaultRegistry
	if err := json.Unmarshal(data, &reg); err != nil {
		return VaultRegistry{Recent: []string{}}, err
	}
	reg.normalize()
	return reg, nil
}

// SaveVaultRegistry 原子写入 vaults.json。
func SaveVaultRegistry(path string, reg VaultRegistry) error {
	cleaned, err := validateAbsFilePath(path)
	if err != nil {
		return err
	}
	reg.normalize()
	return writeJSONAtomic(cleaned, reg)
}

// TouchRecent 将指定 Vault 路径置顶，并自动去重与截断上限。
func (r *VaultRegistry) TouchRecent(vaultPath string) {
	cleaned := filepath.Clean(strings.TrimSpace(vaultPath))
	if cleaned == "" || cleaned == "." {
		return
	}
	next := make([]string, 0, min(len(r.Recent)+1, maxRecentVaults))
	next = append(next, cleaned)
	for _, p := range r.Recent {
		if len(next) >= maxRecentVaults {
			break
		}
		if p != cleaned && p != "" {
			next = append(next, p)
		}
	}
	r.Recent = next
}

// RemoveRecent 从最近列表中移除指定路径。
func (r *VaultRegistry) RemoveRecent(vaultPath string) {
	cleaned := filepath.Clean(strings.TrimSpace(vaultPath))
	r.Recent = slices.DeleteFunc(r.Recent, func(p string) bool {
		return p == cleaned
	})
}

func (r *VaultRegistry) normalize() {
	seen := make(map[string]struct{}, len(r.Recent))
	out := make([]string, 0, min(len(r.Recent), maxRecentVaults))
	for _, raw := range r.Recent {
		p := filepath.Clean(strings.TrimSpace(raw))
		if p == "" || p == "." {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
		if len(out) >= maxRecentVaults {
			break
		}
	}
	r.Recent = out
}

func validateAbsFilePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return "", ErrInvalidConfigPath
	}
	cleaned := filepath.Clean(path)
	if fi, err := os.Lstat(cleaned); err == nil {
		if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || fi.IsDir() {
			return "", ErrInvalidConfigPath
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return cleaned, nil
}

func readVaultMetaBytes(v *vault.Vault, name string) ([]byte, error) {
	if v == nil {
		return nil, ErrInvalidConfigPath
	}
	data, err := v.ReadMetaFile(name, maxConfigFileBytes)
	if errors.Is(err, vault.ErrTooLarge) {
		return nil, ErrConfigTooLarge
	}
	return data, err
}

func writeVaultMetaJSON(v *vault.Vault, name string, payload any) error {
	if v == nil {
		return ErrInvalidConfigPath
	}
	data, err := marshalJSON(payload)
	if err != nil {
		return err
	}
	return v.WriteMetaFile(name, data)
}

func marshalJSON(v any) ([]byte, error) {
	data, err := json.Marshal(v, jsontext.WithIndent("  "))
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if int64(len(data)) > maxConfigFileBytes {
		return nil, ErrConfigTooLarge
	}
	return data, nil
}

func readConfigBytes(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !fi.Mode().IsRegular() {
		return nil, ErrInvalidConfigPath
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxConfigFileBytes {
		return nil, ErrConfigTooLarge
	}
	return data, nil
}

func isJSONObject(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

func writeJSONAtomic(path string, v any) error {
	data, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return vault.WriteAtomic(path, data, 0o644)
}
