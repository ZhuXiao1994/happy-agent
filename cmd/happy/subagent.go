package main

import (
	"context"
	"encoding/json"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
	"happy-agent/internal/policy"
	"happy-agent/internal/session"
	"happy-agent/internal/tools"
	"happy-agent/internal/tui"
)

// selectStartupApprover 按运行载体而非模式选择初始审批器（R-01）。
// 非交互单次 CLI 无人工在场，使用 DenyApprover 确保 MustApprove 项安全拒绝；
// 交互终端使用 ConsoleApprover（TUI REPL 与 Web 启动后会替换为各自的交互审批器）。
func selectStartupApprover(singleShot, interactive bool) perm.Approver {
	if singleShot && !interactive {
		return tui.DenyApprover{}
	}
	return tui.NewConsoleApprover()
}

// subagentTool 把 core.SubagentTool 适配成 tools.Tool（docs/04 §4）。
type subagentTool struct {
	cfg core.SubagentConfig
}

func (t *subagentTool) Name() string     { return "Task" }
func (t *subagentTool) Parallel() bool   { return false }
func (t *subagentTool) Describe() string { return (&core.SubagentTool{Cfg: t.cfg}).Describe() }
func (t *subagentTool) Schema() json.RawMessage {
	return (&core.SubagentTool{Cfg: t.cfg}).Schema()
}
func (t *subagentTool) Capability() tools.Capability {
	return tools.Capability{Kind: tools.KindBuiltin, ReadOnly: true}
}

func (t *subagentTool) Exec(ctx context.Context, args json.RawMessage) tools.Result {
	res := (&core.SubagentTool{Cfg: t.cfg}).Exec(ctx, args)
	return tools.Result{Content: res.Content, IsError: res.IsError}
}

// workspaceToolsConfig 描述构建工作区工具集与权限链所需的全部依赖。
type workspaceToolsConfig struct {
	Root                  string
	Boundary              perm.Boundary
	Mode                  perm.Mode
	Approver              perm.Approver
	Snap                  *session.Snapshot
	EnableSubagent        bool
	Model                 core.Model
	SubagentThinking      string
	UsageLedger           *core.UsageLedger
	Cost                  *core.CostTracker
	PricingFor            func(provider, model string) core.ModelPricing
	SessionID             string
	TaskID                string
	MaxOutputTokens       int
	SubagentContextBudget int
	ExternalTools         []tools.Tool
}

// workspaceToolsBundle 是工作区工具装配结果。
type workspaceToolsBundle struct {
	Guard       *perm.Guard
	Gate        *perm.Gate
	Hook        *policy.Hook
	Reg         *tools.Registry
	Runner      core.ToolRunner
	CriticTools core.ToolRunner // 继承主 Gate/Guard 边界的受限只读工具集（Read/Glob/Grep），供 Judge 核查代码（V113-I03）
}

// assembleWorkspaceTools 统一构建工作区的权限守卫、权限闸门、主 Agent 与探索子代理工具链。
func assembleWorkspaceTools(cfg workspaceToolsConfig) (*workspaceToolsBundle, error) {
	g, err := perm.NewGuard(perm.Policy{
		Root:     cfg.Root,
		Boundary: cfg.Boundary,
		ReadOnly: cfg.Mode == perm.ModePlan,
	})
	if err != nil {
		return nil, err
	}
	gate := perm.NewGate(g, cfg.Approver, cfg.Mode)
	h := policy.NewHook(gate, cfg.Snap, cfg.Root)

	reg := tools.NewRegistry()
	reg.Add(&tools.Read{Root: cfg.Root})
	reg.Add(&tools.Glob{Root: cfg.Root})
	reg.Add(&tools.Grep{Root: cfg.Root})
	reg.Add(&tools.Edit{Root: cfg.Root})
	reg.Add(&tools.Write{Root: cfg.Root})
	reg.Add(&tools.Bash{Root: cfg.Root})

	// 始终构建继承主 Gate/Guard 边界的受限只读工具集，供 Explore 子代理与 Loop Judge 复用（V113-I03）。
	roTools := tools.NewRegistry()
	roTools.Add(&tools.Read{Root: cfg.Root})
	roTools.Add(&tools.Glob{Root: cfg.Root})
	roTools.Add(&tools.Grep{Root: cfg.Root})
	roHook := policy.NewSubagentHook(gate, cfg.Root)
	roRunner := tools.AsRunnerWithHook(roTools, roHook)

	if cfg.EnableSubagent {
		reg.Add(&subagentTool{
			cfg: core.SubagentConfig{
				Model:           cfg.Model,
				Tools:           roRunner,
				MaxTurns:        30,
				MaxTokens:       cfg.MaxOutputTokens,
				ContextBudget:   cfg.SubagentContextBudget,
				ReasoningEffort: cfg.SubagentThinking,
				UsageLedger:     cfg.UsageLedger,
				Cost:            cfg.Cost,
				PricingFor:      cfg.PricingFor,
				SessionID:       cfg.SessionID,
				TaskID:          cfg.TaskID,
			},
		})
	}
	for _, t := range cfg.ExternalTools {
		reg.Add(t)
	}

	return &workspaceToolsBundle{
		Guard:       g,
		Gate:        gate,
		Hook:        h,
		Reg:         reg,
		Runner:      tools.AsRunnerWithHook(reg, h),
		CriticTools: roRunner,
	}, nil
}
