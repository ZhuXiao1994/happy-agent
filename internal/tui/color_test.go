package tui

import (
	"os"
	"testing"
)

// NO_COLOR / TERM=dumb 必须禁用颜色（no-color.org 标准）。
func TestColorEnabledRespectsEnv(t *testing.T) {
	// 默认（无相关环境变量）
	os.Unsetenv("NO_COLOR")
	os.Unsetenv("TERM")
	if !ColorEnabled() {
		t.Error("默认应启用颜色")
	}

	// NO_COLOR 设为任意非空值即禁用
	for _, v := range []string{"1", "true", "0", "anything"} {
		t.Setenv("NO_COLOR", v)
		if ColorEnabled() {
			t.Errorf("NO_COLOR=%q 时应禁用颜色", v)
		}
	}

	os.Unsetenv("NO_COLOR")
	t.Setenv("TERM", "dumb")
	if ColorEnabled() {
		t.Error("TERM=dumb 时应禁用颜色")
	}

	os.Unsetenv("TERM")
	t.Setenv("TERM", "xterm-256color")
	if !ColorEnabled() {
		t.Error("TERM=xterm-256color 时应启用颜色")
	}
}
