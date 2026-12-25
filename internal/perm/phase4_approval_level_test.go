package perm

import (
	"context"
	"testing"
)

// TestPhase4_OrthogonalApprovalLevelOverride 验证阶段四正交权限档位：
// 如 loop/goal 工作流叠加 read-only 档位时拒绝写入与非只读命令；
// 叠加 ask 档位时不自动放行可自动批准项；且硬拒绝与必须批准底线始终不变。
func TestPhase4_OrthogonalApprovalLevelOverride(t *testing.T) {
	root := t.TempDir()
	g, err := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	if err != nil {
		t.Fatal(err)
	}
	ap := &tierCountingApprover{choice: ChoiceNo}
	gate := NewGate(g, ap, ModeLoop)

	// 默认 loop 展开为 auto
	if gate.ApprovalLevel() != LevelAuto {
		t.Fatalf("loop 默认批准档位应为 auto，实得 %q", gate.ApprovalLevel())
	}

	// 高级组合：loop + read-only → 拒绝写文件与写命令，保留只读命令
	gate.SetApprovalLevel(LevelReadOnly)
	if !g.ReadOnly() {
		t.Fatal("SetApprovalLevel(read-only) 应同步设置 Guard.ReadOnly=true")
	}
	if err := gate.CheckWrite(context.Background(), "Write", "a.go", ""); err == nil {
		t.Fatal("read-only + loop 必须拒绝写文件")
	}
	if err := gate.CheckCommand(context.Background(), `Set-Content a.txt hi`); err == nil {
		t.Fatal("read-only + loop 必须拒绝写命令")
	}
	if err := gate.CheckCommand(context.Background(), `Get-ChildItem`); err != nil {
		t.Fatalf("read-only + loop 应放行只读命令，实得: %v", err)
	}

	// 高级组合：goal + ask → 不再自动放行 TierAutoApprovable
	gate.SetMode(ModeGoal)
	gate.SetApprovalLevel(LevelAsk)
	if g.ReadOnly() {
		t.Fatal("切到 ask 后 Guard.ReadOnly 应恢复 false")
	}
	if err := gate.askTier(context.Background(), TierAutoApprovable, "Tool", "x", "常规操作", "", "low"); err == nil || len(ap.reqs) != 1 {
		t.Fatalf("ask + goal 下 TierAutoApprovable 应触发询问，err=%v reqs=%d", err, len(ap.reqs))
	}
}
