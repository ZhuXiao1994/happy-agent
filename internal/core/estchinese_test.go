package core

import (
	"strings"
	"testing"
)

func TestEstimateTextChinese(t *testing.T) {
	cases := []struct {
		name string
		s    string
		min  int
		max  int
	}{
		{"纯 ASCII 100 字符", strings.Repeat("a", 100), 20, 30},
		{"纯中文 100 字", strings.Repeat("中", 100), 50, 150},
		{"中英混合", strings.Repeat("中a", 50), 30, 120},
		{"空字符串", "", 0, 0},
	}
	for _, c := range cases {
		got := estimateText(c.s)
		if got < c.min || got > c.max {
			t.Errorf("%s: 估算 %d，期望 %d–%d", c.name, got, c.min, c.max)
		} else {
			t.Logf("✓ %-18s %d", c.name, got)
		}
	}
}
