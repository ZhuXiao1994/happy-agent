package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// sseServer 回放一段固定的 SSE 流。
func sseServer(t *testing.T, frames []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, f := range frames {
			fmt.Fprintf(w, "data: %s\n\n", f)
			if fl != nil {
				fl.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

func collect(t *testing.T, srv *httptest.Server) llm.ChatResult {
	t.Helper()
	c := New(srv.URL, "", "test")
	stream, err := c.Stream(context.Background(), llm.Request{
		Model:    "test",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return llm.Collect(stream)
}

func TestTextStream(t *testing.T) {
	srv := sseServer(t, []string{
		`{"choices":[{"delta":{"content":"你"}}]}`,
		`{"choices":[{"delta":{"content":"好"}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"usage":{"prompt_tokens":10,"completion_tokens":2}}`,
	})
	defer srv.Close()
	res := collect(t, srv)
	if res.Text != "你好" {
		t.Fatalf("text=%q", res.Text)
	}
	if res.StopReason != llm.StopEnd {
		t.Fatalf("stop=%s", res.StopReason)
	}
	if res.Usage.InputTokens != 10 || res.Usage.OutputTokens != 2 {
		t.Fatalf("usage=%+v", res.Usage)
	}
}

func TestToolCallSplitAcrossChunks(t *testing.T) {
	// 名字和参数分块到达，index 相同
	srv := sseServer(t, []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Re","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"ad","arguments":"{\"path\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
	})
	defer srv.Close()
	res := collect(t, srv)
	if len(res.ToolCalls) != 1 {
		t.Fatalf("toolcalls=%d", len(res.ToolCalls))
	}
	tc := res.ToolCalls[0]
	if tc.Name != "Read" {
		t.Fatalf("name=%q (应拼接成分块名字)", tc.Name)
	}
	if string(tc.Args) != `{"path":"a.go"}` {
		t.Fatalf("args=%q", string(tc.Args))
	}
	if res.StopReason != llm.StopToolCalls {
		t.Fatalf("stop=%s", res.StopReason)
	}
}

func TestErrorFrame(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"bad key\",\"type\":\"auth\"}}\n\n")
	}))
	defer srv.Close()
	c := New(srv.URL, "", "test")
	stream, err := c.Stream(context.Background(), llm.Request{Model: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var gotErr bool
	for d := range stream {
		if d.Err != nil {
			gotErr = true
		}
	}
	if !gotErr {
		t.Fatal("应把 error frame 转为 Delta.Err")
	}
}

func TestHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"unauthorized"}}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "", "test")
	_, err := c.Stream(context.Background(), llm.Request{Model: "x"})
	if err == nil {
		t.Fatal("401 应返回错误")
	}
}

func TestContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for i := 0; i < 100; i++ {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := New(srv.URL, "", "test")
	stream, err := c.Stream(ctx, llm.Request{Model: "x"})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for range stream {
		n++
		if n == 3 {
			cancel()
		}
	}
	if ctx.Err() == nil {
		t.Fatal("ctx 应已取消")
	}
}

func TestFriendlyConnErrLocal(t *testing.T) {
	err := friendlyConnErr("http://127.0.0.1:11434/v1", errors.New("connection refused"))
	msg := err.Error()
	for _, want := range []string{"本地模型端点", "ollama serve", "排查"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("本地端点错误应含 %q: %s", want, msg)
		}
	}
}

func TestFriendlyConnErrRemote(t *testing.T) {
	err := friendlyConnErr("https://api.example.com/v1", errors.New("timeout"))
	msg := err.Error()
	if strings.Contains(msg, "ollama") {
		t.Fatalf("远程端点不应提 ollama: %s", msg)
	}
	if !strings.Contains(msg, "dump-config") {
		t.Fatalf("应提示查看配置: %s", msg)
	}
}

// 里程碑 191：/think 设置的思考深度必须真的进请求体。
// 标准模型用 reasoning_effort；deepseek 额外带 thinking 开关。
func TestReasoningEffortInRequest(t *testing.T) {
	cases := []struct {
		name     string
		model    string
		effort   string
		wantRE   string // reasoning_effort 期望值（空=不应出现）
		wantType string // thinking.type 期望值（空=不应出现）
	}{
		{"off_standard", "gpt-4o", "off", "", ""},
		{"high_standard", "gpt-4o", "high", "high", ""},
		{"off_deepseek", "deepseek-v4", "off", "", "disabled"},
		{"high_deepseek", "deepseek-v4", "high", "high", "enabled"},
		{"empty_no_effect", "gpt-4o", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b := make([]byte, r.ContentLength)
				r.Body.Read(b)
				body = string(b)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer srv.Close()
			c := New(srv.URL, "", tc.model)
			stream, err := c.Stream(context.Background(), llm.Request{
				Model:           tc.model,
				ReasoningEffort: tc.effort,
				Messages:        []core.Message{{Role: core.RoleUser, Text: "hi"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			for range stream {
			}
			if tc.wantRE == "" {
				if strings.Contains(body, "reasoning_effort") {
					t.Errorf("不应有 reasoning_effort，body=%s", body)
				}
			} else if !strings.Contains(body, `"reasoning_effort":"`+tc.wantRE+`"`) {
				t.Errorf("应有 reasoning_effort=%s，body=%s", tc.wantRE, body)
			}
			if tc.wantType == "" {
				if strings.Contains(body, "thinking") {
					t.Errorf("不应有 thinking，body=%s", body)
				}
			} else if !strings.Contains(body, `"thinking":{"type":"`+tc.wantType+`"}`) {
				t.Errorf("应有 thinking.type=%s，body=%s", tc.wantType, body)
			}
		})
	}
}

// max 档位：标准模型透传 reasoning_effort=max；deepseek 发 enabled。
func TestReasoningMaxLevel(t *testing.T) {
	cases := []struct{ model, wantRE, wantType string }{
		{"gpt-4o", "max", ""},
		{"deepseek-v4", "max", "enabled"},
	}
	for _, tc := range cases {
		var body string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b := make([]byte, r.ContentLength)
			r.Body.Read(b)
			body = string(b)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		c := New(srv.URL, "", tc.model)
		stream, _ := c.Stream(context.Background(), llm.Request{
			Model: tc.model, ReasoningEffort: "max",
			Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
		})
		for range stream {
		}
		srv.Close()
		if !strings.Contains(body, `"reasoning_effort":"`+tc.wantRE+`"`) {
			t.Errorf("%s 应有 reasoning_effort=max，body=%s", tc.model, body)
		}
		if tc.wantType != "" && !strings.Contains(body, `"thinking":{"type":"`+tc.wantType+`"}`) {
			t.Errorf("%s 应有 thinking.type=%s，body=%s", tc.model, tc.wantType, body)
		}
	}
}
