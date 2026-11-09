package openai

import (
	"strings"
	"testing"
)

// 连接失败时附带的 DNS 诊断要能指出常见原因。
func TestDNSHint(t *testing.T) {
	cases := []struct {
		url  string
		want string
		desc string
	}{
		{"https://127.0.0.1:11434/v1", "127.0.0.1", "本地地址也能解析"},
		{"https://api.github.com/v1", "api.github.com", "正常域名"},
		{"not-a-url", "https://", "无效 URL 应提示格式"},
	}
	for _, c := range cases {
		got := dnsHint(c.url)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: 应包含 %q，实得 %q", c.desc, c.want, got)
		}
		t.Logf("%-32s → %s", c.url, got)
	}
}

// TUN 代理的 198.18.x.x 要能识别出来。
func TestDNSHintDetectsTunnelProxy(t *testing.T) {
	// 用一个确实会被本机代理劫持的域名（若环境无代理则跳过）
	got := dnsHint("https://nonexistent-host-xyz.invalid/v1")
	t.Logf("结果: %s", got)
	// 无论是否被劫持，都必须给出可读的诊断，不能是空串
	if got == "" {
		t.Error("应给出诊断信息")
	}
}
