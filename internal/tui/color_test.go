package tui

import (
	"testing"

	"happy-agent/internal/tui/style"
)

// withANSI 临时把 ANSI 探测替换成固定值，返回还原函数。
func withANSI(v bool) func() {
	old := ansiCapable
	ansiCapable = func() bool { return v }
	return func() { ansiCapable = old }
}

// NO_COLOR / TERM=dumb 必须禁用颜色（no-color.org 标准）。
func TestColorEnabledRespectsEnv(t *testing.T) {
	defer withANSI(true)() // 假定终端支持 ANSI，只验证环境变量分支

	// 默认（无相关环境变量）→ 启用
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "")
	if !ColorEnabled() {
		t.Error("默认（支持ANSI、无NO_COLOR）应启用颜色")
	}

	// NO_COLOR 设为任意非空值即禁用
	for _, v := range []string{"1", "true", "0", "anything"} {
		t.Setenv("NO_COLOR", v)
		if ColorEnabled() {
			t.Errorf("NO_COLOR=%q 时应禁用颜色", v)
		}
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if ColorEnabled() {
		t.Error("TERM=dumb 时应禁用颜色")
	}

	t.Setenv("TERM", "xterm-256color")
	if !ColorEnabled() {
		t.Error("TERM=xterm-256color 且支持ANSI时应启用颜色")
	}
}

// 终端不支持 ANSI（Windows 传统控制台 / 输出重定向）时必须禁用颜色。
//
// 里程碑 178：这正是乱码缺陷的根因——判定只看 NO_COLOR/TERM，漏了这一条，
// 于是在 conhost 里输出原始 `\x1b[38;5;Nm` 序列，屏幕显示成 `[38;5;240m` 乱码。
func TestColorDisabledWhenNoANSI(t *testing.T) {
	defer withANSI(false)()
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	if ColorEnabled() {
		t.Error("终端不支持 ANSI 时必须禁用颜色，否则会输出原始转义序列导致乱码")
	}
}

// 不支持 ANSI 时，style 必须产出纯文本、绝不带 ESC 序列。
func TestStyleFallsBackToPlainTextWhenNoANSI(t *testing.T) {
	defer withANSI(false)()
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	style.Init(!ColorEnabled()) // 与 REPL.New 一致
	out := style.FG("78", "hi") + style.Bold("x")
	if contains(out, "\x1b") {
		t.Errorf("不支持 ANSI 时不应输出转义序列，实得 %q", out)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
