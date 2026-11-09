package tools

import "testing"

// S13：非 UTF-8（GBK）输出应被标注，而不是当正常内容交给模型。
func TestS13_NonUTF8Flagged(t *testing.T) {
	// GBK 编码的"中文"
	gbk := string([]byte{0xD6, 0xD0, 0xCE, 0xC4})
	out := normalizeOutput(gbk)
	if !containsStr(out, "不是合法的 UTF-8") {
		t.Fatalf("GBK 输出应被标注，实得 %q", out)
	}
}

// 正常 UTF-8 不应被标注。
func TestS13_UTF8Unaffected(t *testing.T) {
	out := normalizeOutput("中文内容 ok")
	if containsStr(out, "不是合法的 UTF-8") {
		t.Fatalf("正常 UTF-8 不应被标注，实得 %q", out)
	}
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
