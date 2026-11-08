// Package config 负责配置加载与四级合并（docs/08 §4.1）。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config 是合并后的最终配置。
type Config struct {
	Provider ProviderConfig
	Mode     string // plan | default | yolo | goal
	MaxTurns int
	MaxOutput int
	Profile  string
}

// ProviderConfig 是单个 provider 的配置。
type ProviderConfig struct {
	Kind        string // openai
	BaseURL     string
	Model       string
	APIKeyEnv   string
	APIKey      string // 合并后填充
	ContextSize int
	MaxOutput   int
}

// Env 注入环境变量读取，便于测试。
type Env func(string) string

// Load 读取配置：默认值 -> 全局 config.toml -> 项目 settings.toml -> 环境变量。
// 为避免引入 TOML 依赖，v1 使用极简 .happy.toml（key=value 行式）。
func Load(workspace string) (*Config, error) {
	cfg := defaults()

	home := os.Getenv("HAPPY_HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(h, ".happy")
		}
	}
	if home != "" {
		if err := applyFile(cfg, filepath.Join(home, "config.toml")); err != nil {
			return nil, err
		}
	}
	if workspace != "" {
		if err := applyFile(cfg, filepath.Join(workspace, ".happy", "settings.toml")); err != nil {
			return nil, err
		}
	}
	applyEnv(cfg, os.Getenv)
	return cfg, nil
}

func defaults() *Config {
	return &Config{
		Provider: ProviderConfig{
			Kind:        "openai",
			BaseURL:     "https://api.deepseek.com/v1",
			Model:       "deepseek-chat",
			APIKeyEnv:   "DEEPSEEK_API_KEY",
			ContextSize: 64000,
			MaxOutput:   8192,
		},
		Mode:      "default",
		MaxTurns:  200,
		MaxOutput: 8192,
		Profile:   "coding",
	}
}

// applyFile 解析极简 TOML（section + key=value），未知键报错（docs/08 §4.3）。
func applyFile(cfg *Config, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取配置 %s 失败: %w", path, err)
	}
	section := ""
	lines := strings.Split(string(data), "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			return fmt.Errorf("%s:%d 无法解析（缺少 =）", path, i+1)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		val = strings.Trim(val, `"'`)
		if err := setKey(cfg, section, key, val, path, i+1); err != nil {
			return err
		}
	}
	return nil
}

func setKey(cfg *Config, section, key, val, path string, ln int) error {
	full := key
	if section != "" {
		full = section + "." + key
	}
	switch full {
	case "provider.kind":
		cfg.Provider.Kind = val
	case "provider.base_url":
		cfg.Provider.BaseURL = val
	case "provider.model":
		cfg.Provider.Model = val
	case "provider.api_key_env":
		cfg.Provider.APIKeyEnv = val
	case "provider.context_window":
		cfg.Provider.ContextSize = atoiOr(cfg.Provider.ContextSize, val)
	case "modes.mode":
		cfg.Mode = val
	case "limits.max_turns":
		cfg.MaxTurns = atoiOr(cfg.MaxTurns, val)
	case "limits.max_output":
		cfg.MaxOutput = atoiOr(cfg.MaxOutput, val)
	case "profile":
		cfg.Profile = val
	default:
		return fmt.Errorf("%s:%d 未知配置项 %q（检查拼写）", path, ln, full)
	}
	return nil
}

func applyEnv(cfg *Config, get Env) {
	if v := get("HAPPY_MODEL"); v != "" {
		cfg.Provider.Model = v
	}
	if v := get("HAPPY_BASE_URL"); v != "" {
		cfg.Provider.BaseURL = v
	}
	if v := get("HAPPY_MODE"); v != "" {
		cfg.Mode = v
	}
	if cfg.Provider.APIKeyEnv != "" {
		cfg.Provider.APIKey = get(cfg.Provider.APIKeyEnv)
	}
}

func atoiOr(def int, s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}
