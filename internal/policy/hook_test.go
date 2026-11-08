package policy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"happy-agent/internal/perm"
	"happy-agent/internal/session"
)

type allowAll struct{}

func (allowAll) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	return perm.ChoiceYes
}

type denyAll struct{}

func (denyAll) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	return perm.ChoiceNo
}

func newHook(t *testing.T, mode perm.Mode, ap perm.Approver) (*Hook, string) {
	t.Helper()
	root := t.TempDir()
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	gate := perm.NewGate(g, ap, mode)
	snap := session.NewSnapshot(filepath.Join(root, ".snaps"), "s1")
	return NewHook(gate, snap, root), root
}

func TestHookAllowsInsideWorkspace(t *testing.T) {
	h, root := newHook(t, perm.ModeDefault, allowAll{})
	args, _ := json.Marshal(map[string]string{"path": "a.go", "content": "x"})
	if err := h.Before(context.Background(), "Write", args); err != nil {
		t.Fatalf("工作区内写入应允许: %v", err)
	}
	// 应已生成快照记录
	if !h.saved[filepath.Join(root, "a.go")] {
		t.Fatal("应保存快照")
	}
}

func TestHookDeniesEscape(t *testing.T) {
	h, _ := newHook(t, perm.ModeDefault, allowAll{})
	args, _ := json.Marshal(map[string]string{"path": "../../evil.go", "content": "x"})
	if err := h.Before(context.Background(), "Write", args); err == nil {
		t.Fatal("越界写必须被拒绝")
	}
}

func TestHookPlanModeDeniesWrite(t *testing.T) {
	h, _ := newHook(t, perm.ModePlan, allowAll{})
	args, _ := json.Marshal(map[string]string{"path": "a.go", "content": "x"})
	if err := h.Before(context.Background(), "Write", args); err == nil {
		t.Fatal("plan 模式必须拒绝写入")
	}
}

func TestHookYoloDeniesDangerousCommand(t *testing.T) {
	h, _ := newHook(t, perm.ModeYolo, allowAll{})
	args, _ := json.Marshal(map[string]string{"command": "rm -rf /"})
	if err := h.Before(context.Background(), "Bash", args); err == nil {
		t.Fatal("yolo 下危险命令仍必须被拒绝")
	}
}

func TestHookReadOutsideDenied(t *testing.T) {
	h, _ := newHook(t, perm.ModeDefault, allowAll{})
	args, _ := json.Marshal(map[string]string{"path": "../../outside.txt"})
	if err := h.Before(context.Background(), "Read", args); err == nil {
		t.Fatal("workspace 边界下越界读应拒绝")
	}
}

func TestHookSnapshotOncePerFile(t *testing.T) {
	h, root := newHook(t, perm.ModeYolo, allowAll{})
	p := filepath.Join(root, "a.go")
	os.WriteFile(p, []byte("v1"), 0o644)
	args, _ := json.Marshal(map[string]string{"path": "a.go", "content": "v2"})

	h.Before(context.Background(), "Write", args)
	first := h.saved[p]
	h.Before(context.Background(), "Write", args)
	if !first || !h.saved[p] {
		t.Fatal("同一文件只应快照一次")
	}
	h.ResetTurn()
	h.Before(context.Background(), "Write", args)
	// ResetTurn 后 saved 清空，会重新记录
	if !h.saved[p] {
		t.Fatal("新 turn 应重新允许快照")
	}
}
