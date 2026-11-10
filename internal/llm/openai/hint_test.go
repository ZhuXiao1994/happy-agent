package openai

import (
	"strings"
	"testing"
)

// 400 是个筐，必须按响应体给针对性提示。
//
// 里程碑 176：实测请求返回 "You have insufficient credits"，
// 而我们按状态码给的通用提示在说"检查模型名或上下文窗口"——
// 完全不相关，用户会被带偏去检查一个没问题的东西。
func TestBodyHintIdentifiesRealCause(t *testing.T) {
	cases := []struct {
		body string
		want string
	}{
		{`{"error":{"message":"You have insufficient credits to make this request."}}`, "额度不足"},
		{`{"error":{"code":"insufficient_quota"}}`, "额度不足"},
		{`{"error":{"message":"The model does not exist"}}`, "模型不存在"},
		{`{"error":{"code":"context_length_exceeded"}}`, "上下文窗口"},
		{`{"error":{"message":"Incorrect API key provided"}}`, "鉴权失败"},
		{`{"error":{"message":"Rate limit reached"}}`, "限流"},
		{`{"error":{"message":"Invalid parameter: tools[0].type"}}`, "请求参数不合法"},
	}
	for _, c := range cases {
		got := bodyHint(c.body)
		if !strings.Contains(got, c.want) {
			t.Errorf("body %q\n  应给出含 %q 的提示，实得 %q", c.body, c.want, got)
		}
	}
}

// 认不出来时返回空串，让调用方回退到按状态码的通用提示。
func TestBodyHintUnknownReturnsEmpty(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"something novel happened"}}`,
		``,
	} {
		if got := bodyHint(body); got != "" {
			t.Errorf("认不出的 body 应返回空串，实得 %q", got)
		}
	}
}
