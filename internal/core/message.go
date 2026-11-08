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

// Message 是会话历史中的一条消息。
type Message struct {
	Role       Role
	Text       string
	ToolCalls  []ToolCall
	ToolResult *ToolResult
	Meta       Meta
}

func (m Message) isZero() bool {
	return m.Text == "" && len(m.ToolCalls) == 0 && m.ToolResult == nil
}

// ToolSpec 是发给模型的工具声明。
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
