package main

import (
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
)

// TestPhase3_RoleRoutingConfigAndIndependentPricing 验证：
// 1. TOML 解析 [roles.{explore,summarizer,judge}] 与每个供应商独立费率；
// 2. resolveRoleModel 正确路由到各自供应商/模型与思考深度；
// 3. pricingForConfig 绝不跨供应商假设费率（未配费率供应商严格返回 Known=false）。
func TestPhase3_RoleRoutingConfigAndIndependentPricing(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	ws := t.TempDir()

	toml := `
default_provider = "fast"

[providers.fast]
kind = "openai"
base_url = "http://127.0.0.1:18001/v1"
model = "flash-v1"
api_key = "k-fast"
price_in_per_m = 0.2
price_out_per_m = 0.6
price_cache_read_per_m = 0.05

[providers.judge_prov]
kind = "openai"
base_url = "http://127.0.0.1:18002/v1"
model = "pro-v1"
api_key = "k-judge"
price_in_per_m = 5.0
price_out_per_m = 15.0

[providers.unpriced]
kind = "openai"
base_url = "http://127.0.0.1:18003/v1"
model = "local-m"

[roles.explore]
provider = "fast"
model = "flash-mini"
thinking = "low"

[roles.summarizer]
provider = "unpriced"
model = "local-m"

[roles.judge]
provider = "judge_prov"
model = "pro-v1"
thinking = "high"
`
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load(ws)
	if err != nil {
		t.Fatalf("config.Load 失败: %v", err)
	}

	exp := resolveRoleModel(cfg, "explore", nil)
	if !exp.Configured || exp.Model == nil || exp.Model.Name() != "flash-mini" || exp.Thinking != "low" {
		t.Fatalf("explore 角色解析异常: %+v", exp)
	}
	if pi, ok := exp.Model.(core.ProviderInfo); !ok || pi.ProviderName() != "fast" {
		t.Fatalf("explore 角色 provider 应为 fast")
	}

	judge := resolveRoleModel(cfg, "judge", nil)
	if !judge.Configured || judge.Model == nil || judge.Model.Name() != "pro-v1" || judge.Thinking != "high" {
		t.Fatalf("judge 角色解析异常: %+v", judge)
	}

	pricing := pricingForConfig(cfg)
	pf := pricing("fast", "flash-v1")
	if !pf.Known || pf.InputPerMillion != 0.2 || pf.CacheReadPerMillion != 0.05 {
		t.Fatalf("fast 费率错误: %+v", pf)
	}
	pj := pricing("judge_prov", "pro-v1")
	if !pj.Known || pj.InputPerMillion != 5.0 || pj.OutputPerMillion != 15.0 {
		t.Fatalf("judge_prov 费率错误: %+v", pj)
	}
	pu := pricing("unpriced", "local-m")
	if pu.Known {
		t.Fatalf("未配费率的供应商严禁借用默认供应商费率，实得: %+v", pu)
	}
}
