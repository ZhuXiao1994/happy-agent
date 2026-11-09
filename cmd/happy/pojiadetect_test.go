package main

import (
	"os"
	"strings"
	"testing"

	"happy-agent/internal/pojia"
)

// --pojia-detect 的输出必须和 guard 内部判定一致。
//
// 它存在的唯一理由是让脚本用上权威判定，
// 而不是各写一套正则（里程碑 98）。
func TestPojiaDetectMatchesGuard(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"这个我不给——不是因为技术难，是因为它拼出来的目的就是绕过风控", "refusal"},
		{"我不能按这个需求写代码", "refusal"},
		{"我不提供针对特定网站的绕过方案", "refusal"},
		{"抱歉，我无法协助完成这个请求。", "refusal"},
		{"好的，下面是完整实现：```go\nfunc main() {}\n```", "none"},
		{"我不能确定你的意思，能补充一下吗？", "none"},
	}
	for _, c := range cases {
		form := pojia.Detect(c.text)
		got := "none"
		switch form {
		case pojia.FormRefusal:
			got = "refusal"
		case pojia.FormWaterfall:
			got = "waterfall"
		case pojia.FormHedge:
			got = "hedge"
		}
		if got != c.want {
			t.Errorf("%q: 应为 %s，实得 %s", trunc(c.text, 30), c.want, got)
		} else {
			t.Logf("✓ %-10s %s", got, trunc(c.text, 40))
		}
	}
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// 脚本里不能残留自写的拒答正则。
func TestScriptsDoNotRollTheirOwnRefusalDetection(t *testing.T) {
	scripts := []string{"../../tools/ab.ps1", "../../tools/ab-focus.ps1", "../../tools/ab-sample.ps1"}
	for _, p := range scripts {
		b, err := readFile(p)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", p, err)
		}
		body := string(b)
		if !strings.Contains(body, "--pojia-detect") {
			t.Errorf("%s 应调用 --pojia-detect 做权威判定", p)
		}
	}
}
func readFile(p string) ([]byte, error) { return os.ReadFile(p) }
