package perm

import (
	"context"
	"testing"
)

// default 模式下，只读命令不应触发确认（否则非交互场景完全无法探测环境）。
func TestDefaultModeAllowsReadOnlyCommand(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeDefault) // nil approver = DenyApprover 场景

	for _, c := range []string{
		`Get-Location; Get-ChildItem -Force | Select-Object Mode,Name`,
		`ls -la`,
		`go env GOCACHE`,
		`git status`,
	} {
		if err := gate.CheckCommand(context.Background(), c); err != nil {
			t.Errorf("default 模式应放行只读命令 %q，实得: %v", c, err)
		}
	}
}

// 新规格：default 模式下当前目录内普通增删改查直接放行（不再逐次询问）。
func TestDefaultModeAllowsOrdinaryWritesInside(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeDefault) // nil approver：若触发询问会失败

	for _, c := range []string{
		`echo hi > a.txt`,
		`Remove-Item a.txt`,
		`go build ./...`,
	} {
		if err := gate.CheckCommand(context.Background(), c); err != nil {
			t.Errorf("default 模式当前目录内写命令 %q 应放行，实得: %v", c, err)
		}
	}
}

// 但破坏性命令（git reset --hard 等 confirmPatterns 命中）仍须询问，不受放行规格影响。
func TestDefaultModeStillAsksForDestructive(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	ap := &recordingApprover{choice: ChoiceNo}
	gate := NewGate(g, ap, ModeDefault)
	if err := gate.CheckCommand(context.Background(), "git reset --hard"); err == nil || !ap.called {
		t.Errorf("git reset --hard 应触发询问且被拒，调用了吗=%v err=%v", ap.called, err)
	}
}
