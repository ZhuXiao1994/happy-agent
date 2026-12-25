package config

import (
	"strings"
	"testing"
)

func TestUpsertProviderPricingAndContextRoundTrip(t *testing.T) {
	p := writeTemp(t, `# 顶部注释应保留
default_provider = "flash"
`)
	err := UpsertProvider(p, ProviderConfig{
		Name:               "flash",
		Kind:               "openai",
		BaseURL:            "https://api.example.com/v1",
		Model:              "deepseek-flash",
		APIKeyEnv:          "DEMO_KEY",
		ContextSize:        128000,
		PriceInPerM:        0.28,
		PriceOutPerM:       0.42,
		PriceCacheReadPerM: 0.028,
	}, false)
	if err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}

	cfg := defaults()
	if err := applyFile(cfg, p); err != nil {
		t.Fatalf("applyFile: %v", err)
	}
	got, ok := cfg.Providers["flash"]
	if !ok {
		t.Fatalf("未读取到 flash provider")
	}
	if got.ContextSize != 128000 {
		t.Errorf("ContextSize = %d, want 128000", got.ContextSize)
	}
	if got.PriceInPerM != 0.28 || got.PriceOutPerM != 0.42 || got.PriceCacheReadPerM != 0.028 {
		t.Errorf("pricing mismatch: got (%v, %v, %v)", got.PriceInPerM, got.PriceOutPerM, got.PriceCacheReadPerM)
	}

	// 清零费率后重写，确保旧单价行不会残留
	got.PriceInPerM = 0
	got.PriceOutPerM = 0
	got.PriceCacheReadPerM = 0
	if err := UpsertProvider(p, got, false); err != nil {
		t.Fatalf("UpsertProvider clear: %v", err)
	}
	raw := read(t, p)
	if strings.Contains(raw, "price_in_per_m") || strings.Contains(raw, "price_out_per_m") || strings.Contains(raw, "price_cache_read_per_m") {
		t.Errorf("清零后不应保留旧单价行:\n%s", raw)
	}
	if !strings.Contains(raw, "# 顶部注释应保留") {
		t.Errorf("顶部注释丢失:\n%s", raw)
	}
}

func TestSaveRoleRoundTripAndDelete(t *testing.T) {
	p := writeTemp(t, `# 配置注释
default_provider = "flash"

[providers.flash]
kind = "openai"
model = "deepseek-flash"
`)
	if err := SaveRole(p, "judge", RoleConfig{Provider: "pro", Model: "gpt-5", Thinking: "high"}); err != nil {
		t.Fatalf("SaveRole judge: %v", err)
	}
	if err := SaveRole(p, "explore", RoleConfig{Provider: "flash", Thinking: "low"}); err != nil {
		t.Fatalf("SaveRole explore: %v", err)
	}

	cfg := defaults()
	if err := applyFile(cfg, p); err != nil {
		t.Fatalf("applyFile: %v", err)
	}
	if j := cfg.Roles["judge"]; j.Provider != "pro" || j.Model != "gpt-5" || j.Thinking != "high" {
		t.Errorf("judge role mismatch: %+v", j)
	}
	if e := cfg.Roles["explore"]; e.Provider != "flash" || e.Model != "" || e.Thinking != "low" {
		t.Errorf("explore role mismatch: %+v", e)
	}

	// 置空 judge 应删除 [roles.judge] 段，保留 [roles.explore] 与注释
	if err := SaveRole(p, "judge", RoleConfig{}); err != nil {
		t.Fatalf("SaveRole clear judge: %v", err)
	}
	raw := read(t, p)
	if strings.Contains(raw, "[roles.judge]") {
		t.Errorf("清空后应移除 [roles.judge]:\n%s", raw)
	}
	if !strings.Contains(raw, "[roles.explore]") || !strings.Contains(raw, "# 配置注释") {
		t.Errorf("其它段落或注释不应受损:\n%s", raw)
	}

	// 未知角色名应返回错误
	if err := SaveRole(p, "unknown_role", RoleConfig{Model: "x"}); err == nil {
		t.Errorf("未知角色应报错")
	}
}
