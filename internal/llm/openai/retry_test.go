package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// 连接阶段的 5xx 应重试。
func TestRetryOn500(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "boom")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	ch, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatalf("5xx 应被重试，实际失败: %v", err)
	}
	var text string
	for d := range ch {
		if d.Err != nil {
			t.Fatalf("不应有错误: %v", d.Err)
		}
		text += d.Text
	}
	if text != "ok" {
		t.Fatalf("text=%q", text)
	}
	if got := atomic.LoadInt32(&n); got != 3 {
		t.Fatalf("应请求 3 次，实得 %d", got)
	}
}

// 429 也应重试。
func TestRetryOn429(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	ch, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatalf("429 应被重试: %v", err)
	}
	for range ch {
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Fatalf("应请求 2 次，实得 %d", got)
	}
}

// 4xx（非 429）不应重试——重试也没用，还会拖慢报错。
func TestNoRetryOn400(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "bad request")
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	_, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err == nil {
		t.Fatal("400 应返回错误")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Fatalf("错误应含状态码: %v", err)
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("400 不应重试，实际请求 %d 次", got)
	}
}

// 连续失败后应放弃并给出清晰错误。
func TestRetryGivesUpAfterMaxAttempts(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	_, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err == nil {
		t.Fatal("应最终失败")
	}
	if got := atomic.LoadInt32(&n); got != 3 {
		t.Fatalf("应尝试 3 次，实得 %d", got)
	}
	t.Logf("最终错误: %v", err)
}

// ctx 取消时不应继续重试。
func TestRetryStopsOnContextCancel(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立即取消

	c := New(srv.URL, "", "m")
	_, err := c.Stream(ctx, llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err == nil {
		t.Fatal("取消后应返回错误")
	}
	if got := atomic.LoadInt32(&n); got > 1 {
		t.Fatalf("取消后不应重试，实际请求 %d 次", got)
	}
}
