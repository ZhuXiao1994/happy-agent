package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"happy-agent/internal/tools"
)

// Bridge 把 MCP 工具包装成 tools.Tool（docs/09 §4）。
type Bridge struct {
	client  *Client
	prefix  string
	descMax int
}

// NewBridge 创建桥接器。prefix 为工具名前缀（默认 server 名）。
func NewBridge(c *Client, prefix string, descMax int) *Bridge {
	if prefix == "" {
		prefix = c.Name()
	}
	if descMax <= 0 {
		descMax = 400
	}
	return &Bridge{client: c, prefix: prefix, descMax: descMax}
}

// Tools 返回全部包装后的工具。
func (b *Bridge) Tools() []tools.Tool {
	var out []tools.Tool
	for _, t := range b.client.Tools() {
		out = append(out, &bridgedTool{
			bridge: b,
			orig:   t,
			name:   qualify(b.prefix, t.Name),
		})
	}
	return out
}

// qualify 生成 <prefix>__<name> 形式的工具名（docs/09 §4）。
func qualify(prefix, name string) string {
	p := sanitize(prefix)
	n := sanitize(name)
	if p == "" {
		return n
	}
	return p + "__" + n
}

// sanitize 把工具名规范为模型友好的标识符。
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		case r == '-', r == '.', r == ' ':
			b.WriteRune('_')
		}
	}
	return b.String()
}

type bridgedTool struct {
	bridge *Bridge
	orig   Tool
	name   string
}

func (t *bridgedTool) Name() string { return t.name }

func (t *bridgedTool) Parallel() bool {
	// MCP 工具默认串行：未知副作用，不能并发（docs/09 §7）
	return false
}

func (t *bridgedTool) Describe() string {
	d := strings.TrimSpace(t.orig.Description)
	if d == "" {
		d = "MCP tool from " + t.bridge.client.Name()
	}
	// 描述长度控制（docs/09 §5）
	if len(d) > t.bridge.descMax {
		d = truncateUTF8(d, t.bridge.descMax) + "…"
	}
	return fmt.Sprintf("[MCP:%s] %s", t.bridge.client.Name(), d)
}

func (t *bridgedTool) Schema() json.RawMessage {
	if len(t.orig.InputSchema) == 0 {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return t.orig.InputSchema
}

func (t *bridgedTool) Exec(ctx context.Context, args json.RawMessage) tools.Result {
	text, err := t.bridge.client.Call(ctx, t.orig.Name, args)
	if err != nil {
		return tools.Result{IsError: true, Content: fmt.Sprintf("MCP 工具 %s 失败: %v", t.orig.Name, err)}
	}
	return tools.Result{Content: text}
}

func truncateUTF8(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
