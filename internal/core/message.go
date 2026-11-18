// Package core 是系统的编排层：消息模型、主循环、上下文管理。
// 约束：本包不得 import internal/tui、internal/cmd、internal/config（docs/01 §4.5）。
package core

import (
	"encoding/json"
	"time"
)

// Role 是消息角色。
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Origin 标记消息来源，用于区分真人输入与 harness 注入（docs/11 §4.3）。
type Origin struct {
	Kind string // "user" | "pojia" | "system" | "subagent" | "goal"
	Form string // "refusal-recover" | "continue" | "plan" | "objective" | ...
}

// Meta 是随消息携带的元数据，不发给模型（除显式说明外）。
type Meta struct {
	Timestamp    time.Time
	Model        string
	InputTokens  int
	OutputTokens int
	Duration     time.Duration
	CacheHit     bool
	Synthetic    bool // true = 由 harness 生成（注入、摘要）
	Dropped      bool // true = 已被上下文压缩裁剪
	Origin       Origin
}

// ToolCall 是 assistant 发起的一次工具调用。
type ToolCall struct {
	ID   string
	Name string
	Args json.RawMessage
}

// ToolResult 是工具执行结果，回填给模型。
type ToolResult struct {
	CallID  string
	Content string
	IsError bool
}

// ImagePart 是一条消息里携带的一张图片（多模态输入，docs/TODO-NEW T7）。
//
// 只存"已解码的原始字节 + MIME"，不存 base64——base64 在发请求时由 llm 层编码。
// 这样 core 保持对协议格式无感知（core 不 import llm）。
//
// 与 Text 的关系：一条 user 消息可以同时有 Text 和 Images。发请求时，
// 若 Images 非空，llm 层会把 content 组装成 [text 段, image_url 段...] 数组；
// 否则保持纯字符串 content（对不支持多模态的旧行为零影响）。
type ImagePart struct {
	// MediaType 是 MIME，如 "image/png"、"image/jpeg"。
	MediaType string
	// Data 是图片原始字节（已读入内存）。
	Data []byte
}

// Message 是会话历史中的一条消息。
type Message struct {
	Role       Role
	Text       string
	Images     []ImagePart // 多模态输入（图片）；为空表示纯文本消息
	ToolCalls  []ToolCall
	ToolResult *ToolResult
	Meta       Meta
}

func (m Message) isZero() bool {
	return m.Text == "" && len(m.Images) == 0 && len(m.ToolCalls) == 0 && m.ToolResult == nil
}

// ToolSpec 是发给模型的工具声明。
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
