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

// v1.14 规格：Ask（default）模式下工作区内普通非只读命令需询问（MustApprove=false）。
func TestDefaultModeAllowsOrdinaryWritesInside(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})

	for _, c := range []string{
		`echo hi > a.txt`,
		`Remove-Item a.txt`,
		`go build ./...`,
	} {
		nilGate := NewGate(g, nil, ModeDefault)
		if err := nilGate.CheckCommand(context.Background(), c); err == nil {
			t.Errorf("default（Ask）模式无审批器时普通写命令 %q 应要求确认", c)
		}
		ap := &recordingApprover{choice: ChoiceYes}
		askGate := NewGate(g, ap, ModeDefault)
		if err := askGate.CheckCommand(context.Background(), c); err != nil || !ap.called {
			t.Errorf("default（Ask）模式普通写命令 %q 应询问并在允许后放行，called=%v err=%v", c, ap.called, err)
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
