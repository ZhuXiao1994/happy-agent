// Package config 负责配置加载与四级合并（docs/08 §4.1）。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"happy-agent/internal/homedir"
)

// Config 是合并后的最终配置。
type Config struct {
	Provider ProviderConfig
	// Providers 是全部已配置的供应商（name -> 配置）。
	Providers map[string]ProviderConfig
	// DefaultProvider 是默认供应商名（为空则用 Provider）。
	DefaultProvider string
	// Roles 是按角色配置的模型路由（阶段三：main / explore / summarizer / judge，可选）。
	Roles map[string]RoleConfig

	Mode             string // plan | default | yolo | goal | loop
	ModeExplicit     bool   // 是否由配置文件或环境变量显式指定（区分系统默认值）
	Approval         string // read-only | ask | auto（可选正交覆盖）
	ApprovalExplicit bool   // 是否由配置文件或环境变量显式指定
	MaxTurns         int
	MaxOutput        int
	Profile          string

	// 上下文
	RepoMap       bool // 是否附加 repo map
	RepoMapBudget int  // repo map token 预算
	ContextBudget int  // 历史可用 token 上限（0 = 按 ContextSize 推算）
	Subagent      bool // 是否启用 subagent（Task 工具）

	// 成本预算（T5，可选）
	MaxBudgetUSD float64 // 0 = 不限制
	PriceInPerM  float64 // 每百万输入 token 单价（美元）
	// GoalMaxMinutes 是 goal 模式的时长上限（分钟），0 用默认 20 分钟
	GoalMaxMinutes int
	// LoopMaxRounds / LoopMaxMinutes 是 loop 模式的默认最大优化轮数与时长上限（docs/design/23-loop-mode.md）
	LoopMaxRounds  int
	LoopMaxMinutes int
	PriceOutPerM   float64 // 每百万输出 token 单价（美元）

	// MCP servers（docs/09 §3）
	MCPServers []MCPServerConfig
	// MCPToolBudget 是所有 MCP 工具描述 + schema 的估算 token 总预算（docs/09 §5）。
	// 0 = 用默认 4000。超预算时把未被提及的工具降级为"首句"省略（T3）。
	MCPToolBudget int

	// Notify 是跨平台任务完成 / 权限审批阻塞的消息通知配置（docs/design/22 §一）。
	Notify NotifyConfig
}

// NotifyConfig 控制任务完成、审批阻塞与异常中断时的跨平台通知行为。
type NotifyConfig struct {
	Enabled    bool   // 总开关
	MinSeconds int    // 完成/出错通知的最短耗时阈值（秒）；审批阻塞恒立即通知
	OnDone     bool   // 任务完成时通知
	OnApproval bool   // 等待权限审批时通知
	OnError    bool   // 执行失败/中断时通知
	Sound      bool   // 是否带提示音
	Channel    string // auto | os | terminal | flash | web | off
}

// MCPServerConfig 是一个 MCP server 的配置。
type MCPServerConfig struct {
	Name    string
	Command string
	Args    []string
	Env     map[string]string
	// URL 是 Streamable HTTP 远程端点（docs/09 §2 P1 / T2）。非空则走 HTTP，
	// 忽略 Command，不起本地子进程。
	URL string
	// Headers 是 HTTP 传输附加请求头（如 Authorization）。
	Headers map[string]string
	Prefix  string
	Enabled bool
}

// RoleConfig 描述单个角色（main / explore / summarizer / judge）的模型与推理强度覆盖（阶段三）。
type RoleConfig struct {
	Provider string // 可选：指定供应商名（留空复用默认/当前供应商）
	Model    string // 可选：指定模型 ID（留空复用该供应商默认模型）
	Thinking string // 可选：off | low | medium | high | max
}

// ProviderConfig 是单个 provider 的配置。
type ProviderConfig struct {
	Name        string // 供应商名，如 "commandcode"
	Kind        string // openai
	BaseURL     string
	Model       string
	APIKeyEnv   string
	APIKey      string // 直接填写（优先级低于 env）；合并后填充
	ContextSize int
	MaxOutput   int
	// 供应商独立费率（美元/百万 token，阶段三）；0 表示未单独配置，绝不跨供应商假设。
	PriceInPerM        float64
	PriceOutPerM       float64
	PriceCacheReadPerM float64
	// Disabled 为 true 时该 provider 被禁用（/provider 里可切换）。
	// 用"禁用"而非"启用"，这样零值(未写该键)=启用，符合直觉。
	Disabled bool
}

// Env 注入环境变量读取，便于测试。
type Env func(string) string

// Load 读取配置：默认值 -> 全局 config.toml -> 项目 settings.toml -> 环境变量。
// 为避免引入 TOML 依赖，v1 使用极简 .happy.toml（key=value 行式）。
func Load(workspace string) (*Config, error) {
	cfg := defaults()

	home := homedir.Get()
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
	// 顺序很重要：先应用环境变量里的 provider 选择，再解析 provider，
	// 最后再应用一次 model/base_url 覆盖——否则命名 provider 的配置会盖掉环境变量。
	applyEnv(cfg, os.Getenv)
	if err := cfg.ResolveProvider(); err != nil {
		return nil, err
	}
	// 环境变量优先级最高（docs/08 §4.1 第 4 级），必须在 ResolveProvider 之后再应用
	applyProviderEnvOverrides(cfg, os.Getenv)
	return cfg, nil
}

// applyProviderEnvOverrides 让 HAPPY_MODEL / HAPPY_BASE_URL 覆盖配置文件，
// 这在测试与临时切换端点时是必需的。
func applyProviderEnvOverrides(c *Config, get Env) {
	if v := get("HAPPY_MODEL"); v != "" {
		c.Provider.Model = v
	}
	if v := get("HAPPY_BASE_URL"); v != "" {
		c.Provider.BaseURL = v
	}
	if v := get("HAPPY_API_KEY"); v != "" {
		c.Provider.APIKey = v
	}
}

// resolveProvider 选中最终生效的 provider，并解析其 API key。
// ResolveProvider 选中最终生效的 provider，并解析其 API key。
func (c *Config) ResolveProvider() error {
	name := c.DefaultProvider
	if name == "" {
		name = c.Provider.Name
	}
	if name != "" {
		if p, ok := c.Providers[name]; ok {
			// 用命名 provider 覆盖（字段为空则保留顶层值）
			if p.BaseURL != "" || p.Model != "" || p.APIKey != "" || p.APIKeyEnv != "" {
				merged := c.Provider
				if p.Kind != "" {
					merged.Kind = p.Kind
				}
				if p.BaseURL != "" {
					merged.BaseURL = p.BaseURL
				}
				if p.Model != "" {
					merged.Model = p.Model
				}
				if p.APIKeyEnv != "" {
					merged.APIKeyEnv = p.APIKeyEnv
				}
				if p.APIKey != "" {
					merged.APIKey = p.APIKey
				}
				if p.ContextSize > 0 {
					merged.ContextSize = p.ContextSize
				}
				if p.MaxOutput > 0 {
					merged.MaxOutput = p.MaxOutput
				}
				if p.PriceInPerM > 0 {
					merged.PriceInPerM = p.PriceInPerM
				}
				if p.PriceOutPerM > 0 {
					merged.PriceOutPerM = p.PriceOutPerM
				}
				if p.PriceCacheReadPerM > 0 {
					merged.PriceCacheReadPerM = p.PriceCacheReadPerM
				}
				merged.Name = name
				c.Provider = merged
			}
		} else {
			return fmt.Errorf("default_provider %q 未在 [providers.%s] 中定义", name, name)
		}
	}
	// API key 优先取环境变量，回退到直接填写值
	if c.Provider.APIKeyEnv != "" {
		if v := os.Getenv(c.Provider.APIKeyEnv); v != "" {
			c.Provider.APIKey = v
		}
	}
	return nil
}

func defaults() *Config {
	return &Config{
		Provider: ProviderConfig{
			Kind:      "openai",
			BaseURL:   "https://api.deepseek.com/v1",
			Model:     "deepseek-chat",
			APIKeyEnv: "DEEPSEEK_API_KEY",
			// 0 = 未知：不要写死一个"看起来像真的"上下文上限（旧值是 64000）。
			// 启动与切换模型/供应商时用网关 /models 元数据探针取真实值
			// （probeContextWindow，里程碑 222）；探不到就保持未知，
			// 底栏只显示已用量，自动压缩用保守兜底预算。
			ContextSize: 0,
			MaxOutput:   8192,
		},
		Providers: map[string]ProviderConfig{},
		Roles:     map[string]RoleConfig{},
		Mode:      "default",
		MaxTurns:  200,
		MaxOutput: 8192,
		Profile:   "coding",

		// 默认关闭（里程碑 215）：repomap 只认 .go/.py/.ts/.js/.rs/.java 六种扩展名，
		// 排序只是"符号数降序"，且一次生成、会话内不过期；对工具循环式 agent，
		// 它省下的探索轮次换不回每轮的 ~4K token 和"启动必须先扫全盘"的风险。
		// 本仓库实测 455 文件 → 渲染 12,049 字符（≈4,000 token，已超 3,000 预算）；
		// 在主目录启动曾扫 169,788 文件、耗时 3m49s（见 docs/design/04-context.md §2.6）。
		// 需要时用 context.repo_map = true 显式开启。
		RepoMap:        false,
		RepoMapBudget:  3000,
		ContextBudget:  0,
		Subagent:       true,
		MaxBudgetUSD:   0,
		GoalMaxMinutes: 20,
		LoopMaxRounds:  5,
		LoopMaxMinutes: 20,
		MCPToolBudget:  4000,
		Notify: NotifyConfig{
			Enabled:    true,
			MinSeconds: 10,
			OnDone:     true,
			OnApproval: true,
			OnError:    true,
			Sound:      true,
			Channel:    "auto",
		},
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
			isArray := strings.HasPrefix(line, "[[")
			sec := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(line, "]"), "["), "]"))
			if isArray {
				sec = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "[["), "]]"))
				// 数组表：新建一项
				if sec == "mcp.servers" {
					cfg.MCPServers = append(cfg.MCPServers, MCPServerConfig{Enabled: true})
					section = "mcp.servers#current"
					continue
				}
			}
			section = sec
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
	// 顶层键
	if section == "" {
		switch key {
		case "default_provider":
			cfg.DefaultProvider = val
			return nil
		case "mode":
			cfg.Mode = val
			if strings.TrimSpace(val) != "" {
				cfg.ModeExplicit = true
			}
			return nil
		case "approval":
			cfg.Approval = val
			if strings.TrimSpace(val) != "" {
				cfg.ApprovalExplicit = true
			}
			return nil
		case "profile":
			cfg.Profile = val
			return nil
		case "max_turns":
			cfg.MaxTurns = atoiOr(cfg.MaxTurns, val)
			return nil
		case "max_output":
			cfg.MaxOutput = atoiOr(cfg.MaxOutput, val)
			return nil
		}
	}

	// [[mcp.servers]] 数组表
	if section == "mcp.servers#current" {
		if len(cfg.MCPServers) == 0 {
			return fmt.Errorf("%s:%d mcp.servers 段落状态错误", path, ln)
		}
		cur := &cfg.MCPServers[len(cfg.MCPServers)-1]
		switch key {
		case "name":
			cur.Name = val
		case "command":
			cur.Command = val
		case "args":
			cur.Args = parseArray(val)
		case "url":
			cur.URL = val
		case "headers":
			// 内联表：headers = { Authorization = "Bearer xxx" }
			m, perr := parseInlineEnv(val)
			if perr != nil {
				return fmt.Errorf("%s:%d mcp.servers.headers 解析失败: %w", path, ln, perr)
			}
			cur.Headers = m
		case "tool_prefix":
			cur.Prefix = val
		case "enabled":
			cur.Enabled = val == "true" || val == "1"
		case "env":
			// 内联表：env = { KEY = "VALUE", KEY2 = "${ENV_VAR}" }
			// docs/09 §3 承诺支持（如 GITHUB_TOKEN）。此前解析器只有结构体字段
			// 却没有任何 case 读取 env，导致**配置里写的 env 永远读不进来**——
			// MCP server 拿不到它需要的令牌/缓存路径，连接失败还看不出原因。
			m, perr := parseInlineEnv(val)
			if perr != nil {
				return fmt.Errorf("%s:%d mcp.servers.env 解析失败: %w", path, ln, perr)
			}
			cur.Env = m
		default:
			return fmt.Errorf("%s:%d 未知配置项 %q（检查拼写）", path, ln, "mcp.servers."+key)
		}
		return nil
	}

	// [providers.<name>] 段
	if strings.HasPrefix(section, "providers.") {
		name := strings.TrimPrefix(section, "providers.")
		if name == "" {
			return fmt.Errorf("%s:%d [providers.] 缺少供应商名", path, ln)
		}
		p := cfg.Providers[name]
		p.Name = name
		switch key {
		case "kind":
			p.Kind = val
		case "base_url":
			p.BaseURL = val
		case "model":
			p.Model = val
		case "api_key_env":
			p.APIKeyEnv = val
		case "api_key":
			p.APIKey = val
		case "context_window":
			p.ContextSize = atoiOr(p.ContextSize, val)
		case "max_output":
			p.MaxOutput = atoiOr(p.MaxOutput, val)
		case "price_in_per_m":
			p.PriceInPerM = atofOr(p.PriceInPerM, val)
		case "price_out_per_m":
			p.PriceOutPerM = atofOr(p.PriceOutPerM, val)
		case "price_cache_read_per_m":
			p.PriceCacheReadPerM = atofOr(p.PriceCacheReadPerM, val)
		case "disabled":
			p.Disabled = val == "true" || val == "1"
		default:
			return fmt.Errorf("%s:%d 未知配置项 %q（检查拼写）", path, ln, section+"."+key)
		}
		cfg.Providers[name] = p
		return nil
	}

	// [roles.<role>] 段（阶段三：main / explore / summarizer / judge）
	if strings.HasPrefix(section, "roles.") {
		role := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(section, "roles.")))
		switch role {
		case "main", "explore", "summarizer", "judge":
		default:
			return fmt.Errorf("%s:%d 未知角色 %q（可用: main | explore | summarizer | judge）", path, ln, role)
		}
		if cfg.Roles == nil {
			cfg.Roles = map[string]RoleConfig{}
		}
		rc := cfg.Roles[role]
		switch key {
		case "provider":
			rc.Provider = val
		case "model":
			rc.Model = val
		case "thinking":
			rc.Thinking = strings.ToLower(strings.TrimSpace(val))
		default:
			return fmt.Errorf("%s:%d 未知配置项 %q（检查拼写）", path, ln, section+"."+key)
		}
		cfg.Roles[role] = rc
		return nil
	}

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
	case "provider.api_key":
		cfg.Provider.APIKey = val
	case "provider.context_window":
		cfg.Provider.ContextSize = atoiOr(cfg.Provider.ContextSize, val)
	case "modes.mode":
		cfg.Mode = val
		if strings.TrimSpace(val) != "" {
			cfg.ModeExplicit = true
		}
	case "modes.approval":
		cfg.Approval = val
		if strings.TrimSpace(val) != "" {
			cfg.ApprovalExplicit = true
		}
	case "modes.loop.max_rounds", "limits.loop_max_rounds":
		cfg.LoopMaxRounds = atoiOr(cfg.LoopMaxRounds, val)
	case "modes.loop.max_minutes", "limits.loop_max_minutes":
		cfg.LoopMaxMinutes = atoiOr(cfg.LoopMaxMinutes, val)
	case "limits.max_turns":
		cfg.MaxTurns = atoiOr(cfg.MaxTurns, val)
	case "limits.goal_max_minutes":
		cfg.GoalMaxMinutes = atoiOr(cfg.GoalMaxMinutes, val)
	case "limits.max_budget_usd":
		cfg.MaxBudgetUSD = atofOr(cfg.MaxBudgetUSD, val)
	case "limits.price_in_per_m":
		cfg.PriceInPerM = atofOr(cfg.PriceInPerM, val)
	case "limits.price_out_per_m":
		cfg.PriceOutPerM = atofOr(cfg.PriceOutPerM, val)
	case "limits.max_output":
		cfg.MaxOutput = atoiOr(cfg.MaxOutput, val)
	case "profile":
		cfg.Profile = val
	case "context.repo_map":
		cfg.RepoMap = val == "true" || val == "1"
	case "context.repo_map_budget_tokens":
		cfg.RepoMapBudget = atoiOr(cfg.RepoMapBudget, val)
	case "context.subagent":
		cfg.Subagent = val == "true" || val == "1"
	case "context.budget":
		cfg.ContextBudget = atoiOr(cfg.ContextBudget, val)
	case "context.mcp_tool_budget_tokens":
		cfg.MCPToolBudget = atoiOr(cfg.MCPToolBudget, val)
	case "notify.enabled":
		cfg.Notify.Enabled = val == "true" || val == "1"
	case "notify.min_seconds":
		n := atoiOr(cfg.Notify.MinSeconds, val)
		if n < 0 {
			n = 0
		}
		cfg.Notify.MinSeconds = n
	case "notify.on_done":
		cfg.Notify.OnDone = val == "true" || val == "1"
	case "notify.on_approval":
		cfg.Notify.OnApproval = val == "true" || val == "1"
	case "notify.on_error":
		cfg.Notify.OnError = val == "true" || val == "1"
	case "notify.sound":
		cfg.Notify.Sound = val == "true" || val == "1"
	case "notify.channel":
		cfg.Notify.Channel = strings.ToLower(strings.TrimSpace(val))
	default:
		return fmt.Errorf("%s:%d 未知配置项 %q（检查拼写）", path, ln, full)
	}
	return nil
}

func applyEnv(cfg *Config, get Env) {
	if v := get("HAPPY_PROVIDER"); v != "" {
		cfg.DefaultProvider = v
	}
	if v := get("HAPPY_MODEL"); v != "" {
		cfg.Provider.Model = v
	}
	if v := get("HAPPY_BASE_URL"); v != "" {
		cfg.Provider.BaseURL = v
	}
	if v := get("HAPPY_MODE"); v != "" {
		cfg.Mode = v
		cfg.ModeExplicit = true
	}
	if v := get("HAPPY_APPROVAL"); v != "" {
		cfg.Approval = v
		cfg.ApprovalExplicit = true
	}
	if v := get("HAPPY_NOTIFY_ENABLED"); v != "" {
		low := strings.ToLower(strings.TrimSpace(v))
		cfg.Notify.Enabled = low == "true" || low == "1" || low == "on"
	}
	if v := get("HAPPY_NOTIFY_CHANNEL"); v != "" {
		cfg.Notify.Channel = strings.ToLower(strings.TrimSpace(v))
	}
	if v := get("HAPPY_NOTIFY_MIN_SECONDS"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 0 {
			cfg.Notify.MinSeconds = n
		}
	}
}

func atofOr(def float64, s string) float64 {
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return v
	}
	return def
}

func atoiOr(def int, s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}

// parseArray 解析 TOML 内联数组 ["a", "b"]。
func parseArray(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		p = strings.Trim(p, `"'`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseInlineEnv 解析内联表 env = { KEY = "VALUE", KEY2 = "${ENV_VAR}" }。
//
// 支持：
//   - 基本形式 KEY = "VALUE"
//   - ${VAR} 形式的**环境变量展开**（取 os.Getenv；未设置则空串）
//   - 未加引号的值也接受
//   - 空表 {} → nil
//
// 为什么需要展开：docs/09 的示例正是
// `env = { GITHUB_TOKEN = "${GITHUB_TOKEN}" }`——把宿主的令牌透传给 server，
// 而不是把令牌硬编码进配置文件。这是凭据处理的正确姿势。
func parseInlineEnv(s string) (map[string]string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	out := map[string]string{}
	// 按顶层逗号切分（值里若含逗号会被引号包住，这里简单按逗号切再还原引号，
	// 足够覆盖 env 的常见用法；值内包含裸逗号的情况极少且可用引号规避）。
	for _, pair := range splitTopLevel(s, ',') {
		p := strings.TrimSpace(pair)
		if p == "" {
			continue
		}
		eq := strings.IndexByte(p, '=')
		if eq < 0 {
			return nil, fmt.Errorf("环境变量项缺少 = : %q", p)
		}
		k := strings.TrimSpace(p[:eq])
		v := strings.TrimSpace(p[eq+1:])
		v = strings.Trim(v, `"'`)
		k = strings.Trim(k, `"'`)
		if k == "" {
			return nil, fmt.Errorf("环境变量名为空: %q", p)
		}
		out[k] = expandEnvRefs(v)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// splitTopLevel 按 sep 切分，但忽略被单/双引号包裹的 sep。
func splitTopLevel(s string, sep byte) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			cur.WriteByte(c)
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			cur.WriteByte(c)
		case sep:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	parts = append(parts, cur.String())
	return parts
}

// expandEnvRefs 展开 ${VAR} / $VAR 形式的环境变量引用。
func expandEnvRefs(s string) string {
	if !strings.Contains(s, "$") {
		return s
	}
	return os.Expand(s, func(k string) string { return os.Getenv(k) })
}

// ApplyFileForTest 供其他包的测试读取配置文件（里程碑 160）。//
// applyFile 是包内函数，cmd/happy 的测试需要验证"配置解析后的状态"，
// 但它无法直接调用。这里开一个最小出口，只在测试语境用。
func ApplyFileForTest(cfg *Config, path string) error { return applyFile(cfg, path) }

// Defaults 返回内置默认配置（供测试构造初始状态）。
func Defaults() *Config { return defaults() }
