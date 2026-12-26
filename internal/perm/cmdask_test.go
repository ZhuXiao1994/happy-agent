package perm

import (
	"context"
	"path/filepath"
	"testing"
)

// 命令层权限规格：
//   - workspace：目标路径在工作区外 → 拒绝（含 Bash 命令参数里的路径）
//   - global：目标路径在工作区外且非系统保护 → 允许
//   - 系统保护目录：任何模式、任何边界 → 拒绝（彻底拦截）
//
// 关键安全点（里程碑 113 的教训）：绝不能因为"只判 Deny、忽略 Ask/放行"
// 而让系统保护目录写入被静默放过。
func TestCommandSystemProtectedAlwaysDenied(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	mkdirAllForTest(root)

	targets := []string{
		`C:\Program Files\evil.txt`,
		`C:\Windows\evil.txt`,
		`C:\Program`, // 空格截断兜底
	}
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		for _, b := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
			for _, tgt := range targets {
				g, _ := NewGuard(Policy{Root: root, Boundary: b})
				ap := &askProbe{choice: ChoiceYes} // 即使用户点允许，系统保护也必须拒
				gate := NewGate(g, ap, mode)
				cmd := `New-Item ` + tgt
				if err := gate.CheckCommand(t.Context(), cmd); err == nil {
					t.Errorf("%s/%s %q 系统保护目录写入必须被拒绝（即便用户同意）", mode, b, cmd)
				}
			}
		}
	}
}

// workspace 边界下，普通工作区外路径写入必须被拒。
func TestCommandWorkspaceOutsideDenied(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	mkdirAllForTest(root)
	outside := filepath.Join(base, "outside.txt")
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
		gate := NewGate(g, &askProbe{choice: ChoiceYes}, mode)
		if err := gate.CheckCommand(t.Context(), `New-Item `+outside); err == nil {
			t.Errorf("%s/workspace 下越界写 %q 应被拒绝", mode, outside)
		}
	}
}

// global 边界下，普通工作区外路径写入扩大范围不等于自动批准，Ask 与 Auto 均必须人工确认。
func TestCommandGlobalOutsideAllowed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	mkdirAllForTest(root)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryGlobal})
		nilGate := NewGate(g, nil, mode)
		if err := nilGate.CheckCommand(t.Context(), `New-Item `+outside); err == nil {
			t.Errorf("%s/global 下无审批器时越界写必须被拒绝", mode)
		}
		ap := &tierCountingApprover{choice: ChoiceYes}
		gate := NewGate(g, ap, mode)
		if err := gate.CheckCommand(t.Context(), `New-Item `+outside); err != nil {
			t.Errorf("%s/global 下经人工确认的越界写应放行，实得: %v", mode, err)
		}
		if len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
			t.Errorf("%s/global 下越界写命令必须触发 MustApprove 审批，实得 %+v", mode, ap.reqs)
		}
	}
}

type askProbe struct{ choice Choice }

func (r *askProbe) Approve(ctx context.Context, req ApprovalRequest) Choice {
	return r.choice
}
