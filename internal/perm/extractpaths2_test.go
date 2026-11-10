package perm

import (
	"strings"
	"testing"
)

// 含斜杠但不是路径的 token 不该被当成路径。
//
// 里程碑 161：新用户第一次问"这个目录里有什么"，happy 连吃三次权限拒绝：
//
//	"\\\\node_modules\\\\|\\\\.git\\\\" 在工作区外   ← 那是正则
//	"/c" 在工作区外                              ← 那是 cmd 的开关
//
// ExtractPaths 原来用 `strings.ContainsAny(t, "/\\")` 一刀切，
// 任何含斜杠的东西都算路径。用户完全不明白为什么正常命令被拒。
func TestExtractPathsSkipsNonPaths(t *testing.T) {
	cases := []string{
		`cmd /c dir`,                   // Windows 命令开关
		`dir /Q`,                       // 开关
		`curl https://example.com/api`, // URL
		`Get-ChildItem | Where-Object { $_.Name -notmatch "\\node_modules\\|\\.git\\" }`, // 正则
	}
	for _, c := range cases {
		got := ExtractPaths(c)
		for _, p := range got {
			if p == "/c" || p == "/Q" || strings.Contains(p, "://") || strings.Contains(p, "node_modules") {
				t.Errorf("%s\n  不该把 %q 当成路径，完整提取结果 %q", c, p, got)
			}
		}
	}
}

// 真正的路径一个都不能漏——这是安全方向。
func TestExtractPathsStillCatchesRealPaths(t *testing.T) {
	cases := []struct {
		cmd  string
		want string
	}{
		{`cat ..\secret.txt`, `..\secret.txt`},
		{`type C:\Windows\win.ini`, `C:\Windows\win.ini`},
		{`copy a "\\server\share\out.txt"`, `\\server\share\out.txt`},
		{`dir \\server\share`, `\\server\share`},
		{`Get-Content ../../etc/passwd`, `../../etc/passwd`},
	}
	for _, c := range cases {
		got := ExtractPaths(c.cmd)
		found := false
		for _, p := range got {
			if p == c.want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s\n  应提取出 %q，实得 %q", c.cmd, c.want, got)
		}
	}
}
