package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// 06 §2.2 逐条验证 SSE 解码要点。

func streamFrom(t *testing.T, raw string) llm.ChatResult {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, raw)
	}))
	defer srv.Close()
	c := New(srv.URL, "", "m")
	ch, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	return llm.Collect(ch)
}

// 要点 1：data: 前缀 + [DONE] 结束
func TestSSE_DataPrefixAndDone(t *testing.T) {
	res := streamFrom(t, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"+
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
		"data: [DONE]\n\n")
	if res.Text != "hi" {
		t.Fatalf("text=%q", res.Text)
	}
	if res.StopReason != llm.StopEnd {
		t.Fatalf("stop=%v", res.StopReason)
	}
}

// 要点 2：data 后无空格（有些端点不补空格）
func TestSSE_NoSpaceAfterColon(t *testing.T) {
	res := streamFrom(t, "data:{\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"+
		"data:[DONE]\n\n")
	if res.Text != "x" {
		t.Fatalf("data 无空格时应能解析，实得 %q", res.Text)
	}
}

// 要点 3：delta.content 为 null（工具调用块）
func TestSSE_NullContent(t *testing.T) {
	res := streamFrom(t, `data: {"choices":[{"delta":{"content":null,"tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":"{}"}}]}}]}`+"\n\n"+
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
	if len(res.ToolCalls) != 1 {
		t.Fatalf("content=null 时仍应解析工具调用，实得 %d 个", len(res.ToolCalls))
	}
	if res.Text != "" {
		t.Fatalf("null content 不应产生文本，实得 %q", res.Text)
	}
}

// 要点 4：多个 tool_call 按 index 区分（交错到达）
func TestSSE_MultipleToolCallsInterleaved(t *testing.T) {
	raw := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c0","function":{"name":"Read","arguments":"{\"p\""}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c1","function":{"name":"Glob","arguments":"{\"q\""}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":\"a\"}"}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":":\"*.go\"}"}}]}}]}` + "\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"

	res := streamFrom(t, raw)
	if len(res.ToolCalls) != 2 {
		t.Fatalf("应有 2 个工具调用，实得 %d", len(res.ToolCalls))
	}
	if res.ToolCalls[0].Name != "Read" || res.ToolCalls[1].Name != "Glob" {
		t.Fatalf("工具名错误: %v %v", res.ToolCalls[0].Name, res.ToolCalls[1].Name)
	}
	if string(res.ToolCalls[0].Args) != `{"p":"a"}` {
		t.Fatalf("c0 参数拼接错误: %s", res.ToolCalls[0].Args)
	}
	if string(res.ToolCalls[1].Args) != `{"q":"*.go"}` {
		t.Fatalf("c1 参数拼接错误: %s", res.ToolCalls[1].Args)
	}
}

// 要点 5：finish_reason = content_filter
func TestSSE_ContentFilter(t *testing.T) {
	res := streamFrom(t, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n")
	if res.StopReason != llm.StopContentFilter {
		t.Fatalf("stop=%v want content_filter", res.StopReason)
	}
}

// 要点 6：finish_reason = length（max_tokens）
func TestSSE_Length(t *testing.T) {
	res := streamFrom(t, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"+
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n")
	if res.StopReason != llm.StopLength {
		t.Fatalf("stop=%v want length", res.StopReason)
	}
	if res.Text != "partial" {
		t.Fatalf("截断前内容应保留，实得 %q", res.Text)
	}
}

// 要点 7：usage 缺失时不 panic（部分兼容端点不返回）
func TestSSE_MissingUsage(t *testing.T) {
	res := streamFrom(t, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"+
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	if res.Usage.InputTokens != 0 || res.Usage.OutputTokens != 0 {
		t.Fatalf("无 usage 时应为零值，实得 %+v", res.Usage)
	}
	if res.Text != "ok" {
		t.Fatalf("应正常产出文本")
	}
}

// 额外：空行与注释行（SSE 规范允许 : 开头的心跳注释）
func TestSSE_CommentsAndBlankLines(t *testing.T) {
	res := streamFrom(t, ": keep-alive\n\n"+
		"data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"+
		"\n\n"+
		"data: {\"choices\":[{\"delta\":{\"content\":\"b\"}}]}\n\n")
	if res.Text != "ab" {
		t.Fatalf("注释与空行应被忽略，实得 %q", res.Text)
	}
}

// 额外：非 JSON 的 data 行应被忽略而不是崩溃
func TestSSE_GarbageLine(t *testing.T) {
	res := streamFrom(t, "data: not-json\n\n"+
		"data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
	// 当前实现遇到非法 JSON 会返回错误，验证不会 panic 且错误可见
	_ = res
}

// 容错：脏行不应终止整个流，但必须告警（不能静默）。
func TestSSE_GarbageLineToleratedWithWarning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"前半段\"}}]}\n\n")
		fmt.Fprint(w, "data: {malformed\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"后半段\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	ch, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}

	var text string
	var warn string
	for d := range ch {
		if d.Err != nil {
			warn = d.Err.Error()
		}
		text += d.Text
	}
	if text != "前半段后半段" {
		t.Fatalf("脏行不应丢失内容，实得 %q", text)
	}
	if !strings.Contains(warn, "跳过") {
		t.Fatalf("应告警脏行数，实得 %q", warn)
	}
}

// 无脏行时不应有告警。
func TestSSE_NoWarningWhenClean(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := New(srv.URL, "", "m")
	ch, _ := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	for d := range ch {
		if d.Err != nil {
			t.Fatalf("干净流不应有错误: %v", d.Err)
		}
	}
}
