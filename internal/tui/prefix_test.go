package tui

import (
	"context"
	"strings"
	"testing"
)

// 参数前缀必须能展开成完整值。
//
// 里程碑 157：用户最初要求 Tab 键切模式，但那需要自己处理每个按键，
// 无法自动化测试且在 IME 上有风险。改为让命令更好敲——前缀匹配。
func TestExpandPrefix(t *testing.T) {
	cases := []struct {
		arg  string
		want string
	}{
		{"p", "plan"},
		{"pl", "plan"},
		{"plan", "plan"},
		{"b", "build"},
		{"d", "default"},
		{"y", "yolo"},
		{"g", "goal"},
		{"l", "loop"},
		{"", ""},         // 空参数原样返回
		{"zz", "zz"},     // 无匹配原样返回（交给合法性检查报错）
		{"PLAN", "PLAN"}, // 大小写不匹配（调用方已 ToLower）
	}
	for _, c := range cases {
		if got := expandPrefix(c.arg, modeAllChoices); got != c.want {
			t.Errorf("expandPrefix(%q) = %q，期望 %q", c.arg, got, c.want)
		}
	}
}

// 多义前缀不猜。
func TestExpandPrefixAmbiguous(t *testing.T) {
	choices := []string{"plan", "planx"}
	if got := expandPrefix("p", choices); got != "p" {
		t.Errorf("多义前缀应原样返回，实得 %q", got)
	}
	if got := expandPrefix("planx", choices); got != "planx" {
		t.Errorf("完整匹配应直接返回，实得 %q", got)
	}
}

// 端到端：/mode p 真的能切到 plan。
func TestREPLModePrefix(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"p", "plan"},
		{"y", "yolo"},
		{"g", "goal"},
		{"l", "loop"},
		{"d", "default"},
	} {
		fs := &fakeSession{mode: "default", boundary: "workspace"}
		input := "/mode " + c.in + "\n"
		if c.want == "goal" {
			input += "完成标准\n" // goal 会追问判据
		}
		input += "/quit\n"
		r, _ := newTestREPL(fs, input)
		r.Loop(context.Background())
		if fs.mode != c.want {
			t.Errorf("/mode %s 后模式应为 %s，实得 %s", c.in, c.want, fs.mode)
		}
	}
}

// /perm g 展开成 global。
func TestREPLPermPrefix(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/perm g\n/quit\n")
	r.Loop(context.Background())
	if fs.boundary != "global" {
		t.Errorf("/perm g 应设为 global，实得 %s", fs.boundary)
	}
	if !strings.Contains(stripANSI(out.String()), "global") {
		t.Errorf("应回显 global，实际:\n%s", stripANSI(out.String()))
	}
}
