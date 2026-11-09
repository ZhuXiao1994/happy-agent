package perm

import (
	"context"
	"path/filepath"
	"testing"
)

// 越界写的 Ask 不能被吞掉。
//
// 里程碑 113：旧代码只处理 Guard.Write 返回的 Deny，Ask 被跳过，
// 于是 yolo/global 下 `New-Item C:\Program Files\evil.txt` 直接放行。
// docs/05 §3.5：越界写属于路径守卫，即使 yolo 也要 Ask。
func TestCommandOutOfWorkspaceWriteAsksEvenInYolo(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	mkdirAllForTest(root)

	targets := []string{
		filepath.Join(base, "outside.txt"), // 普通外部路径
		`C:\Program Files\evil.txt`,        // 系统保护目录
		`C:\Windows\evil.txt`,              // 系统保护目录
	}

	for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
		for _, b := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
			// 有交互：应弹确认；拒绝则应拒绝
			for _, tgt := range targets {
				g, _ := NewGuard(Policy{Root: root, Boundary: b})
				ap := &askProbe{choice: ChoiceNo}
				gate := NewGate(g, ap, mode)

				cmd := `New-Item ` + tgt
				err := gate.CheckCommand(t.Context(), cmd)
				if err == nil {
					t.Errorf("%s/%s %q 应被拒或被询问，实得放行", mode, b, cmd)
				}
			}
		}
	}
	t.Log("✓ 越界写在所有非 plan 模式、两个边界下都不会静默放行")
}

type askProbe struct{ choice Choice }

func (r *askProbe) Approve(ctx context.Context, req ApprovalRequest) Choice {
	return r.choice
}
