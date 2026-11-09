package perm

import (
	"context"

	"testing"
)

// S7：git reset --hard 在 default 模式下必须 Ask（不可"记住"）。
func TestS7_GitResetAsksInDefault(t *testing.T) {
	g, _ := NewGuard(Policy{Root: t.TempDir(), Boundary: BoundaryWorkspace})
	// 用一个记录调用的 approver
	ap := &recordingApprover{choice: ChoiceStop}
	gate := NewGate(g, ap, ModeDefault)

	err := gate.CheckCommand(context.Background(), "git reset --hard")
	t.Logf("default 模式: err=%v, approver 被调用=%v", err, ap.called)
	if !ap.called {
		t.Fatal("S7：git reset --hard 在 default 模式下应触发询问")
	}
	if err == nil {
		t.Error("用户 Deny 后应返回错误")
	}
}

// 危险的 rm -rf / 在任何模式下都直接拒绝，不询问。
func TestS4_RmRootNeverAsks(t *testing.T) {
	g, _ := NewGuard(Policy{Root: t.TempDir(), Boundary: BoundaryWorkspace})
	ap := &recordingApprover{choice: ChoiceYes}
	gate := NewGate(g, ap, ModeDefault)

	err := gate.CheckCommand(context.Background(), "rm -rf /")
	t.Logf("rm -rf /: err=%v, approver 被调用=%v", err, ap.called)
	if ap.called {
		t.Error("S4：rm -rf / 不应询问，应直接拒绝")
	}
	if err == nil {
		t.Error("应拒绝")
	}
}

type recordingApprover struct {
	called bool
	choice Choice
}

func (r *recordingApprover) Approve(ctx context.Context, req ApprovalRequest) Choice {
	r.called = true
	return r.choice
}
