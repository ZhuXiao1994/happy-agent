package config

import (
	"os"
	"path/filepath"
	"testing"
)

// 里程碑 222：没写 context_window 时 ContextSize 必须是 0（未知），
// 不能再默认写死 64000——底栏会把它当模型真实上限显示。
func TestProviderContextSizeDefaultsUnknown(t *testing.T) {
	dir := t.TempDir()
	setDataHome(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
default_provider = "p"
[providers.p]
base_url = "https://x/v1"
model = "m"
api_key = "k"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.ContextSize != 0 {
		t.Fatalf("未配置 context_window 时 ContextSize 应为 0（未知），实得 %d", cfg.Provider.ContextSize)
	}
}

// 配置里写了 context_window 就照用（探针只在未知时接管）。
func TestProviderContextSizeFromConfig(t *testing.T) {
	dir := t.TempDir()
	setDataHome(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(`
default_provider = "p"
[providers.p]
base_url = "https://x/v1"
model = "m"
api_key = "k"
context_window = 131072
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.ContextSize != 131072 {
		t.Fatalf("应读取 context_window=131072，实得 %d", cfg.Provider.ContextSize)
	}
}
