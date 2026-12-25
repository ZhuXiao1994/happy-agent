package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// TestReviewFixtureTruncatedDone 复现并回归验证 P1-01：
// 收到正常文本增量、finish_reason="length" 与协议层 [DONE] 后，
// 最终 StopReason 必须保持 length，不得被 [DONE] 覆盖为 stop。
func TestReviewFixtureTruncatedDone(t *testing.T) {
	raw := "" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"截断前的\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"一半答案\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n" +
		"data: [DONE]\n\n"

	res := streamFrom(t, raw)
	if res.Text != "截断前的一半答案" {
		t.Fatalf("text=%q，期望保留已收到的文本", res.Text)
	}
	if res.StopReason != llm.StopLength {
		t.Fatalf("P1-01 缺陷：finish_reason=length 后紧跟 [DONE] 时 StopReason=%q，期望 %q",
			res.StopReason, llm.StopLength)
	}

	// 同时验证经 llm.AsModel 适配给 core.Model 后，收到的 Stop 序列也不能把 length 覆写成 stop
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, raw)
	}))
	defer srv.Close()
	m := llm.AsModel(New(srv.URL, "", "m"), "m")
	ch, err := m.Stream(context.Background(), core.ModelRequest{
		Model:    "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lastStop string
	for d := range ch {
		if d.Err != nil {
			t.Fatalf("不应出错: %v", d.Err)
		}
		if d.Stop != "" {
			lastStop = d.Stop
		}
	}
	if lastStop != "length" {
		t.Fatalf("core.Model 适配器最终 Stop=%q，期望 length", lastStop)
	}
}

// TestP101_SSEStopReasonCombinations 覆盖 stop / length / tool_calls / content_filter /
// 未知原因 / 缺失原因 / usage 后置 / 异常断流 / 取消的完整组合。
func TestP101_SSEStopReasonCombinations(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantText string
		wantStop llm.StopReason
		wantIn   int
		wantOut  int
	}{
		{
			name: "stop_then_done",
			raw: "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n",
			wantText: "done",
			wantStop: llm.StopEnd,
		},
		{
			name: "length_then_trailing_usage_then_done",
			raw: "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":120,\"completion_tokens\":45}}\n\n" +
				"data: [DONE]\n\n",
			wantText: "half",
			wantStop: llm.StopLength,
			wantIn:   120,
			wantOut:  45,
		},
		{
			name: "tool_calls_then_done",
			raw: `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"Read","arguments":"{\"path\":\"a.go\"}"}}]}}]}` + "\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
				"data: [DONE]\n\n",
			wantStop: llm.StopToolCalls,
		},
		{
			name: "content_filter_then_done",
			raw: "data: {\"choices\":[{\"delta\":{\"content\":\"part\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n" +
				"data: [DONE]\n\n",
			wantText: "part",
			wantStop: llm.StopContentFilter,
		},
		{
			name: "unknown_finish_reason_then_done_not_coerced_to_stop",
			raw: "data: {\"choices\":[{\"delta\":{\"content\":\"maybe\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"provider_custom_pause\"}]}\n\n" +
				"data: [DONE]\n\n",
			wantText: "maybe",
			wantStop: llm.StopUnknown,
		},
		{
			name: "missing_finish_reason_only_done_not_coerced_to_stop",
			raw: "data: {\"choices\":[{\"delta\":{\"content\":\"unconfirmed\"}}]}\n\n" +
				"data: [DONE]\n\n",
			wantText: "unconfirmed",
			wantStop: llm.StopUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := streamFrom(t, tc.raw)
			if res.Text != tc.wantText {
				t.Fatalf("text=%q want %q", res.Text, tc.wantText)
			}
			if res.StopReason != tc.wantStop {
				t.Fatalf("StopReason=%q want %q", res.StopReason, tc.wantStop)
			}
			if res.Usage.InputTokens != tc.wantIn || res.Usage.OutputTokens != tc.wantOut {
				t.Fatalf("usage=%+v want (%d,%d)", res.Usage, tc.wantIn, tc.wantOut)
			}
		})
	}

	t.Run("midstream_disconnect_without_finish_returns_error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		}))
		defer srv.Close()
		c := New(srv.URL, "", "m")
		ch, err := c.Stream(context.Background(), llm.Request{
			Model: "m", Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var text string
		var gotErr error
		for d := range ch {
			text += d.Text
			if d.Err != nil {
				gotErr = d.Err
			}
		}
		if text != "partial" {
			t.Fatalf("应保留断流前文本，实得 %q", text)
		}
		if gotErr == nil || !strings.Contains(gotErr.Error(), "finish_reason") {
			t.Fatalf("异常断流应返回缺失 finish_reason 错误，实得 %v", gotErr)
		}
	})

	t.Run("canceled_context_returns_canceled_not_success", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		released := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
			if fl != nil {
				fl.Flush()
			}
			<-released
		}))
		defer srv.Close()
		defer close(released)

		c := New(srv.URL, "", "m")
		ch, err := c.Stream(ctx, llm.Request{
			Model: "m", Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var gotErr error
		var gotStop llm.StopReason
		for d := range ch {
			if d.Text == "first" {
				cancel()
			}
			if d.StopReason != llm.StopNone {
				gotStop = d.StopReason
			}
			if d.Err != nil {
				gotErr = d.Err
			}
		}
		if !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("取消时应返回 context.Canceled，实得 err=%v stop=%q", gotErr, gotStop)
		}
		if gotStop == llm.StopEnd {
			t.Fatalf("取消时不应产出 StopEnd")
		}
	})
}
