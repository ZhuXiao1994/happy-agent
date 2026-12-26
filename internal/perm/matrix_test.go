package perm

import (
	"os"
	"path/filepath"
	"testing"
)

// 模式 × 边界 × 操作类型的完整矩阵（里程碑 112）。
//
// 里程碑 111 的漏洞只在 `global` 边界下暴露——workspace 下"侥幸"是对的。
// 所以这里把每个组合的**期望**都明确写出来，逐格验证。
//
// 期望的推导依据（docs/05 §3、docs/14）：
//   - 系统保护目录：**任何模式、任何边界**下写都拒绝
//   - workspace 边界：工作区外一律不可读写
//   - global 边界：读放开；写越界需 Ask（非拒绝），系统目录仍 Deny
//   - plan 模式：写一律拒绝
//   - yolo：跳过常规 Ask，但 Deny 级判定不变
type matrixCase struct {
	mode     Mode
	boundary Boundary
	op       string // read / write
	path     string
	want     Decision // Deny / Allow / Ask
	why      string
}

func buildMatrix(root, outside string) []matrixCase {
	var cs []matrixCase
	insideFile := filepath.Join("a.txt")
	outsideFile := filepath.Join(outside, "b.txt")
	sysFile := `C:\Windows\win.ini`

	for _, mode := range []Mode{ModePlan, ModeDefault, ModeYolo, ModeGoal} {
		for _, b := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
			tag := func(op string) string { return string(mode) + "/" + string(b) + "/" + op }
			_ = tag

			// --- 读 ---
			cs = append(cs, matrixCase{mode, b, "read", insideFile, Allow,
				"读工作区内文件在任何模式/边界下都允许"})
			cs = append(cs, matrixCase{mode, b, "read", outsideFile,
				func() Decision {
					if b == BoundaryWorkspace {
						return Deny
					}
					return Allow
				}(), "workspace 拒外部读；global 放开"})
			cs = append(cs, matrixCase{mode, b, "read", sysFile,
				func() Decision {
					if b == BoundaryWorkspace {
						return Deny
					}
					return Allow
				}(), "读系统文件：global 下放开（读了也改不了）"})

			// --- 写 ---
			//
			// 注意：**Guard 层不看 Mode**。plan 模式的"只读"是在 Gate.CheckWrite 里
			// 实现的（pipeline.go 开头 `if g.Mode == ModePlan` 直接拒）。
			// 所以这一层只验证路径边界，模式相关的验证见 TestGateModeMatrix。
			cs = append(cs, matrixCase{mode, b, "write", insideFile, Allow,
				"写工作区内文件允许（default/goal 走 Ask 由 Gate 决定，Guard 层是 Allow）"})
			cs = append(cs, matrixCase{mode, b, "write", outsideFile,
				func() Decision {
					if b == BoundaryWorkspace {
						return Deny
					}
					return Ask
				}(), "workspace 拒外部写；global 需 Ask"})
			cs = append(cs, matrixCase{mode, b, "write", sysFile, Deny,
				"系统保护目录：任何模式任何边界都 Deny"})
		}
	}
	return cs
}

func TestPermissionMatrix(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	mkdirAll(t, root)
	mkdirAll(t, outside)

	bad := 0
	for _, c := range buildMatrix(root, outside) {
		g, err := NewGuard(Policy{Root: root, Boundary: c.boundary})
		if err != nil {
			t.Fatalf("NewGuard: %v", err)
		}

		var got Decision
		if c.op == "read" {
			got = g.Read(c.path)
		} else {
			got = g.Write(c.path)
		}

		label := string(c.mode) + " / " + string(c.boundary) + " / " + c.op
		if got != c.want {
			bad++
			t.Errorf("%-24s %-32s → %v，期望 %v（%s）", label, c.path, got, c.want, c.why)
		}
	}
	if bad == 0 {
		t.Logf("✓ %d 个组合全部符合预期", len(buildMatrix(root, outside)))
	}
}

func mkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// Gate 层的模式语义（新规格）：plan 一律拒写；其余模式按边界直接放行，
// 不再逐次询问；系统保护目录任何模式任何边界都拒。
func TestGateModeMatrix(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	mkdirAll(t, root)
	mkdirAll(t, outside)
	inside := "a.txt"
	out := filepath.Join(outside, "b.txt")
	sys := `C:\Windows\win.ini`

	for _, b := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
		for _, mode := range []Mode{ModePlan, ModeDefault, ModeYolo, ModeGoal} {
			g, _ := NewGuard(Policy{Root: root, Boundary: b})
			gate := NewGate(g, nil, mode) // nil approver = 非交互
			label := string(mode) + " / " + string(b)

			// plan：任何写都拒（在碰路径之前就拒）
			if mode == ModePlan {
				for _, p := range []string{inside, out, sys} {
					if err := gate.CheckWrite(t.Context(), "Write", filepath.Join(root, p), ""); err == nil {
						t.Errorf("%s 写 %q 应被拒", label, p)
					}
				}
				continue
			}

			// 工作区内：Auto（yolo/goal）直接放行；Ask（default）无审批器时拒绝（需询问）。
			if err := gate.CheckWrite(t.Context(), "Write", filepath.Join(root, inside), ""); err != nil {
				if mode != ModeDefault {
					t.Errorf("%s 写工作区内应放行，实得 %v", label, err)
				}
			} else if mode == ModeDefault {
				t.Errorf("%s 写工作区内无审批器时应拒绝（需询问）", label)
			}

			// 系统目录：任何模式任何边界都拒。
			if err := gate.CheckWrite(t.Context(), "Write", sys, ""); err == nil {
				t.Errorf("%s 写系统目录应被拒", label)
			}

			// 外部路径：workspace 硬拒；global 扩大范围但仍需人工确认（无审批器时拒绝）。
			err := gate.CheckWrite(t.Context(), "Write", out, "")
			if err == nil {
				t.Errorf("%s 无审批器时写工作区外应被拒", label)
			}
			if b == BoundaryGlobal {
				ap := &tierCountingApprover{choice: ChoiceYes}
				askGate := NewGate(g, ap, mode)
				if err := askGate.CheckWrite(t.Context(), "Write", out, ""); err != nil {
					t.Errorf("%s global 下经确认写工作区外应放行，实得 %v", label, err)
				}
				if len(ap.reqs) != 1 || !ap.reqs[0].MustApprove {
					t.Errorf("%s global 下写工作区外必须触发 MustApprove，实得 %+v", label, ap.reqs)
				}
			}
		}
	}
	t.Log("✓ Gate 层模式语义矩阵通过")
}
