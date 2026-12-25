// Package tools 实现 agent 的工具集（docs/03）。
package tools

import (
	"context"
	"encoding/json"
	"sort"
)

// ToolKind 区分工具来源，不以工具名猜测内置工具还是外部 MCP 工具。
type ToolKind int

const (
	// KindExternal 表示来自外部进程或未声明来源的工具（默认保守策略）。
	KindExternal ToolKind = iota
	// KindBuiltin 表示进程内受控的内置工具。
	KindBuiltin
)

// Capability 显式声明工具的安全属性，避免以名称或 Parallel() 代替安全判定。
type Capability struct {
	Kind     ToolKind
	ReadOnly bool // 工具本身不产生文件写入或命令执行副作用
}

// CapabilityProvider 由工具实现以显式声明其安全属性。
type CapabilityProvider interface {
	Capability() Capability
}

// CapabilityOf 返回工具的安全属性；未显式声明时保守按外部非只读处理。
func CapabilityOf(t Tool) Capability {
	if cp, ok := t.(CapabilityProvider); ok {
		return cp.Capability()
	}
	return Capability{Kind: KindExternal, ReadOnly: false}
}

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
// 附加的结构化元数据均为零值安全，供命令类工具向验证器透传真实退出码、CWD 与中止/超时状态。
type Result struct {
	Content  string
	IsError  bool
	Executed bool   // 命令是否实际启动并执行完成
	ExitCode int    // Executed 为 true 时的真实退出码
	HasExit  bool   // 区分真实退出码（含 0）与未提供
	CWD      string // 实际执行工作目录
	Canceled bool   // 调用方 ctx 取消
	TimedOut bool   // 命令超时或 deadline 到期
	NotStart bool   // 参数错误、临时文件准备失败或进程未能启动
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
		cap := CapabilityOf(t)
		if cap.Kind == KindBuiltin && (cap.ReadOnly || n == "Bash") {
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
