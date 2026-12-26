package main

import (
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
)

// 里程碑 206：/mode 切换必须同时切换"模型能看见的工具"和"权限层真正拦不拦"。
//
// 真实缺陷：Gate 在 buildWorkspace 里按启动时的 cfg.Mode 构造，之后再也不更新。
// 用户在 default 里 /mode plan 后，工具集变只读，但权限判定仍按 default 走，
// 写命令会弹出权限确认框（plan 本该直接拒绝）。
func TestApplyPermModeSwitchesGateAndGuard(t *testing.T) {
	g, err := perm.NewGuard(perm.Policy{
		Root:     t.TempDir(),
		Boundary: perm.BoundaryWorkspace,
	})
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	gate := perm.NewGate(g, nil, perm.ModeDefault)

	// 切到 plan：判定器与守卫都要变成只读语义。
	applyPermMode(gate, g, "plan")
	if got := gate.Mode(); got != perm.ModePlan {
		t.Fatalf("gate.Mode() = %v，期望 plan", got)
	}
	if !g.ReadOnly() {
		t.Fatal("进 plan 后 Guard 应处于只读")
	}
	if err := gate.CheckCommand(t.Context(), `Set-Content a.txt x`); err == nil {
		t.Fatal("plan 模式下写命令必须被拒")
	}

	// 切回 default（Ask）：两者都要恢复，且工作区内普通写命令须触发询问。
	applyPermMode(gate, g, "default")
	if got := gate.Mode(); got != perm.ModeDefault {
		t.Fatalf("gate.Mode() = %v，期望 default", got)
	}
	if g.ReadOnly() {
		t.Fatal("出 plan 后 Guard 应恢复可写")
	}
	if err := gate.CheckCommand(t.Context(), `Set-Content a.txt x`); err == nil {
		t.Fatal("default（Ask）模式下无审批器时写命令应要求确认")
	}
	ap := &recordingApprover{choice: perm.ChoiceYes}
	gate.SetApprover(ap)
	if err := gate.CheckCommand(t.Context(), `Set-Content a.txt x`); err != nil || len(ap.reqs) != 1 {
		t.Fatalf("default（Ask）模式下经确认后工作区内写命令应放行，err=%v reqs=%d", err, len(ap.reqs))
	}
}

// 里程碑 220：/perm 的入口是 liveSession.SetBoundary，它必须通知权限层。
func TestLiveSessionSetBoundarySyncsPermBoundary(t *testing.T) {
	l := &liveSession{boundary: "workspace"}
	var called []string
	l.permBoundary = func(b string) { called = append(called, b) }

	l.SetBoundary("global")
	if l.Boundary() != "global" {
		t.Fatalf("Boundary() = %q，期望 global", l.Boundary())
	}
	if len(called) != 1 || called[0] != "global" {
		t.Fatalf("permBoundary 应收到 global，实际 %v", called)
	}

	l.SetBoundary("workspace")
	if len(called) != 2 || called[1] != "workspace" {
		t.Fatalf("切回 workspace 也应通知权限层，实际 %v", called)
	}
}

// 早期启动阶段 gate/guard 尚未装配时，同步函数必须无害。
func TestApplyPermModeNilSafe(t *testing.T) {
	applyPermMode(nil, nil, "plan")
	applyPermMode(nil, nil, "default")
}

// /mode 的入口是 liveSession.SetMode：它必须在重建会话之前通知权限层。
func TestLiveSessionSetModeSyncsPermMode(t *testing.T) {
	l := &liveSession{mode: "default"}
	var called []string
	l.permMode = func(m string) { called = append(called, m) }
	var rebuilt []string
	l.rebuild = func(m string) *core.Session {
		rebuilt = append(rebuilt, m)
		return nil
	}

	l.SetMode("plan")
	if l.Mode() != "plan" {
		t.Fatalf("Mode() = %q，期望 plan", l.Mode())
	}
	if len(called) != 1 || called[0] != "plan" {
		t.Fatalf("permMode 应收到 plan，实际 %v", called)
	}
	if len(rebuilt) != 1 || rebuilt[0] != "plan" {
		t.Fatalf("rebuild 应收到 plan，实际 %v", rebuilt)
	}

	l.SetMode("default")
	if l.Mode() != "build" || l.SavedApprovalLevel() != core.PermAsk {
		t.Fatalf("default 别名应归一为 build+ask，实得 mode=%q saved=%q", l.Mode(), l.SavedApprovalLevel())
	}
	if len(called) != 2 || called[1] != "build" {
		t.Fatalf("切回 default(build) 也应通知权限层，实际 %v", called)
	}
}
