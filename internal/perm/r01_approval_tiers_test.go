package perm

import (
	"context"
	"testing"
)

type tierCountingApprover struct {
	choice Choice
	reqs   []ApprovalRequest
}

func (a *tierCountingApprover) Approve(ctx context.Context, req ApprovalRequest) Choice {
	a.reqs = append(a.reqs, req)
	return a.choice
}

// TestR01_MustApproveNeverBypassedByAnyMode 复现并锁定 R-01：
// confirmPatterns、EnvVarPaths、外部 MCP 工具属于必须批准项，
// 任何非 plan 档位（含 yolo/goal/loop）都不得自动跳过；plan 模式对副作用未知的外部工具应直接拒绝。
func TestR01_MustApproveNeverBypassedByAnyMode(t *testing.T) {
	root := t.TempDir()
	mustApproveModes := []Mode{ModeDefault, ModeYolo, ModeGoal, ModeLoop}

	for _, mode := range mustApproveModes {
		t.Run(string(mode)+"/mcp_requires_approval", func(t *testing.T) {
			g, err := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
			if err != nil {
				t.Fatal(err)
			}
			ap := &tierCountingApprover{choice: ChoiceNo}
			gate := NewGate(g, ap, mode)

			err = gate.CheckForeignTool(context.Background(), "mcp__fs__write", "mcp__fs__write", `{"path":"a.txt"}`)
			if len(ap.reqs) != 1 {
				t.Fatalf("%s 模式下外部 MCP 工具必须触发审批（不得静默跳过），实得审批次数=%d err=%v", mode, len(ap.reqs), err)
			}
			if err == nil {
				t.Fatalf("%s 模式下用户拒绝 MCP 后必须返回错误", mode)
			}
			if !ap.reqs[0].MustApprove {
				t.Fatalf("%s 模式下 MCP 审批请求必须标注 MustApprove=true", mode)
			}

			// 无交互审批器时，必须批准项不可放行
			nilGate := NewGate(g, nil, mode)
			if err := nilGate.CheckForeignTool(context.Background(), "mcp__fs__write", "mcp__fs__write", `{}`); err == nil {
				t.Fatalf("%s 模式下无审批器时 MCP 工具必须被拒绝", mode)
			}
		})

		t.Run(string(mode)+"/confirm_patterns_must_approve", func(t *testing.T) {
			g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
			ap := &tierCountingApprover{choice: ChoiceNo}
			gate := NewGate(g, ap, mode)

			for _, cmd := range []string{"git reset --hard", "git push --force origin main"} {
				ap.reqs = nil
				err := gate.CheckCommand(context.Background(), cmd)
				if len(ap.reqs) != 1 || err == nil {
					t.Fatalf("%s 模式下破坏性命令 %q 必须触发审批并在拒绝后报错，reqs=%d err=%v", mode, cmd, len(ap.reqs), err)
				}
				if !ap.reqs[0].MustApprove {
					t.Fatalf("%s 模式下 %q 审批请求必须标注 MustApprove=true", mode, cmd)
				}
			}
		})

		t.Run(string(mode)+"/env_var_path_must_approve", func(t *testing.T) {
			g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
			ap := &tierCountingApprover{choice: ChoiceNo}
			gate := NewGate(g, ap, mode)

			cmd := `Set-Content "$env:TEMP\r01_probe.txt" hello`
			err := gate.CheckCommand(context.Background(), cmd)
			if len(ap.reqs) != 1 || err == nil {
				t.Fatalf("%s 模式下含环境变量写路径 %q 必须触发审批并在拒绝后报错，reqs=%d err=%v", mode, cmd, len(ap.reqs), err)
			}
			if !ap.reqs[0].MustApprove {
				t.Fatalf("%s 模式下 EnvVarPaths 审批请求必须标注 MustApprove=true", mode)
			}
		})
	}

	t.Run("plan/mcp_hard_denied_without_asking", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace, ReadOnly: true})
		ap := &tierCountingApprover{choice: ChoiceYes}
		gate := NewGate(g, ap, ModePlan)

		err := gate.CheckForeignTool(context.Background(), "mcp__fs__write", "mcp__fs__write", `{}`)
		if err == nil {
			t.Fatal("plan（只读）模式下副作用未知的外部 MCP 工具应被硬拒绝")
		}
		if len(ap.reqs) != 0 {
			t.Fatalf("plan 模式下拒绝外部 MCP 不应弹窗询问，实得审批次数=%d", len(ap.reqs))
		}
	})

	t.Run("approval_tiers_dispatch", func(t *testing.T) {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
		ap := &tierCountingApprover{choice: ChoiceNo}
		defaultGate := NewGate(g, ap, ModeDefault)
		yoloGate := NewGate(g, ap, ModeYolo)

		// TierHardDeny：任何模式都直接拒绝、不弹窗
		if err := yoloGate.askTier(context.Background(), TierHardDeny, "Bash", "rm -rf /", "危险命令", "", "high"); err == nil {
			t.Fatal("TierHardDeny 必须拒绝")
		}
		if len(ap.reqs) != 0 {
			t.Fatalf("TierHardDeny 不应调用审批器，实得=%d", len(ap.reqs))
		}

		// TierAutoApprovable：default 弹窗，yolo 自动放行
		if err := defaultGate.askTier(context.Background(), TierAutoApprovable, "Tool", "target", "常规操作", "", "low"); err == nil || len(ap.reqs) != 1 {
			t.Fatalf("default 下 TierAutoApprovable 应走审批，err=%v reqs=%d", err, len(ap.reqs))
		}
		if ap.reqs[0].MustApprove {
			t.Fatal("TierAutoApprovable 的 MustApprove 应为 false")
		}
		ap.reqs = nil
		if err := yoloGate.askTier(context.Background(), TierAutoApprovable, "Tool", "target", "常规操作", "", "low"); err != nil || len(ap.reqs) != 0 {
			t.Fatalf("yolo 下 TierAutoApprovable 应自动放行，err=%v reqs=%d", err, len(ap.reqs))
		}
	})
}
