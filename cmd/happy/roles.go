package main

// 阶段三：按角色（main / explore / summarizer / judge）解析模型路由与供应商独立费率。

import (
	"context"
	"os"
	"strings"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/llm"
	"happy-agent/internal/llm/openai"
)

// namedProviderModel 为任意 core.Model 附加配置层真实的 provider 名称，
// 供 UsageLedger 区分不同供应商并查找独立费率。
type namedProviderModel struct {
	inner    core.Model
	provider string
}

func wrapProviderModel(m core.Model, provider string) core.Model {
	if m == nil || strings.TrimSpace(provider) == "" {
		return m
	}
	return &namedProviderModel{inner: m, provider: strings.TrimSpace(provider)}
}

func (m *namedProviderModel) Name() string         { return m.inner.Name() }
func (m *namedProviderModel) ProviderName() string { return m.provider }
func (m *namedProviderModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	return m.inner.Stream(ctx, req)
}

type roleResolution struct {
	Model      core.Model
	Thinking   string
	Configured bool
}

// resolveRoleModel 按 cfg.Roles[role] 解析该角色应使用的模型与思考深度。
// 未配置该角色时返回 fallback（Configured=false），保证对旧配置 100% 兼容。
func resolveRoleModel(cfg *config.Config, role string, fallback core.Model) roleResolution {
	if cfg == nil {
		return roleResolution{Model: fallback}
	}
	rc, ok := cfg.Roles[role]
	if !ok || (rc.Provider == "" && rc.Model == "" && rc.Thinking == "") {
		return roleResolution{Model: fallback}
	}
	thinking := core.NormalizeThinkingLevel(rc.Thinking)
	// 只覆盖思考强度、不换模型时直接复用 fallback
	if rc.Provider == "" && rc.Model == "" {
		return roleResolution{Model: fallback, Thinking: thinking, Configured: true}
	}

	pc := cfg.Provider
	provName := pc.Name
	if rc.Provider != "" {
		if named, exists := cfg.Providers[rc.Provider]; exists {
			pc = named
			provName = rc.Provider
			if pc.APIKeyEnv != "" {
				if v := os.Getenv(pc.APIKeyEnv); v != "" {
					pc.APIKey = v
				}
			}
		} else {
			return roleResolution{Model: fallback, Thinking: thinking, Configured: false}
		}
	}
	modelID := pc.Model
	if rc.Model != "" {
		modelID = rc.Model
	}
	if pc.BaseURL == "" || modelID == "" {
		return roleResolution{Model: fallback, Thinking: thinking, Configured: false}
	}
	cli := openai.New(pc.BaseURL, pc.APIKey, modelID)
	return roleResolution{
		Model:      wrapProviderModel(llm.AsModel(cli, modelID), provName),
		Thinking:   thinking,
		Configured: true,
	}
}

// pricingForConfig 返回按供应商独立查表的费率函数（阶段三）。
// 不同供应商的费率不可互相假设：未配置费率的供应商严格返回 Known=false。
func pricingForConfig(cfg *config.Config) func(provider, model string) core.ModelPricing {
	if cfg == nil {
		return func(string, string) core.ModelPricing { return core.ModelPricing{} }
	}
	return func(provider, _ string) core.ModelPricing {
		if provider != "" {
			if pc, ok := cfg.Providers[provider]; ok {
				if pc.PriceInPerM > 0 || pc.PriceOutPerM > 0 {
					return core.ModelPricing{
						InputPerMillion:     pc.PriceInPerM,
						OutputPerMillion:    pc.PriceOutPerM,
						CacheReadPerMillion: pc.PriceCacheReadPerM,
						Known:               true,
					}
				}
				// 明确定义了该供应商但未配费率：不得借用默认/全局单价
				if provider != cfg.Provider.Name {
					return core.ModelPricing{Known: false}
				}
			}
		}
		// 仅在命中当前主供应商且配置了价格时使用主供应商/全局价格
		if provider == "" || provider == cfg.Provider.Name {
			inRate := cfg.Provider.PriceInPerM
			outRate := cfg.Provider.PriceOutPerM
			cacheRate := cfg.Provider.PriceCacheReadPerM
			if inRate == 0 && outRate == 0 {
				inRate = cfg.PriceInPerM
				outRate = cfg.PriceOutPerM
			}
			if inRate > 0 || outRate > 0 {
				return core.ModelPricing{
					InputPerMillion:     inRate,
					OutputPerMillion:    outRate,
					CacheReadPerMillion: cacheRate,
					Known:               true,
				}
			}
		}
		return core.ModelPricing{Known: false}
	}
}
