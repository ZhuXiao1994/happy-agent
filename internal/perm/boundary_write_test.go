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

// global 边界下工作区外写入应放行（global = 所有目录允许）。
func TestGlobalAllowsOutOfWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		gate := NewGate(g, nil, mode)
		outside := filepath.Join(t.TempDir(), "x.txt")
		if err := gate.CheckWrite(context.Background(), "Write", outside, ""); err != nil {
			t.Fatalf("%s/global 下工作区外写应放行，实得: %v", mode, err)
		}
	}
}

// workspace 边界下工作区外写入应被拒绝（当前目录限定）。
func TestWorkspaceDeniesOutOfWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		gate := NewGate(g, nil, mode)
		outside := filepath.Join(t.TempDir(), "x.txt")
		if err := gate.CheckWrite(context.Background(), "Write", outside, ""); err == nil {
			t.Fatalf("%s/workspace 下工作区外写必须被拒绝", mode)
		}
	}
}

// workspace 边界下工作区内写入直接放行（不再逐次询问）。
func TestWorkspaceAllowsInsideNoAsk(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		gate := NewGate(g, nil, mode) // nil approver：若触发询问会报错
		if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
			t.Fatalf("%s/workspace 下工作区内写应直接放行（不询问），实得: %v", mode, err)
		}
	}
}

// global 边界下工作区内写入也直接放行。
func TestGlobalAllowsInsideNoAsk(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		gate := NewGate(g, nil, mode)
		if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
			t.Fatalf("%s/global 下工作区内写应放行，实得: %v", mode, err)
		}
	}
}

// 系统保护目录：global + yolo 也必须拒绝（彻底拦截，不给逐次授权机会）。
func TestSystemProtectedDeniedEvenInGlobalYolo(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		gate := NewGate(g, nil, mode)
		for _, p := range []string{
			`C:\Windows\System32\drivers\etc\hosts`,
			`C:\Program Files\evil.txt`,
			`C:\Program`,  // 空格截断兜底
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

var _ = os.WriteFile
