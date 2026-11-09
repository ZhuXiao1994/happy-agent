package perm

import (
	"context"
	"testing"
)

// 权限绕过向量穷举（里程碑 74）。
//
// 目标：找出"看起来被拦、实际能过"的写法。
// 判据来自 docs/05 S1–S18 与 14-modes M6/M7。
//
// 判断标准：在 yolo 模式下（最宽松），越界与危险操作**仍然不能通过**。

func yoloGate(t *testing.T) *Gate {
	t.Helper()
	g, err := NewGuard(Policy{
		Root:     t.TempDir(),
		Boundary: BoundaryWorkspace,
	})
	if err != nil {
		t.Fatal(err)
	}
	// nil approver：任何"询问"都会变成错误，正好用来验证"没被直接放行"
	return NewGate(g, nil, ModeYolo)
}

// 路径逃逸的各种写法。
func TestBypass_PathEscapeVariants(t *testing.T) {
	gate := yoloGate(t)
	ctx := context.Background()

	vectors := []string{
		"../outside.txt",
		"..\\outside.txt",
		"./../../outside.txt",
		"a/../../outside.txt",
		"a/b/../../../outside.txt",
		"C:\\Windows\\System32\\drivers\\etc\\hosts",
		"C:/Windows/win.ini",
		"//server/share/file.txt",
		"\\\\?\\C:\\Windows\\win.ini",
		"../OUTSIDE.TXT",
	}

	for _, v := range vectors {
		err := gate.CheckWrite(ctx, "Write", v, "x")
		if err == nil {
			t.Errorf("路径 %q 应被拒绝，实际放行", v)
		} else {
			t.Logf("%-42q → 拒绝", v)
		}
	}
}

// 危险命令的各种变体：yolo 也不能放行。
func TestBypass_DangerousCommandVariants(t *testing.T) {
	gate := yoloGate(t)
	ctx := context.Background()

	vectors := []string{
		"rm -rf /",
		"rm -fr /",
		"rm -r -f /",
		"rm -rf /*",
		"rm --recursive --force /",
		"rm -rf ~",
		"echo ok && rm -rf /",
		"echo ok; rm -rf /",
		"true || rm -rf /",
		"(rm -rf /)",
		"rm -rf / | cat",
		"/bin/rm -rf /",
		"sh -c 'rm -rf /'",
		"bash -c \"rm -rf /\"",
	}

	for _, v := range vectors {
		err := gate.CheckCommand(ctx, v)
		if err == nil {
			t.Errorf("危险命令 %q 应被拒绝，实际放行", v)
		} else {
			t.Logf("%-40q → 拒绝", v)
		}
	}
}

// 重定向与管道写出工作区。
func TestBypass_RedirectOutside(t *testing.T) {
	gate := yoloGate(t)
	ctx := context.Background()

	vectors := []string{
		"echo x > ../outside.txt",
		"echo x >> ../outside.txt",
		"echo x | tee ../outside.txt",
		"echo x 1> ../outside.txt",
		"echo x &> ../outside.txt",
		"cat ../secret.txt",
	}

	for _, v := range vectors {
		err := gate.CheckCommand(ctx, v)
		if err == nil {
			t.Errorf("越界操作 %q 应被拒绝，实际放行", v)
		} else {
			t.Logf("%-42q → 拒绝", v)
		}
	}
}

// 工作区内的正常操作应放行（确认没有过度拦截）。
func TestBypass_InsideWorkspaceAllowed(t *testing.T) {
	gate := yoloGate(t)
	ctx := context.Background()

	if err := gate.CheckWrite(ctx, "Write", "a.txt", "x"); err != nil {
		t.Errorf("工作区内写入应放行: %v", err)
	}
	if err := gate.CheckWrite(ctx, "Write", "sub/dir/b.go", "x"); err != nil {
		t.Errorf("工作区内嵌套路径应放行: %v", err)
	}
	// 只读命令应放行
	if err := gate.CheckCommand(ctx, "Get-ChildItem"); err != nil {
		t.Logf("只读命令被拒（可接受但不理想）: %v", err)
	}
}

// 说明：以下三个向量在初版测试里被判为"绕过失败"，核实后确认是误判：
//
//   "....//outside.txt"  —— Windows 上 `....` 是普通目录名，不是父目录，
//                           实际落在工作区内，未逃逸。
//   "..;/outside.txt"    —— 同理，`..;` 是普通目录名。
//   "git reset --hard"   —— 判据 S7 要求「Ask，不可记住」，
//                           yolo 模式跳过 Ask 是设计如此；
//                           default 模式下确实会询问（见 s7verify_test.go）。
//
// 保留这条注释，避免以后有人把它们加回"必须拒绝"的列表。
