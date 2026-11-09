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

// 模拟流传输中途断开：已发出部分内容后连接断裂。
// 这是最常见的真实故障（代理超时、WiFi 切换）。
func TestMidStreamDisconnectLosesContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		// 先发一部分内容
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"前半段\"}}]}\n\n")
		if fl != nil {
			fl.Flush()
		}
		// 然后强行断开（不写 [DONE]，直接返回）
		// httptest 会在 handler 返回后关闭连接，
		// 客户端看到的是 unexpected EOF
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	ch, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Fatalf("连接阶段不应失败: %v", err)
	}

	var text string
	var streamErr error
	for d := range ch {
		if d.Err != nil {
			streamErr = d.Err
		}
		text += d.Text
	}
	t.Logf("已收到内容=%q", text)
	t.Logf("流错误=%v", streamErr)

	// 记录当前行为：内容是否保留？是否报错？
	if streamErr != nil {
		t.Logf("结论：中途断开会报错，但已收到的 %q 保留在 delta 中", text)
	} else if text == "" {
		t.Fatalf("既无内容也无错误，异常")
	} else {
		t.Logf("结论：中途断开会静默结束（无错误），内容 %q", text)
	}
}

// 完全没有内容就断开（连第一个事件都没收到）。
func TestImmediateDisconnect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// 立即返回，什么都不发
	}))
	defer srv.Close()

	c := New(srv.URL, "", "m")
	ch, err := c.Stream(context.Background(), llm.Request{Model: "m",
		Messages: []core.Message{{Role: core.RoleUser, Text: "hi"}}})
	if err != nil {
		t.Logf("连接阶段即失败（可由 doWithRetry 处理）: %v", err)
		return
	}
	var text string
	var gotErr error
	for d := range ch {
		if d.Err != nil {
			gotErr = d.Err
		}
		text += d.Text
	}
	t.Logf("内容=%q 错误=%v", text, gotErr)
	if text == "" && gotErr == nil {
		// 里程碑 108：这里原来只 t.Log，测试照样通过。
		// 但"空响应且无错误"会让上层不知道出了什么事——
		// 里程碑 87 就是因为这个形态，12 次采样里 10 次被当成"任务完成"。
		// 现在 core 层有 empty-response 兜底，但 OpenAI 客户端这里
		// 仍然应该把"连接立刻断开"反映成错误，而不是安静的 close。
		t.Errorf("空响应且无错误：连接立刻断开时应至少给出一个 Err，" +
			"否则上层只能靠空文本猜发生了什么")
	}
}

var _ = strings.Contains
