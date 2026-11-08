// Package tools 实现 agent 的工具集（docs/03）。
package tools

import (
	"context"
	"encoding/json"
	"sort"
)

// Tool 是一个可被模型调用的工具。
type Tool interface {
	Name() string
	Schema() json.RawMessage
	Describe() string
	// Parallel 表示同一批调用中可并发执行（只读工具为 true）。
	Parallel() bool
	Exec(ctx context.Context, args json.RawMessage) Result
}

// Result 是工具执行的统一返回。错误不走 error，而是 IsError + Content，
// 让模型有机会自我纠正（docs/03 §5）。
type Result struct {
	Content string
	IsError bool
}

// Registry 是工具注册表。
type Registry struct {
	tools map[string]Tool
	order []string
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{tools: map[string]Tool{}}
}

// Add 注册工具。
func (r *Registry) Add(t Tool) {
	if _, ok := r.tools[t.Name()]; !ok {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t
}

// Get 按名取工具。
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Names 返回注册的工具名（稳定顺序）。
func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	sort.Strings(out)
	return out
}

// Specs 返回全部工具的模型声明。
func (r *Registry) Specs() []ToolSpec {
	names := r.Names()
	out := make([]ToolSpec, 0, len(names))
	for _, n := range names {
		t := r.tools[n]
		out = append(out, ToolSpec{Name: t.Name(), Description: t.Describe(), Parameters: t.Schema()})
	}
	return out
}

// SpecsReadOnly 只返回只读工具（plan 模式用，docs/14 §1.1③）。
//
// Bash 也包含在内：plan 模式下它的每一次调用都会经过 perm 的
// IsReadOnlyCommand 白名单，只有明确只读的命令（ls/wc/grep 等）才放行。
// 这样理解类任务能用一条命令做聚合查询，而不必逐个 Read。
func (r *Registry) SpecsReadOnly() []ToolSpec {
	names := r.Names()
	out := make([]ToolSpec, 0, len(names))
	for _, n := range names {
		t := r.tools[n]
		if t.Parallel() || n == "Bash" {
			out = append(out, ToolSpec{Name: t.Name(), Description: t.Describe(), Parameters: t.Schema()})
		}
	}
	return out
}

// ToolSpec 是发给模型的工具声明（JSON 字段与 core.ToolSpec 一致）。
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
