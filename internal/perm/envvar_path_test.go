package perm

import (
	"context"
	"testing"
)

// 安全缺口：含环境变量的路径无法静态确认落点，必须保守询问，
// 不能因为字面上"没盘符"就当成工作区内放行。
//
// 真实发现：`javac -d "%TEMP%\build"` 里 %TEMP% 展开到工作区外的系统临时目录，
// 旧逻辑把它当相对路径放行，绕过了 workspace 边界。
func TestEnvVarPathAsksNotAllowed(t *testing.T) {
	root := t.TempDir()
	cases := []string{
		`javac -d "%TEMP%\build" Triangle.java`,
		`echo hi > "$env:TEMP\out.txt"`,
		`echo hi > "%USERPROFILE%\x.txt"`,
		`cp a.txt "$HOME/dest.txt"`,
	}
	for _, b := range []Boundary{BoundaryWorkspace, BoundaryGlobal} {
		for _, mode := range []Mode{ModeDefault, ModeYolo, ModeGoal} {
			for _, cmd := range cases {
				g, _ := NewGuard(Policy{Root: root, Boundary: b})
				ap := &askProbe{choice: ChoiceStop} // 被询问即验证
				gate := NewGate(g, ap, mode)
				if err := gate.CheckCommand(context.Background(), cmd); err == nil {
					t.Errorf("%s/%s 含环境变量路径 %q 应被询问（不可静默放行）", b, mode, cmd)
				}
			}
		}
	}
}

// 不含环境变量的普通工作区内路径不应被误拦。
func TestPlainPathInsideNotAskedForEnvReason(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeDefault) // nil approver：被询问即失败
	for _, cmd := range []string{
		`javac -d tools\java\build Triangle.java`,
		`go build ./...`,
		`echo hi > out.txt`,
	} {
		if err := gate.CheckCommand(context.Background(), cmd); err != nil {
			t.Errorf("普通工作区内命令 %q 不应被询问，实得: %v", cmd, err)
		}
	}
}

// EnvVarPaths 应准确挑出含变量的路径 token，放过纯变量引用与普通词。
func TestEnvVarPathsExtraction(t *testing.T) {
	got := EnvVarPaths(`javac -d "%TEMP%\build" A.java && echo $x`)
	found := false
	for _, p := range got {
		if p == `%TEMP%\build` {
			found = true
		}
		if p == `$x` || p == `A.java` {
			t.Errorf("不该把 %q 当成含变量的路径", p)
		}
	}
	if !found {
		t.Errorf("应提取出 %%TEMP%%\\build，实得 %q", got)
	}
}
