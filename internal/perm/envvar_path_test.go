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

// 不含环境变量的普通工作区内路径在 Auto 档下不应被误拦，在 Ask 档下也不应因环境变量原因触发 MustApprove。
func TestPlainPathInsideNotAskedForEnvReason(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	autoGate := NewGate(g, nil, ModeYolo) // Auto：普通工作区内非只读命令直接放行
	ap := &tierCountingApprover{choice: ChoiceYes}
	askGate := NewGate(g, ap, ModeDefault) // Ask：仅普通审批（MustApprove=false）
	for _, cmd := range []string{
		`javac -d tools\java\build Triangle.java`,
		`go build ./...`,
		`echo hi > out.txt`,
	} {
		if err := autoGate.CheckCommand(context.Background(), cmd); err != nil {
			t.Errorf("Auto 档普通工作区内命令 %q 不应被询问，实得: %v", cmd, err)
		}
		ap.reqs = nil
		if err := askGate.CheckCommand(context.Background(), cmd); err != nil {
			t.Errorf("Ask 档经确认后普通工作区内命令 %q 应放行，实得: %v", cmd, err)
		}
		if len(ap.reqs) != 1 || ap.reqs[0].MustApprove {
			t.Errorf("Ask 档普通工作区内命令 %q 不应触发 MustApprove，实得: %+v", cmd, ap.reqs)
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

// 回归测试（真实会话 20261225-204729-931c）：
// PowerShell 对象属性访问（$_.Value / $blocks.Count / $_.Exception.GetType().Name）、
// 正则赋值表达式里的 /、当前工作区自引用 $PWD\happy.exe、以及 2>$null / 2>&1
// 不应被误判成外部环境变量路径而反复弹权限确认框。
func TestPowerShellExpressionsNotFalsePositiveAsked(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})
	gate := NewGate(g, nil, ModeYolo) // Auto 档：不含 $(...) 的合法工作区内命令直接放行

	cmds := []string{
		`go tool nm .\happy.exe 2>$null | Select-String -Pattern 'happy-agent/' | ForEach-Object { ($_ -split '\s+')[-1] }`,
		`$b = [System.IO.File]::ReadAllBytes((Join-Path (Get-Location) 'happy.exe')); $s = [System.Text.Encoding]::ASCII.GetString($b); $m = [regex]::Matches($s, 'happy-agent/[A-Za-z0-9_/\.]+'); $m | ForEach-Object { $_.Value } | Sort-Object -Unique`,
		`$b=[System.IO.File]::ReadAllBytes("$PWD\happy.exe");$s=[System.Text.Encoding]::ASCII.GetString($b);$m=[regex]::Matches($s,'happy-agent/internal/[A-Za-z0-9_/]+\.go');$m|ForEach-Object{$_.Value}|Sort-Object -Unique`,
		`$t = Get-Content -Raw .\loop-architecture.md; $blocks = [regex]::Matches($t,'(?s)mermaid(.*?)'); "mermaid blocks: $($blocks.Count)"; foreach($b in $blocks){ $c=$b.Groups[1].Value; $c.Length }`,
		`try { Get-Item .\a.txt } catch { $_.Exception.GetType().Name }`,
		`git status 2>&1`,
	}
	for i, cmd := range cmds {
		if got := EnvVarPaths(cmd); len(got) > 0 {
			t.Errorf("不应将普通 PowerShell 表达式误判为环境变量路径:\n  cmd: %s\n  got: %q", cmd, got)
		}
		if i == 3 {
			// 含 $(...) 子表达式替换的命令：不命中 EnvVarPaths，但按 v1.14 规则走不确定副作用确认。
			ap := &tierCountingApprover{choice: ChoiceNo}
			subGate := NewGate(g, ap, ModeYolo)
			_ = subGate.CheckCommand(context.Background(), cmd)
			if len(ap.reqs) != 1 || !ap.reqs[0].MustApprove || ap.reqs[0].Reason != "命令含子表达式替换 $(...)，副作用无法静态确定" {
				t.Errorf("含 $(...) 命令应仅因不确定副作用触发确认，实得 reqs=%+v", ap.reqs)
			}
			continue
		}
		if err := gate.CheckCommand(context.Background(), cmd); err != nil {
			t.Errorf("工作区内合法 PowerShell 命令不应弹确认框:\n  cmd: %s\n  err: %v", cmd, err)
		}
	}
}

type countingApprover struct {
	choice Choice
	calls  int
}

func (c *countingApprover) Approve(ctx context.Context, req ApprovalRequest) Choice {
	c.calls++
	return c.choice
}

// 安全底线：$PWD 配合 .. 逃逸仍必须拦截，多变量路径合并只问一次。
func TestPwdEscapeStillAskedAndMultiEnvAskedOnce(t *testing.T) {
	root := t.TempDir()
	g, _ := NewGuard(Policy{Root: root, Boundary: BoundaryWorkspace})

	// 1) $PWD\..\secret.txt 不可放行
	if got := EnvVarPaths(`echo hi > "$PWD\..\secret.txt"`); len(got) == 0 {
		t.Fatalf(`"$PWD\..\secret.txt" 含 .. 逃逸，应被 EnvVarPaths 捕获`)
	}

	// 2) 一条命令含多个环境变量路径，合并只弹一次框
	ap := &countingApprover{choice: ChoiceYes}
	gate := NewGate(g, ap, ModeDefault)
	if err := gate.CheckCommand(context.Background(), `copy "%TEMP%\a.txt" "%USERPROFILE%\b.txt"`); err != nil {
		t.Fatalf("用户允许后应放行，实得: %v", err)
	}
	if ap.calls != 1 {
		t.Fatalf("多环境变量路径应合并只弹 1 次确认框，实得 %d 次", ap.calls)
	}
}

// 无害流重定向（2>$null / 2>&1 / 2>/dev/null / 2>NUL）不破坏只读判定，
// 但真实写文件重定向（> out.txt / > NULfoo.txt / >> $null）仍判为非只读。
func TestHarmlessStreamRedirectsReadOnly(t *testing.T) {
	for _, ro := range []string{
		`ls 2>$null`,
		`ls 2> $null`,
		`git status 2>&1`,
		`rg foo 2>/dev/null`,
		`dir 2>NUL`,
	} {
		if !IsReadOnlyCommand(ro) {
			t.Errorf("无害流重定向 %q 应识别为只读", ro)
		}
	}
	for _, rw := range []string{
		`ls > out.txt`,
		`ls > NULfoo.txt`,
		`ls >> $null`,
		`ls 2> err.log`,
	} {
		if IsReadOnlyCommand(rw) {
			t.Errorf("写文件重定向 %q 不应识别为只读", rw)
		}
	}
}
