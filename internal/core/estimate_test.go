package core

import "testing"

// 验证 estimateText 的语义在优化后保持不变。
func TestEstimateTextSemantics(t *testing.T) {
	cases := []struct {
		in   string
		want int
		desc string
	}{
		{"", 0, "空串"},
		{"abcd", 1, "4 个 ASCII = 1 token"},
		{"abcdefgh", 2, "8 个 ASCII = 2 token"},
		{"abcd中文", 4, "4 ASCII(1) + 2 CJK(3) = 4"},
		{"中文", 3, "2 CJK = 3 token"},
		{"中", 1, "1 CJK ≈ 1.5 → 1"},
	}
	for _, c := range cases {
		if got := estimateText(c.in); got != c.want {
			t.Errorf("%s: estimateText(%q) = %d, want %d", c.desc, c.in, got, c.want)
		}
	}
}

// 纯 ASCII 大文本应走快速路径且结果正确。
func TestEstimateTextLargeASCII(t *testing.T) {
	s := ""
	for i := 0; i < 4000; i++ {
		s += "x"
	}
	if got := estimateText(s); got != 1000 {
		t.Fatalf("4000 个 ASCII 应估为 1000 token，实得 %d", got)
	}
}
