package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/llm"
)

// TestStreamSendsMultimodalContent 用 httptest mock SSE 服务器做端到端验证：
// 真实 openai.Client 发出含图片的请求，服务器收到的 messages 里 user 的 content
// 必须是数组、且含 image_url 段（data URL）。这是 T7 全链路的关键断言——
// 保证"core.Message.Images → wire → HTTP body"整条路径真的把图发出去了。
func TestStreamSendsMultimodalContent(t *testing.T) {
	var gotContent json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req wireRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		// 取 user 消息的 content（原始 JSON）
		for _, m := range req.Messages {
			if m.Role == "user" {
				b, _ := json.Marshal(m.Content)
				gotContent = b
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key", "test-model")
	stream, err := c.Stream(context.Background(), llm.Request{
		Model: "test-model",
		Messages: []core.Message{{
			Role:   core.RoleUser,
			Text:   "看图",
			Images: []core.ImagePart{{MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}},
		}},
	})
	if err != nil {
		t.Fatalf("Stream err: %v", err)
	}
	// 消费完流，确保请求已发出。
	for range stream {
	}

	if gotContent == nil {
		t.Fatal("服务器未收到 user 消息")
	}
	// content 必须是数组。
	var parts []map[string]any
	if err := json.Unmarshal(gotContent, &parts); err != nil {
		t.Fatalf("content 应为数组，实际: %s", string(gotContent))
	}
	hasImage := false
	for _, p := range parts {
		if p["type"] == "image_url" {
			hasImage = true
		}
	}
	if !hasImage {
		t.Fatalf("content 数组里缺少 image_url 段: %s", string(gotContent))
	}
}
