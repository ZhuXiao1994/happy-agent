package tools

import (
	"runtime"
	"testing"
)

// 里程碑：GBK 输出现在应被真实解码为 UTF-8 中文，而不是只打警告。
// GBK 编码的"中文" = D6 D0 CE C4。仅 Windows 上 MultiByteToWideChar 可用。
func TestS13_GBKDecoded(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("GBK 解码依赖 Windows MultiByteToWideChar")
	}
	gbk := string([]byte{0xD6, 0xD0, 0xCE, 0xC4}) // "中文"
	out := normalizeOutput(gbk)
	if out != "中文" {
		t.Fatalf("GBK 输出应被解码为「中文」，实得 %q", out)
	}
}

// 无法解码的字节（如孤立的 0xFF）应回退到警告，而不是交出乱码。
func TestS13_UndecodableFlagged(t *testing.T) {
	// 0xFF 0xFE 在 GBK/GB18030 中都不是合法双字节序列。
	bad := string([]byte{0xFF, 0xFE, 0xFD})
	out := normalizeOutput(bad)
	if !containsStr(out, "无法自动转码") && !containsStr(out, "不是合法的 UTF-8") {
		t.Fatalf("无法解码的字节应被标注，实得 %q", out)
	}
}

// 正常 UTF-8 不应被改动。
func TestS13_UTF8Unaffected(t *testing.T) {
	out := normalizeOutput("中文内容 ok")
	if out != "中文内容 ok" {
		t.Fatalf("正常 UTF-8 不应被改动，实得 %q", out)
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
