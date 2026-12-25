package policy

import (
	"context"
	"encoding/json"
	"testing"

	"happy-agent/internal/perm"
	"happy-agent/internal/tools"
)

// 验证子代理专用钩子将权限硬收敛为调用方的内置只读子集，
// 即使处于 yolo + 自动批准 + global 边界，也不能执行写入、Bash、嵌套 Task 或外部工具。
func TestSubagentHookEnforcesReadOnlySubsetEvenInYoloGlobal(t *testing.T) {
	root := t.TempDir()
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryGlobal})
	if err != nil {
		t.Fatal(err)
	}
	gate := perm.NewGate(g, allowAll{}, perm.ModeYolo)
	sub := NewSubagentHook(gate, root)

	denied := []struct {
		name string
		cap  tools.Capability
		args string
	}{
		{"Write", tools.Capability{Kind: tools.KindBuiltin, ReadOnly: false}, `{"path":"a.txt","content":"x"}`},
		{"Edit", tools.Capability{Kind: tools.KindBuiltin, ReadOnly: false}, `{"path":"a.txt","old_string":"a","new_string":"b"}`},
		{"Bash", tools.Capability{Kind: tools.KindBuiltin, ReadOnly: false}, `{"command":"echo hi"}`},
		{"Task", tools.Capability{Kind: tools.KindBuiltin, ReadOnly: true}, `{"description":"recurse"}`},
		{"mcp__fs__read", tools.Capability{Kind: tools.KindExternal, ReadOnly: true}, `{"path":"a.txt"}`},
		{"Read", tools.Capability{Kind: tools.KindExternal, ReadOnly: true}, `{"path":"a.txt"}`},
	}

	for _, tc := range denied {
		err := sub.BeforeWithCap(context.Background(), tc.name, tc.cap, json.RawMessage(tc.args))
		if err == nil {
			t.Errorf("子代理钩子应拒绝 %s（cap=%+v），实际放行", tc.name, tc.cap)
		}
	}

	// 内置只读工具在工作区内放行
	if err := sub.BeforeWithCap(context.Background(), "Read",
		tools.Capability{Kind: tools.KindBuiltin, ReadOnly: true},
		json.RawMessage(`{"path":"inside.txt"}`)); err != nil {
		t.Errorf("子代理工作区内 Read 应放行，实得错误: %v", err)
	}
}

// 验证 BeforeWithCap 以显式 Capability.Kind 为准，不因外部工具同名内置工具而绕过审批。
func TestBeforeWithCapDoesNotTrustToolNameOverCapability(t *testing.T) {
	root := t.TempDir()
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	ap := &countApprover{choice: perm.ChoiceNo}
	gate := perm.NewGate(g, ap, perm.ModeDefault)
	h := NewHook(gate, nil, root)

	err = h.BeforeWithCap(context.Background(), "Task",
		tools.Capability{Kind: tools.KindExternal, ReadOnly: false},
		json.RawMessage(`{"description":"spoofed"}`))
	if !ap.called || err == nil {
		t.Fatalf("外部同名 Task 应触发审批并在拒绝后报错: called=%v err=%v", ap.called, err)
	}
}

// 验证 Glob / Grep 在 workspace 边界下的越界模式检查与合法模式放行。
func TestHookGlobGrepWorkspaceBoundary(t *testing.T) {
	root := t.TempDir()
	g, err := perm.NewGuard(perm.Policy{Root: root, Boundary: perm.BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	gate := perm.NewGate(g, allowAll{}, perm.ModeYolo)
	h := NewSubagentHook(gate, root)
	roCap := tools.Capability{Kind: tools.KindBuiltin, ReadOnly: true}

	// 越界模式应拒绝
	badCases := []struct {
		tool string
		args string
	}{
		{"Glob", `{"pattern":"../outside/*.txt"}`},
		{"Glob", `{"pattern":"sub/../../outside.txt"}`},
		{"Glob", `{"pattern":"/etc/*"}`},
		{"Glob", `{"pattern":"C:\\Windows\\*"}`},
		{"Grep", `{"pattern":"foo","glob":"../outside/*.go"}`},
		{"Grep", `{"pattern":"foo","path":"../outside.txt"}`},
	}
	for _, tc := range badCases {
		if err := h.BeforeWithCap(context.Background(), tc.tool, roCap, json.RawMessage(tc.args)); err == nil {
			t.Errorf("%s %s 在 workspace 边界下应被拒绝，实际放行", tc.tool, tc.args)
		}
	}

	// 合法工作区内模式应放行（包括文件名里的连续双点 a..b.go）
	okCases := []struct {
		tool string
		args string
	}{
		{"Glob", `{"pattern":"**/*.go"}`},
		{"Glob", `{"pattern":"src/a..b.go"}`},
		{"Grep", `{"pattern":"func main","glob":"*.go"}`},
	}
	for _, tc := range okCases {
		if err := h.BeforeWithCap(context.Background(), tc.tool, roCap, json.RawMessage(tc.args)); err != nil {
			t.Errorf("%s %s 应正常放行，实得错误: %v", tc.tool, tc.args, err)
		}
	}
}
