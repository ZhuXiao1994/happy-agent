package policy

import (
	"context"
	"testing"

	"happy-agent/internal/perm"
)

// docs/09 §7：MCP 工具一律需要确认。
// 里程碑 83 前所有 MCP 工具都跳过了权限检查。
func TestMCPToolRequiresApproval(t *testing.T) {
	g, err := perm.NewGuard(perm.Policy{Root: t.TempDir(), Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	ap := &countApprover{choice: perm.ChoiceNo}
	gate := perm.NewGate(g, ap, perm.ModeDefault)
	h := NewHook(gate, nil, t.TempDir())

	// 一个外部工具：参数里没有 path，走不到内置分支
	err = h.Before(context.Background(), "mcp__fs__write_file",
		[]byte(`{"path":"a.txt","content":"x"}`))

	if !ap.called {
		t.Fatal("MCP 工具应触发确认，实际没询问")
	}
	if err == nil {
		t.Error("用户拒绝后应返回错误")
	}
	t.Logf("拒绝原因: %v", err)
}

// yolo 模式下 MCP 工具不询问（与内置工具一致）。
func TestMCPToolYoloSkipsApproval(t *testing.T) {
	g, _ := perm.NewGuard(perm.Policy{Root: t.TempDir(), Boundary: perm.BoundaryWorkspace})
	ap := &countApprover{choice: perm.ChoiceNo}
	gate := perm.NewGate(g, ap, perm.ModeYolo)
	h := NewHook(gate, nil, t.TempDir())

	_ = h.Before(context.Background(), "mcp__fs__list", []byte(`{"path":"."}`))
	if ap.called {
		t.Error("yolo 模式不应询问 MCP 工具")
	}
}

// 内置的 Read 不受影响：工作区内直接放行，不询问。
func TestBuiltinReadStillNotAsked(t *testing.T) {
	root := t.TempDir()
	g, _ := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	ap := &countApprover{choice: perm.ChoiceNo}
	gate := perm.NewGate(g, ap, perm.ModeDefault)
	h := NewHook(gate, nil, root)

	err := h.Before(context.Background(), "Read", []byte(`{"path":"a.txt"}`))
	if ap.called {
		t.Error("工作区内 Read 不应询问")
	}
	if err != nil {
		t.Errorf("工作区内 Read 应放行: %v", err)
	}
}

type countApprover struct {
	called bool
	choice perm.Choice
}

func (c *countApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	c.called = true
	return c.choice
}
