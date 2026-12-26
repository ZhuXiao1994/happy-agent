package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"happy-agent/internal/core"
	"happy-agent/internal/perm"
)

// Hook 是工具执行前的拦截器（权限、快照）。返回 error 表示本次执行被拒绝。
type Hook interface {
	// Before 在实际执行前调用。name/args 是原始调用。
	Before(ctx context.Context, name string, args json.RawMessage) error
	// After 在执行后调用（用于快照落盘等），res 为执行结果。
	After(ctx context.Context, name string, args json.RawMessage, res Result)
}

// CapabilityAwareHook 允许钩子基于工具显式声明的 Capability 做权限判定，
// 不依赖工具名猜测内置工具与外部 MCP 工具。
type CapabilityAwareHook interface {
	BeforeWithCap(ctx context.Context, name string, cap Capability, args json.RawMessage) error
}

// AsRunner 把 Registry 适配成 core.ToolRunner（core 不依赖 tools）。
func AsRunner(r *Registry) core.ToolRunner {
	return AsRunnerWithHook(r, nil)
}

// AsRunnerWithHook 带执行前钩子的适配器。
func AsRunnerWithHook(r *Registry, h Hook) core.ToolRunner {
	return &runnerAdapter{r: r, hook: h}
}

type runnerAdapter struct {
	r    *Registry
	hook Hook
}

func toCoreSpecs(src []ToolSpec) []core.ToolSpec {
	out := make([]core.ToolSpec, len(src))
	for i, s := range src {
		out[i] = core.ToolSpec{Name: s.Name, Description: s.Description, Parameters: s.Parameters}
	}
	return out
}

func (a *runnerAdapter) Specs() []core.ToolSpec {
	return toCoreSpecs(a.r.Specs())
}

func (a *runnerAdapter) SpecsReadOnly() []core.ToolSpec {
	return toCoreSpecs(a.r.SpecsReadOnly())
}

func (a *runnerAdapter) Exec(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
	t, ok := a.r.Get(name)
	if !ok {
		return core.ToolOutcome{}, false
	}
	raw := json.RawMessage(args)

	// 执行前钩子：权限判定（拒绝时不执行，但必须返回结果，保证消息序列合法）
	if a.hook != nil {
		var err error
		if ch, ok := a.hook.(CapabilityAwareHook); ok {
			err = ch.BeforeWithCap(ctx, name, CapabilityOf(t), raw)
		} else {
			err = a.hook.Before(ctx, name, raw)
		}
		if err != nil {
			res := Result{IsError: true, Content: "权限拒绝: " + err.Error() + "\n你可以换个方式完成任务，或请求用户授权。"}
			// T7：用户选择"拒绝并停止"时必须终止整个 turn，而不是让模型换路继续
			if errors.Is(err, perm.ErrUserStop) {
				res.Content = "用户拒绝并停止：" + err.Error()
				return core.ToolOutcome{
					Content: res.Content, IsError: true, Summary: "用户中止",
					Stop: true, Status: core.ToolStatusAborted,
				}, true
			}
			if errors.Is(err, context.Canceled) {
				return core.ToolOutcome{
					Content: "命令已取消。", IsError: true, Summary: "已取消",
					Status: core.ToolStatusCanceled,
				}, true
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return core.ToolOutcome{
					Content: "等待审批超时。", IsError: true, Summary: "超时",
					Status: core.ToolStatusTimedOut,
				}, true
			}
			if errors.Is(err, perm.ErrUserRefused) {
				return core.ToolOutcome{
					Content: res.Content, IsError: true,
					Summary: "权限拒绝 · " + summarizeDenial(err),
					Status:  core.ToolStatusRefused,
				}, true
			}
			// Summary 就是终端上那一行。
			//
			// 缺陷（里程碑 148）：原来固定写"权限拒绝"，把 err 里的具体原因全丢了——
			// 用户只看到四个字，不知道被拒的是哪个路径、哪条规则，
			// 也就无从判断该换个写法还是该改边界。
			// content 里有完整原因（给模型看），这里给用户看要点。
			return core.ToolOutcome{
				Content: res.Content, IsError: true,
				Summary: "权限拒绝 · " + summarizeDenial(err),
				Status:  core.ToolStatusDenied,
			}, true
		}
	}

	res := safeExec(ctx, t, args)

	if a.hook != nil {
		a.hook.After(ctx, name, raw, res)
	}
	out := core.ToolOutcome{
		Content:     res.Content,
		IsError:     res.IsError,
		Summary:     summaryOf(name, res),
		Executed:    res.Executed,
		ExitCode:    res.ExitCode,
		HasExitCode: res.HasExit,
		CWD:         res.CWD,
	}
	switch {
	case res.Canceled:
		out.Status = core.ToolStatusCanceled
	case res.TimedOut:
		out.Status = core.ToolStatusTimedOut
	case res.NotStart:
		out.Status = core.ToolStatusStartFailed
	case res.Executed && !res.IsError:
		out.Status = core.ToolStatusOK
	case res.Executed && res.IsError:
		out.Status = core.ToolStatusFailed
	}
	return out, true
}

// safeExec 隔离工具 panic（docs/02 §5.4）。
func safeExec(ctx context.Context, t Tool, args []byte) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			res = Result{IsError: true, Content: "工具执行 panic: " + toStr(r)}
		}
	}()
	return t.Exec(ctx, args)
}

func toStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case error:
		return x.Error()
	default:
		return "unknown panic"
	}
}

// summaryOf 生成工具结果的 UI 摘要。空串表示"无匹配/无内容"（供无进展探测判定）。
func summaryOf(name string, r Result) string {
	if r.IsError {
		return "错误"
	}
	if r.Content == "" {
		return ""
	}
	return name + " 完成"
}

// summarizeDenial 从权限错误里抽出给人看的一句话。
//
// perm 包的错误已经写得够具体（"权限拒绝：C:\x 不可写入（越界或系统保护目录）"），
// 只是前缀重复，去掉即可；太长的话截到 80 字。
func summarizeDenial(err error) string {
	s := err.Error()
	s = strings.TrimPrefix(s, "权限拒绝：")
	s = strings.TrimPrefix(s, "权限拒绝: ")
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}
