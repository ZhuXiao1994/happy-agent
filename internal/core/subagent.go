package core

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// SubagentConfig 是 subagent 的配置（docs/04 §4 & 阶段三）。
type SubagentConfig struct {
	Model         Model
	Tools         ToolRunner // 应是只读工具集
	System        string
	MaxTurns      int
	MaxTokens     int
	ContextBudget int
	// MaxDuration 是子代理的时长上限；<=0 用 defaultSubagentTimeout（5 分钟）。
	MaxDuration time.Duration
	// 阶段三/v1.13-C：独立探索推理强度、共享用量账本与共享任务预算控制器
	ReasoningEffort string
	UsageLedger     *UsageLedger
	Cost            *CostTracker
	PricingFor      func(provider, model string) ModelPricing
	SessionID       string
	TaskID          string
}

// SubagentResult 是探索结果。
type SubagentResult struct {
	Report string
	Tokens int
	Turns  int
	Err    error
}

// exploreSystem 是探索型 subagent 的 system prompt（docs/04 §4.3）。
const exploreSystem = `You are an exploration subagent. Your job is to find information in the
codebase and report it back concisely.

You have read-only tools. You CANNOT modify files.
Explore thoroughly but efficiently: use Grep to locate candidates, then Read
only the necessary ranges.

Your final answer MUST be a structured report:
## Answer
<direct answer to the question, 1-3 sentences>
## Evidence
<bullet list: file:line — what it shows>
## Files worth reading
<bullet list of paths the caller should read for details>

Be concise. Your entire report must be under 500 words.
Do not include large code blocks.`

// defaultSubagentTimeout 是子代理的默认时长上限。
//
// 子代理原本只有 30 轮上限，没有墙钟约束——30 轮各等一次慢模型响应，
// 主 agent 会被卡住很久且无法中断（用户只能 Ctrl+C 杀掉整轮）。
const defaultSubagentTimeout = 5 * time.Minute

// RunExplore 跑一次探索型 subagent（上下文隔离，docs/04 §4.2）。
func RunExplore(ctx context.Context, cfg SubagentConfig, question string) SubagentResult {
	if rc, ok := taskRuntimeContextFrom(ctx); ok {
		if rc.TaskID != "" {
			cfg.TaskID = rc.TaskID
		}
		if rc.SessionID != "" {
			cfg.SessionID = rc.SessionID
		}
		if rc.Cost != nil {
			cfg.Cost = rc.Cost
		}
		if cfg.UsageLedger == nil && rc.UsageLedger != nil {
			cfg.UsageLedger = rc.UsageLedger
		}
		if cfg.PricingFor == nil && rc.PricingFor != nil {
			cfg.PricingFor = rc.PricingFor
		}
	}
	if cfg.Cost != nil && cfg.Cost.Exceeded() {
		return SubagentResult{Err: fmt.Errorf("探索子代理停止：%s", cfg.Cost.StopNote())}
	}
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = 30
	}
	timeout := cfg.MaxDuration
	if timeout <= 0 {
		timeout = defaultSubagentTimeout
	}
	// 同时尊重调用方更短的 deadline
	subCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sys := cfg.System
	if sys == "" {
		sys = exploreSystem
	}
	s := NewSession(LoopConfig{
		Model:           cfg.Model,
		Tools:           cfg.Tools,
		System:          sys,
		MaxTurns:        cfg.MaxTurns,
		MaxTokens:       cfg.MaxTokens,
		ContextBudget:   cfg.ContextBudget,
		ReasoningEffort: cfg.ReasoningEffort,
		Stage:           RoleExplore,
		UsageLedger:     cfg.UsageLedger,
		Cost:            cfg.Cost,
		PricingFor:      cfg.PricingFor,
		SessionID:       cfg.SessionID,
		TaskID:          cfg.TaskID,
		// 不传 Guard：subagent 不做破甲兜底
	})
	res := s.Run(subCtx, question)
	subErr := res.Err
	if subErr == nil && res.Reason == "budget-exceeded" {
		subErr = fmt.Errorf("探索子代理停止：%s", res.Final)
	}
	return SubagentResult{
		Report: res.Final,
		Tokens: s.History().Tokens(),
		Turns:  res.TurnsRun,
		Err:    subErr,
	}
}

// SubagentTool 把 explore 暴露成主 agent 可调用的工具（docs/04 §4.2）。
type SubagentTool struct {
	Cfg SubagentConfig
}

func (t *SubagentTool) Name() string   { return "Task" }
func (t *SubagentTool) Parallel() bool { return false }
func (t *SubagentTool) Describe() string {
	return "Launch an exploration subagent to find information in the codebase without " +
		"polluting the current context. Use for questions like \"where is X implemented\". " +
		"The subagent has read-only tools and returns a concise structured report."
}
func (t *SubagentTool) Schema() []byte {
	return []byte(`{
  "type": "object",
  "properties": {
    "description": {"type": "string", "description": "What to find out, phrased as a question."}
  },
  "required": ["description"]
}`)
}

// Exec 运行 subagent 并返回其报告。
func (t *SubagentTool) Exec(ctx context.Context, args []byte) Result {
	q := extractJSONField(args, "description")
	if q == "" {
		return Result{IsError: true, Content: "Task: 缺少 description 参数。"}
	}
	res := RunExplore(ctx, t.Cfg, q)
	if res.Err != nil {
		return Result{IsError: true, Content: "探索失败: " + res.Err.Error()}
	}
	report := strings.TrimSpace(res.Report)
	if report == "" {
		report = "（探索未产出结论）"
	}
	return Result{
		Content: fmt.Sprintf("%s\n\n[subagent: %d 轮, ~%d tokens]", report, res.Turns, res.Tokens),
	}
}

// Result 是子 agent 工具的结果（与 tools.Result 同构，避免包循环）。
type Result struct {
	Content string
	IsError bool
}

// extractJSONField 是一个极简 JSON 字段提取（避免在 core 引入 encoding/json 依赖面）。
func extractJSONField(raw []byte, field string) string {
	s := string(raw)
	key := `"` + field + `"`
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key):]
	c := strings.Index(rest, ":")
	if c < 0 {
		return ""
	}
	rest = strings.TrimSpace(rest[c+1:])
	if !strings.HasPrefix(rest, `"`) {
		return ""
	}
	rest = rest[1:]
	var b strings.Builder
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\\' && i+1 < len(rest) {
			i++
			b.WriteByte(rest[i])
			continue
		}
		if rest[i] == '"' {
			break
		}
		b.WriteByte(rest[i])
	}
	return b.String()
}
