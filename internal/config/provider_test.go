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
