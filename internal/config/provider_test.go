package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMultiProviderSelect(t *testing.T) {
	dir := t.TempDir()
	// HAPPY_HOME 指向临时目录
	t.Setenv("HAPPY_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
default_provider = "cc"
[providers.cc]
kind = "openai"
base_url = "https://api.commandcode.ai/provider/v1"
model = "deepseek/deepseek-v4.1-flash"
api_key = "sk-test-cc"
[providers.ds]
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key_env = "DS_KEY"
`), 0o644)

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.BaseURL != "https://api.commandcode.ai/provider/v1" {
		t.Fatalf("base_url=%s", cfg.Provider.BaseURL)
	}
	if cfg.Provider.Model != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("model=%s", cfg.Provider.Model)
	}
	if cfg.Provider.APIKey != "sk-test-cc" {
		t.Fatalf("api_key 未解析: %q", cfg.Provider.APIKey)
	}
	if _, ok := cfg.Providers["ds"]; !ok {
		t.Fatal("应存在 ds 供应商")
	}
}

func TestEnvKeyOverridesFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HAPPY_HOME", dir)
	t.Setenv("MY_KEY", "from-env")
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
default_provider = "p"
[providers.p]
base_url = "https://x/v1"
model = "m"
api_key = "from-file"
api_key_env = "MY_KEY"
`), 0o644)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.APIKey != "from-env" {
		t.Fatalf("环境变量应优先: %q", cfg.Provider.APIKey)
	}
}

func TestUnknownProvider(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HAPPY_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
default_provider = "nope"
[providers.p]
base_url = "https://x/v1"
`), 0o644)
	if _, err := Load(""); err == nil {
		t.Fatal("未定义的 default_provider 应报错")
	}
}

// 环境变量必须能覆盖配置文件里的 provider 设置。
// 真实缺陷：applyEnv 在 ResolveProvider 之前执行，被命名 provider 覆盖掉，
// 导致 HAPPY_BASE_URL / HAPPY_MODEL 完全无效（E2E 测试因此打到真实 API）。
func TestEnvOverridesProviderConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HAPPY_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
default_provider = "cc"
[providers.cc]
base_url = "https://real.example.com/v1"
model = "real-model"
api_key = "k"
`), 0o644)

	t.Setenv("HAPPY_BASE_URL", "http://127.0.0.1:9999/v1")
	t.Setenv("HAPPY_MODEL", "override-model")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.BaseURL != "http://127.0.0.1:9999/v1" {
		t.Fatalf("HAPPY_BASE_URL 未生效，实得 %q", cfg.Provider.BaseURL)
	}
	if cfg.Provider.Model != "override-model" {
		t.Fatalf("HAPPY_MODEL 未生效，实得 %q", cfg.Provider.Model)
	}
}

// 无环境变量时仍使用配置。
func TestNoEnvUsesConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HAPPY_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
[provider]
base_url = "https://from-file/v1"
model = "file-model"
`), 0o644)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.BaseURL != "https://from-file/v1" {
		t.Fatalf("应使用配置值，实得 %q", cfg.Provider.BaseURL)
	}
}
