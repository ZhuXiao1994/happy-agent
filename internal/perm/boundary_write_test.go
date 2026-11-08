package perm

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 05 §3.5 承诺：yolo 也不能跳过越界写授权。
func TestYoloCannotSkipOutOfWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	gate := NewGate(g, nil, ModeYolo) // nil approver：若真去询问会返回错误

	outside := filepath.Join(t.TempDir(), "x.txt")
	err := gate.CheckWrite(context.Background(), "Write", outside, "")
	if err == nil {
		t.Fatal("yolo 下越界写必须被拦截（不能静默通过）")
	}
	t.Logf("拦截原因: %v", err)
}

// yolo 下工作区内写入应放行（不询问）。
func TestYoloAllowsInsideWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeYolo)
	if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err != nil {
		t.Fatalf("yolo 下工作区内写入应放行: %v", err)
	}
}

// default 模式下工作区内写入应询问（nil approver → 拒绝）。
func TestDefaultAsksInsideWorkspace(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeDefault)
	if err := gate.CheckWrite(context.Background(), "Write", "a.txt", ""); err == nil {
		t.Fatal("default 模式无 approver 时应拒绝（需要确认）")
	}
}

// goal 模式同样不跳过越界写。
func TestGoalCannotSkipOutOfWorkspaceWrite(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
	gate := NewGate(g, nil, ModeGoal)
	outside := filepath.Join(t.TempDir(), "y.txt")
	if err := gate.CheckWrite(context.Background(), "Write", outside, ""); err == nil {
		t.Fatal("goal 下越界写必须被拦截")
	}
}

// Bash 的越界写（重定向）也应被拦。
func TestYoloBashRedirectOutsideBlocked(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeYolo)
	if err := gate.CheckCommand(context.Background(), `echo hi > ../out.txt`); err == nil {
		t.Fatal("Bash 重定向写越界必须被拦")
	}
}

var _ = os.WriteFile
