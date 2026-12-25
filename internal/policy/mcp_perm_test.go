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

// R-01：yolo/goal/loop 模式下外部 MCP 工具同样属于必须批准项，不得静默跳过。
func TestMCPToolYoloStillRequiresApproval(t *testing.T) {
	for _, mode := range []perm.Mode{perm.ModeYolo, perm.ModeGoal, perm.ModeLoop} {
		g, _ := perm.NewGuard(perm.Policy{Root: t.TempDir(), Boundary: perm.BoundaryWorkspace})
		ap := &countApprover{choice: perm.ChoiceNo}
		gate := perm.NewGate(g, ap, mode)
		h := NewHook(gate, nil, t.TempDir())

		err := h.Before(context.Background(), "mcp__fs__list", []byte(`{"path":"."}`))
		if !ap.called {
			t.Errorf("%s 模式下外部 MCP 工具必须触发确认，实际被跳过", mode)
		}
		if err == nil {
			t.Errorf("%s 模式下拒绝外部 MCP 工具后应返回错误", mode)
		}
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

// 无 path 参数的 MCP 工具也必须询问。
//
// 里程碑 83 的修复被 extractPath 的提前返回短路了：
// 当时测试用的 mcp__fs__write_file 恰好带 path，所以没暴露。
// 里程碑 97 用真实 probe server（ping，参数为空）才测出这个漏洞。
func TestMCPToolWithoutPathStillRequiresApproval(t *testing.T) {
	for _, args := range []string{`{}`, ``, `{"text":"x"}`, `{"a":1,"b":2}`} {
		g, _ := perm.NewGuard(perm.Policy{Root: t.TempDir(), Boundary: perm.BoundaryWorkspace})
		ap := &countApprover{choice: perm.ChoiceNo}
		gate := perm.NewGate(g, ap, perm.ModeDefault)
		h := NewHook(gate, nil, t.TempDir())

		err := h.Before(context.Background(), "probe__ping", []byte(args))
		if !ap.called {
			t.Errorf("参数 %q：MCP 工具应触发确认，实际没询问", args)
		}
		if err == nil {
			t.Errorf("参数 %q：用户拒绝后应返回错误", args)
		}
	}
}

// 内置的 Glob/Grep 不能被当成外部工具。
func TestBuiltinToolsNotTreatedAsForeign(t *testing.T) {
	for _, name := range []string{"Read", "Edit", "Write", "Bash", "Glob", "Grep"} {
		if isForeignTool(name) {
			t.Errorf("%s 是内置工具，不应被当作外部工具", name)
		}
	}
	for _, name := range []string{"probe__ping", "mcp__fs__write", "server__tool"} {
		if !isForeignTool(name) {
			t.Errorf("%s 应被当作外部工具", name)
		}
	}
}
