package main

import (
	"context"
	"strings"
	"time"

	"happy-agent/internal/llm/openai"
)

// 上下文窗口探测（里程碑 222）。
//
// 用户反馈：底栏显示 `上下文 0/64k`，"64k 应该增加探针来获取，而不是自己随便写一个"。
// 事实上部分网关（openkodo / OpenRouter 风格 / amr-link）的 `/models` 响应里就带
// 模型上下文长度（顶层 context_length，或 metadata / top_provider 下），
// 之前的探针只在 /provider 编辑时调用，启动与 /model、/provider 切换都没用上，
// 于是底栏一直显示配置默认值 64000。
//
// 这里统一成一个探针函数：
//   - 启动时 ContextSize 未知（0）→ 探；
//   - /model 切换模型 → 探新模型；
//   - /provider 切换/设默认 → 用目标 provider 配置里的值，缺省则探。
// 探测失败返回 0，调用方**不要**用拍脑袋的数覆盖，
// 只让自动压缩用保守兜底预算（fallbackContextSize，不显示）。

const (
	// contextProbeTimeout 是整个探测（含端点回退与重试）的总超时。
	// 网关不支持 /models 时会超时返回 0，不能让启动/切模型卡太久。
	contextProbeTimeout = 4 * time.Second
	// fallbackContextSize 仅在探针没拿到上下文窗口时给自动压缩当预算基准。
	// 它**不会**显示到状态栏（显示仍为未知），避免把估计值冒充模型上限。
	fallbackContextSize = 64000
)

// probeContextWindowWithModels 用网关 `/models` 元数据探测指定模型的上下文窗口，
// 同时顺带返回拉到的完整模型 ID 列表（供模型缓存落盘，零额外请求）。
func probeContextWindowWithModels(baseURL, apiKey, model string) (int, []string) {
	if strings.TrimSpace(baseURL) == "" || strings.TrimSpace(model) == "" {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), contextProbeTimeout)
	defer cancel()
	caps, err := openai.FetchModelCaps(ctx, baseURL, apiKey)
	if err != nil {
		return 0, nil
	}
	var (
		limit  int
		models = make([]string, 0, len(caps))
	)
	for _, c := range caps {
		if c.ID != "" {
			models = append(models, c.ID)
		}
		if c.ID == model && c.ContextLimit > 0 {
			limit = c.ContextLimit
		}
	}
	return limit, models
}

// probeContextWindow 用网关 `/models` 元数据探测指定模型的上下文窗口（>0 表示拿到）。
// 任何失败都返回 0（静默）：配置里手写的 context_window 仍然有效。
func probeContextWindow(baseURL, apiKey, model string) int {
	limit, _ := probeContextWindowWithModels(baseURL, apiKey, model)
	return limit
}

// resolveProviderContextSize 决定切换 provider / 编辑当前 provider 后该用哪个窗口：
// provider 配置里已有值（手写，或本进程里上次探测缓存下来的）→ 直接用；
// 为 0（未知）→ 现场探针。返回 0 表示未知。
func resolveProviderContextSize(configured int, baseURL, apiKey, model string) int {
	if configured > 0 {
		return configured
	}
	return probeContextWindow(baseURL, apiKey, model)
}

// effectiveContextSize 把"未知"（0）换成保守兜底，只用于自动压缩/子 agent 预算计算。
// 状态栏显示的是 cfg.Provider.ContextSize 原值（0 时不显示上限），不经过这里。
func effectiveContextSize(cs int) int {
	if cs > 0 {
		return cs
	}
	return fallbackContextSize
}
