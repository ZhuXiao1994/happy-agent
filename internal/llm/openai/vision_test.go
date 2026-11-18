package openai

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"happy-agent/internal/core"
)

// TestUserContentNoImages 无图片时返回纯字符串（对旧行为零影响）。
func TestUserContentNoImages(t *testing.T) {
	c := userContent(core.Message{Role: core.RoleUser, Text: "你好"})
	s, ok := c.(string)
	if !ok || s != "你好" {
		t.Fatalf("无图片应返回纯字符串，实得 %T %v", c, c)
	}
}

// TestUserContentWithImage 有图片时返回 content 数组，含 text 段与 image_url 段（data URL）。
func TestUserContentWithImage(t *testing.T) {
	img := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}
	c := userContent(core.Message{
		Role:   core.RoleUser,
		Text:   "看图",
		Images: []core.ImagePart{{MediaType: "image/png", Data: img}},
	})
	parts, ok := c.([]wireContentPart)
	if !ok {
		t.Fatalf("有图片应返回 []wireContentPart，实得 %T", c)
	}
	if len(parts) != 2 {
		t.Fatalf("应有 2 段（text + image），实得 %d", len(parts))
	}
	if parts[0].Type != "text" || parts[0].Text != "看图" {
		t.Fatalf("第一段应为文本，实得 %+v", parts[0])
	}
	if parts[1].Type != "image_url" || parts[1].ImageURL == nil {
		t.Fatalf("第二段应为 image_url，实得 %+v", parts[1])
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)
	if parts[1].ImageURL.URL != want {
		t.Fatalf("data URL 不正确:\n got %s\nwant %s", parts[1].ImageURL.URL, want)
	}
}

// TestWireMessageSerializesMultimodal 验证序列化后的 JSON 结构是 OpenAI 多模态标准形态。
func TestWireMessageSerializesMultimodal(t *testing.T) {
	img := []byte{0xFF, 0xD8, 0xFF}
	msgs := toWireMessages("sys", []core.Message{{
		Role:   core.RoleUser,
		Text:   "这是什么",
		Images: []core.ImagePart{{MediaType: "image/jpeg", Data: img}},
	}})
	// msgs[0]=system, msgs[1]=user
	if len(msgs) != 2 {
		t.Fatalf("应有 system+user 两条，实得 %d", len(msgs))
	}
	b, err := json.Marshal(msgs[1])
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	// content 必须是数组，含 image_url 与 data:image/jpeg;base64。
	if !strings.Contains(js, `"content":[`) {
		t.Fatalf("多模态消息的 content 应为数组，实际: %s", js)
	}
	if !strings.Contains(js, `"type":"image_url"`) {
		t.Fatalf("缺少 image_url 段: %s", js)
	}
	if !strings.Contains(js, "data:image/jpeg;base64,") {
		t.Fatalf("缺少 data URL: %s", js)
	}
}

// TestWireMessagePlainStringContent 纯文本消息序列化后 content 仍是字符串（不被包成数组）。
func TestWireMessagePlainStringContent(t *testing.T) {
	msgs := toWireMessages("", []core.Message{{Role: core.RoleUser, Text: "hi"}})
	b, _ := json.Marshal(msgs[0])
	js := string(b)
	if !strings.Contains(js, `"content":"hi"`) {
		t.Fatalf("纯文本 content 应为字符串，实际: %s", js)
	}
	if strings.Contains(js, `"content":[`) {
		t.Fatalf("纯文本不应是数组: %s", js)
	}
}

// TestBodyHintImageUnsupported 验证模型不支持图片时的降级提示命中。
func TestBodyHintImageUnsupported(t *testing.T) {
	h := bodyHint(`{"error":{"message":"this model does not support image input"}}`)
	if !strings.Contains(h, "不支持图片") {
		t.Fatalf("应识别为图片不支持，实得: %q", h)
	}
}
