package perm

import (
	"context"
	"path/filepath"
	"testing"
)

// 里程碑 206：运行模式必须能在**运行时**变更。
//
// 真实缺陷：Gate.Mode 是启动时按 cfg.Mode 定死的字段，/mode plan 只重建了
// core.Session（工具集过滤），权限判定仍停留在启动模式。用户实测在 plan 模式里
// 执行写命令时弹出了 default 的权限确认框（而不是被 plan 直接拒绝）。
//
// 这些测试锁住"切模式后判定立刻变化"这一行为。
func TestGateSetModeTakesEffectImmediately(t *testing.T) {
	root := t.TempDir()
	g, err := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	ap := &recordingApprover{choice: ChoiceYes}
	gate := NewGate(g, ap, ModeDefault)

	// default（Ask）：工作区内的普通写命令会询问用户。
	if err := gate.CheckCommand(t.Context(), `Set-Content a.txt x`); err != nil {
		t.Fatalf("default 模式经确认的工作区内写命令应放行，实得: %v", err)
	}
	if !ap.called {
		t.Fatal("default（Ask）模式工作区内普通写命令应询问用户")
	}
	ap.called = false

	// 切到 plan：同样一条命令必须被拒，且**不能**走询问（plan 是硬只读）。
	gate.SetMode(ModePlan)
	if err := gate.CheckCommand(t.Context(), `Set-Content a.txt x`); err == nil {
		t.Fatal("plan 模式应拒绝写命令")
	}
	if ap.called {
		t.Fatal("plan 模式拒绝写命令时不应询问用户（权限框是 default 的路径）")
	}

	// plan 下只读命令仍放行（聚合查询能力不能丢）。
	if err := gate.CheckCommand(t.Context(), `Get-ChildItem`); err != nil {
		t.Fatalf("plan 模式应放行只读命令，实得: %v", err)
	}

	// 切回 default：写命令恢复询问后放行，说明 SetMode 是双向生效的。
	gate.SetMode(ModeDefault)
	if err := gate.CheckCommand(t.Context(), `Set-Content a.txt x`); err != nil || !ap.called {
		t.Fatalf("切回 default 后写命令应询问后放行，called=%v err=%v", ap.called, err)
	}
}

// 含环境变量路径的命令在 plan 下也必须直接拒绝——不能因为"路径落点无法静态确认"
// 就退化成权限询问（那正是用户看到的那个框）。
func TestGatePlanModeNeverAsksOnEnvVarPath(t *testing.T) {
	g, _ := NewGuard(Policy{Root: t.TempDir(), Boundary: BoundaryWorkspace})
	ap := &recordingApprover{choice: ChoiceYes}
	gate := NewGate(g, ap, ModePlan)

	if err := gate.CheckCommand(t.Context(), `Set-Content "$env:TEMP\x.txt" hello`); err == nil {
		t.Fatal("plan 模式应拒绝写命令（含环境变量路径也一样）")
	}
	if ap.called {
		t.Fatal("plan 模式不应触发权限询问")
	}
}

// 里程碑 220：边界档位必须能在运行时切换。
//
// 真实缺陷：/perm global 只改了 liveSession.boundary（底栏显示"所有目录"），
// perm.Guard 仍拿着启动时的 workspace；于是 Read / Bash 继续报
// "在工作区外（当前边界为 workspace）"。
func TestGuardSetBoundaryTakesEffect(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	g, err := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	ap := &recordingApprover{choice: ChoiceNo}
	gate := NewGate(g, ap, ModeDefault)
	cmd := `Get-Content "` + outsideFile + `"`

	// workspace：工作区外读被拒，命令同样被拒。
	if got := g.Read(outsideFile); got != Deny {
		t.Fatalf("workspace 边界下读工作区外应为 Deny，实得 %v", got)
	}
	if err := gate.CheckCommand(t.Context(), cmd); err == nil {
		t.Fatal("workspace 边界下读工作区外命令应被拒")
	}

	// 切 global：同一条命令立刻放行，且不需要任何确认。
	g.SetBoundary(BoundaryGlobal)
	if got := g.PolicyBoundary(); got != BoundaryGlobal {
		t.Fatalf("PolicyBoundary() = %v，期望 global", got)
	}
	if got := g.Read(outsideFile); got != Allow {
		t.Fatalf("global 边界下读工作区外应为 Allow，实得 %v", got)
	}
	if err := gate.CheckCommand(t.Context(), cmd); err != nil {
		t.Fatalf("global 边界下读工作区外应放行，实得: %v", err)
	}
	if ap.called {
		t.Fatal("global 边界下读工作区外不该弹权限确认")
	}

	// 写：workspace 直接 Deny；global 变成 Ask（由 Gate 按边界语义放行）。
	if got := g.Write(outsideFile); got != Ask {
		t.Fatalf("global 边界下越界写应为 Ask，实得 %v", got)
	}
	g.SetBoundary(BoundaryWorkspace)
	if got := g.Write(outsideFile); got != Deny {
		t.Fatalf("切回 workspace 后越界写应为 Deny，实得 %v", got)
	}
	// 切回后读也恢复拒绝。
	if err := gate.CheckCommand(t.Context(), cmd); err == nil {
		t.Fatal("切回 workspace 后读工作区外应再次被拒")
	}

	// 未知值按最保守的 workspace 处理。
	g.SetBoundary(Boundary("bogus"))
	if got := g.PolicyBoundary(); got != BoundaryWorkspace {
		t.Fatalf("未知边界应回退 workspace，实得 %v", got)
	}
}

// nil Guard 上调用 SetBoundary 必须无害（启动早期可能尚未装配）。
func TestGuardSetBoundaryNilSafe(t *testing.T) {
	var g *Guard
	g.SetBoundary(BoundaryGlobal) // 不应 panic
}

// Guard 的 plan 强制只读开关同样要在运行时生效（/mode 进出 plan 时更新）。
func TestGuardSetReadOnly(t *testing.T) {
	g, err := NewGuard(Policy{Root: t.TempDir(), Boundary: BoundaryWorkspace})
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	if got := g.Write("a.txt"); got != Allow {
		t.Fatalf("只读关闭时工作区内写入应 Allow，实得 %v", got)
	}
	g.SetReadOnly(true)
	if !g.ReadOnly() {
		t.Fatal("SetReadOnly(true) 后 ReadOnly() 应为 true")
	}
	if got := g.Write("a.txt"); got != Deny {
		t.Fatalf("只读开启时写入必须 Deny，实得 %v", got)
	}
	g.SetReadOnly(false)
	if got := g.Write("a.txt"); got != Allow {
		t.Fatalf("只读关闭后写入应恢复 Allow，实得 %v", got)
	}
}

// Mode() 在 nil Gate 上要安全（applyPermMode 允许 gate 尚未装配）。
func TestGateNilModeSafe(t *testing.T) {
	var g *Gate
	if g.Mode() != ModeDefault {
		t.Fatal("nil Gate 的 Mode() 应回退 default")
	}
	g.SetMode(ModePlan) // 不应 panic
}

func TestGateNilApproverSafe(t *testing.T) {
	var g *Gate
	g.SetApprover(nil) // 不应 panic
	if g.currentApprover() != nil {
		t.Fatal("nil Gate 的 currentApprover 应为 nil")
	}
}

// 里程碑 207：交互式 REPL 启动后要能把审批器换掉（确认框改画在屏幕里）。
// 换掉之后的下一次判定必须用新审批器。
type switchApprover struct {
	calls  int
	choice Choice
}

func (a *switchApprover) Approve(ctx context.Context, req ApprovalRequest) Choice {
	a.calls++
	return a.choice
}

func TestGateSetApproverTakesEffect(t *testing.T) {
	g, err := NewGuard(Policy{Root: t.TempDir(), Boundary: BoundaryWorkspace})
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	deny := &switchApprover{choice: ChoiceNo}
	gate := NewGate(g, deny, ModeDefault)

	// 含环境变量的写路径在 default 下一定会 Ask。
	cmd := `Set-Content "$env:TEMP\x.txt" hello`
	if err := gate.CheckCommand(t.Context(), cmd); err == nil {
		t.Fatal("审批器拒绝后应返回错误")
	}
	if deny.calls != 1 {
		t.Fatalf("旧审批器应被调用 1 次，实得 %d", deny.calls)
	}

	allow := &switchApprover{choice: ChoiceYes}
	gate.SetApprover(allow)
	if err := gate.CheckCommand(t.Context(), cmd); err != nil {
		t.Fatalf("换上新审批器（允许）后应放行，实得: %v", err)
	}
	if allow.calls != 1 {
		t.Fatalf("新审批器应被调用 1 次，实得 %d", allow.calls)
	}
	if deny.calls != 1 {
		t.Fatalf("旧审批器不应再被调用，实得 %d", deny.calls)
	}
}
