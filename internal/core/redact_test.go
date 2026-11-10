package core

import (
	"strings"
	"testing"
)

// 密钥必须被打码，正常文本不能误伤。
//
// 里程碑 174：这条规则从 openai 包搬到 core，
// 因为崩溃日志那条路（里程碑 172 没覆盖到）也要用。
func TestRedactSecrets(t *testing.T) {
	leaks := []struct{ in, secret string }{
		{`Your api key: sk-abcdefghijklmnop12345 is invalid`, "abcdefghijklmnop12345"},
		{`{"error":"api_key=sk-1234567890abcdefXYZ"}`, "1234567890abcdefXYZ"},
		{`Authorization: Bearer abcdefghijklmnopqrstuvwxyz123456`, "abcdefghijklmnopqrstuvwxyz123456"},
		{`token: abcdef0123456789ABCDEF`, "abcdef0123456789ABCDEF"},
	}
	for _, c := range leaks {
		got := RedactSecrets(c.in)
		t.Logf("%q → %q", c.in, got)
		if strings.Contains(got, c.secret) {
			t.Errorf("未脱敏：%q 仍含 %q", got, c.secret)
		}
	}

	// 正常文本不该被改
	for _, s := range []string{
		`model gpt-4o is not available`,
		`rate limit exceeded, retry after 30s`,
		`context_length_exceeded`,
		`no such file or directory: /tmp/x`,
	} {
		if got := RedactSecrets(s); got != s {
			t.Errorf("正常文本被误改：%q → %q", s, got)
		}
	}
}
