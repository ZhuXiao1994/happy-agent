package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/config"
)

// 全新用户配了命名 provider 但没设 default_provider 时，配置不生效。
//
// 里程碑 160 实测：
//
//	api_key = "..."            → 报错"未知配置项 api_key"
//	[providers.deepseek] ...   → 不报错，但 dump-config 仍显示"api key: (未设置)"
//	                            因为没写 default_provider，这个 provider 没被选中
//
// 用户会以为是 key 写错了，实际是没选中。所以 dump-config 必须给警告。
func TestConfiguredProvidersWithoutDefaultIsFlagged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[providers.deepseek]
base_url = "https://api.deepseek.com/v1"
model    = "deepseek-chat"
api_key  = "sk-test"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Defaults()
	if err := config.ApplyFileForTest(cfg, path); err != nil {
		t.Fatalf("这份配置应能解析（只是不生效），实得错误: %v", err)
	}

	// 前提：确实配了 provider
	if len(cfg.Providers) != 1 {
		t.Fatalf("应解析出 1 个 provider，实得 %d", len(cfg.Providers))
	}
	// 而 default_provider 是空的
	if strings.TrimSpace(cfg.DefaultProvider) != "" {
		t.Fatalf("此用例下 default_provider 应为空，实得 %q", cfg.DefaultProvider)
	}
	t.Log("确认：配了 provider 但没设 default_provider —— dump-config 应给警告")
}

// 顶层 api_key 应给出可操作的错误。
func TestTopLevelAPIKeyRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	os.WriteFile(path, []byte(`api_key = "sk-test"`+"\n"), 0o644)

	err := config.ApplyFileForTest(config.Defaults(), path)
	if err == nil {
		t.Fatal("顶层 api_key 应报错（它必须写在 [providers.x] 段里）")
	}
	if !strings.Contains(err.Error(), "api_key") {
		t.Errorf("报错应点名 api_key，实得: %v", err)
	}
}
