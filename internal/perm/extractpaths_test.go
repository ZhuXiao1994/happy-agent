package perm

import "testing"

// 含空格的引号路径必须整体提取。
//
// 里程碑 148：ExtractPaths 原来用 strings.Fields，它不懂引号，
// 于是 `copy x.txt "C:\Program Files\evil.exe"` 被切成两条路径
// （`C:\Program` 和 `Files\evil.exe`）——边界检查看到的是错误的目标。
//
// 这个 bug 是"改 Summary 让拒绝原因可见"时才暴露的：
// 终端上打出 `权限拒绝 · 命令会写入 "C:\\Program"`，明显不对。
func TestExtractPathsRespectsQuotes(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{
			cmd:  `copy x.txt "C:\Program Files\evil.exe"`,
			want: []string{"x.txt", `C:\Program Files\evil.exe`},
		},
		{
			cmd:  `echo hi > "C:\Program Files\startup.bat"`,
			want: []string{`C:\Program Files\startup.bat`},
		},
		{
			cmd:  `csc.exe /out:"C:\Program Files\x.exe" a.cs`,
			want: []string{"csc.exe", `/out:C:\Program Files\x.exe`, "a.cs"},
		},
	}
	for _, c := range cases {
		got := ExtractPaths(c.cmd)
		if len(got) != len(c.want) {
			t.Errorf("%s\n  期望 %q\n  实得 %q", c.cmd, c.want, got)
			continue
		}
		for i := range c.want {
			if got[i] != c.want[i] {
				t.Errorf("%s\n  第 %d 项期望 %q，实得 %q", c.cmd, i, c.want[i], got[i])
			}
		}
	}
}

// UNC 路径的前导 \\ 不能被 Trim 掉。
//
// 否则 `\\server\share\out.txt` 会变成相对路径 `server\share\out.txt`，
// 边界检查把它当工作区内文件——**这是真的会漏判的方向**。
func TestExtractPathsPreservesUNC(t *testing.T) {
	cases := []string{
		`copy secret.txt "\\server\share\out.txt"`,
		`dir \\server\share`,
	}
	for _, cmd := range cases {
		got := ExtractPaths(cmd)
		found := false
		for _, p := range got {
			if len(p) >= 2 && p[:2] == `\\` {
				found = true
			}
		}
		if !found {
			t.Errorf("%s\n  应提取出以 \\\\ 开头的 UNC 路径，实得 %q", cmd, got)
		}
	}
}
