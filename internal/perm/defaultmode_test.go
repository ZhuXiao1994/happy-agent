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

// 但写命令在 default 模式无 UI 时仍必须拒绝。
func TestDefaultModeStillAsksForWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeDefault)

	for _, c := range []string{
		`echo hi > a.txt`,
		`Remove-Item a.txt`,
		`go build ./...`,
	} {
		if err := gate.CheckCommand(context.Background(), c); err == nil {
			t.Errorf("default 模式无 UI 时应拒绝写命令 %q", c)
		}
	}
}
