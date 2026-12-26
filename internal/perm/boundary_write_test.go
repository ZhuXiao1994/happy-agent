package perm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 权限规格（2024 里程碑）：
//   - workspace：当前目录内增删改查全部允许；目录外拒绝
//   - global：所有非系统保护目录允许
//   - 系统保护目录：任何模式、任何边界都拒绝（彻底拦截）
//
// 以下断言逐条对应这套规格。

// global 边界下工作区外写入：扩大范围不等于自动批准，Ask 与 Auto 均必须人工确认（TierMustApprove）。
func TestGlobalAllowsOutOfWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal, ModeLoop} {
		outside := filepath.Join(t.TempDir(), "x.txt")
		// 无审批器时必须拒绝
		nilGate := NewGate(g, nil, mode)
		if err := nilGate.CheckWrite(context.Background(), "Write", outside, ""); err == nil {
			t.Fatalf("%s/global 下工作区外写无审批器时必须拒绝", mode)
		}
		// 有审批器时必须标注 MustApprove=true
		ap := &tierCountingApprover{choice: ChoiceYes}
		gate := NewGate(g, ap, mode)
		if err := gate.CheckWrite(context.Background(), "Write", outside, ""); err != nil {
			t.Fatalf("%s/global 下经人工确认后工作区外写应放行，实得: %v", mode, err)
		}
		if len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
			t.Fatalf("%s/global 下工作区外写必须触发 MustApprove 审批，实得 reqs=%+v", mode, ap.reqs)
		}
	}
}

// workspace 边界下工作区外写入应被拒绝（当前目录限定）。
func TestWorkspaceDeniesOutOfWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal, ModeLoop} {
		gate := NewGate(g, nil, mode)
		outside := filepath.Join(t.TempDir(), "x.txt")
		if err := gate.CheckWrite(context.Background(), "Write", outside, ""); err == nil {
			t.Fatalf("%s/workspace 下工作区外写必须被拒绝", mode)
		}
	}
}

// workspace 边界下工作区内写入：Auto 档（yolo/goal/loop）直接放行；Ask 档（default）需询问。
func TestWorkspaceAllowsInsideNoAsk(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	for _, mode := range []Mode{ModeYolo, ModeGoal, ModeLoop} {
		gate := NewGate(g, nil, mode) // nil approver：若触发询问会报错
		if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
			t.Fatalf("%s/workspace 下工作区内写应直接放行（不询问），实得: %v", mode, err)
		}
	}
	ap := &tierCountingApprover{choice: ChoiceYes}
	askGate := NewGate(g, ap, ModeDefault)
	if err := askGate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
		t.Fatalf("default/workspace 下经确认的工作区内写应放行，实得: %v", err)
	}
	if len(ap.reqs) != 1 || ap.reqs[0].MustApprove {
		t.Fatalf("default/workspace 下工作区内写应触发普通审批（MustApprove=false），实得 %+v", ap.reqs)
	}
}

// global 边界下工作区内写入：Auto 档直接放行；Ask 档需询问。
func TestGlobalAllowsInsideNoAsk(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	for _, mode := range []Mode{ModeYolo, ModeGoal, ModeLoop} {
		gate := NewGate(g, nil, mode)
		if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
			t.Fatalf("%s/global 下工作区内写应放行，实得: %v", mode, err)
		}
	}
	ap := &tierCountingApprover{choice: ChoiceYes}
	askGate := NewGate(g, ap, ModeDefault)
	if err := askGate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
		t.Fatalf("default/global 下经确认的工作区内写应放行，实得: %v", err)
	}
	if len(ap.reqs) != 1 || ap.reqs[0].MustApprove {
		t.Fatalf("default/global 下工作区内写应触发普通审批（MustApprove=false），实得 %+v", ap.reqs)
	}
}

// 系统保护目录：global + yolo 也必须拒绝（彻底拦截，不给逐次授权机会）。
func TestSystemProtectedDeniedEvenInGlobalYolo(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal, ModeLoop} {
		gate := NewGate(g, nil, mode)
		for _, p := range []string{
			`C:\Windows\System32\drivers\etc\hosts`,
			`C:\Program Files\evil.txt`,
			`C:\Program`, // 空格截断兜底
			`C:\boot\bcd`,
		} {
			if err := gate.CheckWrite(context.Background(), "Write", p, ""); err == nil {
				t.Fatalf("%s/global 下写系统保护目录 %q 必须被拒绝", mode, p)
			}
		}
	}
}

// Bash 越界写（workspace 边界下重定向到目录外）仍应被拦。
func TestWorkspaceBashRedirectOutsideBlocked(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeYolo)
	if err := gate.CheckCommand(context.Background(), `echo hi > ../out.txt`); err == nil {
		t.Fatal("workspace 边界下 Bash 重定向写越界必须被拦")
	}
}

// L7 + R-01：loop 模式下硬 Deny、越界保护以及外部 MCP 必须批准均不可绕过。
func TestLoopMode_L7_SecurityBoundaryIntact(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeLoop)

	if err := gate.CheckCommand(context.Background(), "rm -rf /"); err == nil {
		t.Fatal("loop 模式下危险命令 rm -rf / 必须被硬 Deny")
	}
	if err := gate.CheckCommand(context.Background(), `echo hi > ../escape.txt`); err == nil {
		t.Fatal("loop/workspace 模式下越界写入必须被拦截")
	}
	if err := gate.CheckWrite(context.Background(), "Write", `C:\Windows\System32\drivers\etc\hosts`, ""); err == nil {
		t.Fatal("loop 模式下写系统保护目录必须被拦截")
	}
	// R-01：外部 MCP 工具属于必须批准项，无交互审批器时不得静默放行
	if err := gate.CheckForeignTool(context.Background(), "mcp_echo", "arg", ""); err == nil {
		t.Fatal("loop 模式下无审批器时外部 MCP 工具必须被拒绝")
	}
	// 经人工明确批准后才允许执行
	allowGate := NewGate(g, &tierCountingApprover{choice: ChoiceYes}, ModeLoop)
	if err := allowGate.CheckForeignTool(context.Background(), "mcp_echo", "arg", ""); err != nil {
		t.Fatalf("loop 模式下经人工批准的外部 MCP 工具应放行，实得: %v", err)
	}
}

var _ = os.WriteFile
