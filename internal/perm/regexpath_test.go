package perm

import "testing"

// 正则转义（\w+、\d{3} 等）不是文件路径，不该被当越界路径拒绝。
//
// 真实 bug：`grep "\w+" repl.go` 被 ExtractPaths 抽出 `\w+`，
// 判成工作区外 → 正常搜索被"权限拒绝"。
func TestExtractPathsSkipsRegexEscapes(t *testing.T) {
	cases := []string{
		`grep -n "\w+" repl.go`,
		`rg "\d{3}" .`,
		`Select-String -Pattern "\w+" repl.go`,
		`grep -E "\bword\b" a.txt`,
		`rg "\.git" .`,
	}
	for _, c := range cases {
		for _, p := range ExtractPaths(c) {
			if p == `\w+` || p == `\d{3}` || p == `\bword\b` || p == `\.git` {
				t.Errorf("%q 不应把正则 %q 当路径，完整: %v", c, p, ExtractPaths(c))
			}
		}
	}
}

// 但真正的路径一个都不能漏（安全方向）。
func TestRegexFixKeepsRealPaths(t *testing.T) {
	cases := []struct{ cmd, want string }{
		{`type C:\Windows\win.ini`, `C:\Windows\win.ini`},
		{`cat ..\secret.txt`, `..\secret.txt`},
		{`copy a "\\server\share\out.txt"`, `\\server\share\out.txt`},
		{`Get-Content ../../etc/passwd`, `../../etc/passwd`},
	}
	for _, c := range cases {
		found := false
		for _, p := range ExtractPaths(c.cmd) {
			if p == c.want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s 应提取出 %q，实得 %v", c.cmd, c.want, ExtractPaths(c.cmd))
		}
	}
}

// isRegexEscapeToken 直接单测：正则命中，路径不命中。
func TestIsRegexEscapeToken(t *testing.T) {
	regexTokens := []string{`\w+`, `\d{3}`, `\bword\b`, `\.git`, `\s*`, `\W`}
	for _, tk := range regexTokens {
		if !isRegexEscapeToken(tk) {
			t.Errorf("%q 应判为正则", tk)
		}
	}
	pathTokens := []string{
		`C:\Windows`, `..\secret.txt`, `\\server\share`,
		`\node_modules`, `\Windows`, `a.txt`,
	}
	for _, tk := range pathTokens {
		if isRegexEscapeToken(tk) {
			t.Errorf("%q 不应判为正则（它是路径）", tk)
		}
	}
}
