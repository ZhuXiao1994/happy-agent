package main

import (
	"context"
	"encoding/json"

	"happy-agent/internal/core"
	"happy-agent/internal/tools"
)

// subagentTool 把 core.SubagentTool 适配成 tools.Tool（docs/04 §4）。
type subagentTool struct {
	cfg core.SubagentConfig
}

func (t *subagentTool) Name() string            { return "Task" }
func (t *subagentTool) Parallel() bool          { return false }
func (t *subagentTool) Describe() string        { return (&core.SubagentTool{Cfg: t.cfg}).Describe() }
func (t *subagentTool) Schema() json.RawMessage { return (&core.SubagentTool{Cfg: t.cfg}).Schema() }

func (t *subagentTool) Exec(ctx context.Context, args json.RawMessage) tools.Result {
	res := (&core.SubagentTool{Cfg: t.cfg}).Exec(ctx, args)
	return tools.Result{Content: res.Content, IsError: res.IsError}
}
