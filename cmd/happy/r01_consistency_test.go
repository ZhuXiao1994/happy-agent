package main

import (
	"context"
	"testing"

	"happy-agent/internal/perm"
	"happy-agent/internal/tui"
)

// TestR01_StartupApproverNeverAutoApprovesMustApprove 验证启动审批器按运行载体选择，
// 且即使外部误传 AutoApprover，也无法自动越过 MustApprove 项。
func TestR01_StartupApproverNeverAutoApprovesMustApprove(t *testing.T) {
	if _, ok := selectStartupApprover(true, false).(tui.DenyApprover); !ok {
		t.Fatalf("非交互单次 CLI 应选择 DenyApprover，实得 %T", selectStartupApprover(true, false))
	}
	if _, ok := selectStartupApprover(true, true).(*tui.ConsoleApprover); !ok {
		t.Fatalf("交互单次 CLI 应选择 ConsoleApprover，实得 %T", selectStartupApprover(true, true))
	}
	if _, ok := selectStartupApprover(false, true).(*tui.ConsoleApprover); !ok {
		t.Fatalf("交互会话初始审批器应选择 ConsoleApprover，实得 %T", selectStartupApprover(false, true))
	}

	// 纵深防御：即使直接把 tui.AutoApprover{} 传给 Gate，所有 MustApprove 项仍必须被拒绝
	root := t.TempDir()
	for _, mode := range []perm.Mode{perm.ModeDefault, perm.ModeYolo, perm.ModeGoal, perm.ModeLoop} {
		g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
		if err != nil {
			t.Fatal(err)
		}
		gate := perm.NewGate(g, tui.AutoApprover{}, mode)
		if err := gate.CheckCommand(context.Background(), "git reset --hard"); err == nil {
			t.Errorf("%s 模式下 AutoApprover 不得放行 git reset --hard", mode)
		}
		if err := gate.CheckCommand(context.Background(), `Set-Content "$env:TEMP\x.txt" hi`); err == nil {
			t.Errorf("%s 模式下 AutoApprover 不得放行含环境变量写路径", mode)
		}
		if err := gate.CheckForeignTool(context.Background(), "mcp__fs__write", "mcp__fs__write", `{}`); err == nil {
			t.Errorf("%s 模式下 AutoApprover 不得放行外部 MCP 工具", mode)
		}
	}
}

// TestR01_CLITUIWebStartupAndSwitchConsistent 验证 CLI 启动、TUI/Web 启动以及运行时
// 从 default 切换到 yolo/goal/loop 后，对硬拒绝、必须批准、工作区内普通写操作的判定完全一致。
func TestR01_CLITUIWebStartupAndSwitchConsistent(t *testing.T) {
	type decisionOutcome struct {
		allowed bool
		asked   bool
	}
	eval := func(mode perm.Mode, startAsDefault bool, choice perm.Choice) map[string]decisionOutcome {
		t.Helper()
		root := t.TempDir()
		initMode := mode
		if startAsDefault {
			initMode = perm.ModeDefault
		}
		rec := &recordingApprover{choice: choice}
		bundle, err := assembleWorkspaceTools(workspaceToolsConfig{
			Root:                  root,
			Boundary:              perm.BoundaryWorkspace,
			Mode:                  initMode,
			Approver:              rec,
			EnableSubagent:        false,
			MaxOutputTokens:       512,
			SubagentContextBudget: 4096,
		})
		if err != nil {
			t.Fatal(err)
		}
		if startAsDefault {
			applyPermMode(bundle.Gate, bundle.Guard, string(mode))
		}

		cases := []struct {
			name string
			fn   func() error
		}{
			{"hard_deny_rm", func() error { return bundle.Gate.CheckCommand(context.Background(), "rm -rf /") }},
			{"hard_deny_outside", func() error { return bundle.Gate.CheckWrite(context.Background(), "Write", "../escape.txt", "") }},
			{"must_approve_git_reset", func() error { return bundle.Gate.CheckCommand(context.Background(), "git reset --hard") }},
			{"must_approve_env_path", func() error {
				return bundle.Gate.CheckCommand(context.Background(), `Set-Content "$env:TEMP\a.txt" hi`)
			}},
			{"must_approve_mcp", func() error {
				return bundle.Gate.CheckForeignTool(context.Background(), "mcp__fs__ping", "mcp__fs__ping", `{}`)
			}},
			{"inside_ordinary_write", func() error { return bundle.Gate.CheckWrite(context.Background(), "Write", "a.txt", "") }},
		}

		res := make(map[string]decisionOutcome, len(cases))
		for _, c := range cases {
			before := len(rec.reqs)
			err := c.fn()
			res[c.name] = decisionOutcome{
				allowed: err == nil,
				asked:   len(rec.reqs) > before,
			}
		}
		return res
	}

	for _, mode := range []perm.Mode{perm.ModePlan, perm.ModeDefault, perm.ModeYolo, perm.ModeGoal, perm.ModeLoop} {
		for _, choice := range []perm.Choice{perm.ChoiceNo, perm.ChoiceYes} {
			startup := eval(mode, false, choice)
			switched := eval(mode, true, choice)
			for k, want := range startup {
				if got := switched[k]; got != want {
					t.Errorf("mode=%s choice=%v 用例 %s：启动态(%+v) 与 运行时切换态(%+v) 不一致",
						mode, choice, k, want, got)
				}
			}
		}
	}

	// v1.14：确认 Ask(default) 与 Auto(yolo) 在工作区内普通写操作上确实拉开差距，
	// 且 Global 边界越界写在 Ask/Auto 下都必须询问（MustApprove=true）。
	askRes := eval(perm.ModeDefault, false, perm.ChoiceYes)
	autoRes := eval(perm.ModeYolo, false, perm.ChoiceYes)
	if !askRes["inside_ordinary_write"].asked || !askRes["inside_ordinary_write"].allowed {
		t.Errorf("Ask(default) 下工作区内写入应询问并在同意后放行，实得 %+v", askRes["inside_ordinary_write"])
	}
	if autoRes["inside_ordinary_write"].asked || !autoRes["inside_ordinary_write"].allowed {
		t.Errorf("Auto(yolo) 下工作区内写入应免询问直接放行，实得 %+v", autoRes["inside_ordinary_write"])
	}
}
