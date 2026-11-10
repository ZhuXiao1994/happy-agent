package openai

import "testing"

func TestRedactSecrets(t *testing.T) {
	cases := []struct{ in, mustNotContain string }{
		{`Your api key: sk-abcdefghijklmnop12345 is invalid`, "abcdefghijklmnop12345"},
		{`{"error":"api_key=sk-1234567890abcdefXYZ"}`, "1234567890abcdefXYZ"},
		{`Authorization: Bearer abcdefghijklmnopqrstuvwxyz123456`, "abcdefghijklmnopqrstuvwxyz123456"},
	}
	for _, c := range cases {
		got := redactSecrets(c.in)
		t.Logf("%q → %q", c.in, got)
		if contains(got, c.mustNotContain) {
			t.Errorf("未脱敏：%q 里仍含 %q", got, c.mustNotContain)
		}
	}
	// 正常文本不该被误伤
	for _, s := range []string{
		`model gpt-4o is not available`,
		`rate limit exceeded, retry after 30s`,
		`context_length_exceeded`,
	} {
		if got := redactSecrets(s); got != s {
			t.Errorf("正常文本被误改：%q → %q", s, got)
		}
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
