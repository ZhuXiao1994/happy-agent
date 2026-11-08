package tools

import (
	"context"

	"happy-agent/internal/core"
)

// AsRunner 把 Registry 适配成 core.ToolRunner（core 不依赖 tools）。
func AsRunner(r *Registry) core.ToolRunner {
	return &runnerAdapter{r: r}
}

type runnerAdapter struct {
	r *Registry
}

func (a *runnerAdapter) Specs() []core.ToolSpec {
	src := a.r.Specs()
	out := make([]core.ToolSpec, len(src))
	for i, s := range src {
		out[i] = core.ToolSpec{Name: s.Name, Description: s.Description, Parameters: s.Parameters}
	}
	return out
}

func (a *runnerAdapter) SpecsReadOnly() []core.ToolSpec {
	src := a.r.SpecsReadOnly()
	out := make([]core.ToolSpec, len(src))
	for i, s := range src {
		out[i] = core.ToolSpec{Name: s.Name, Description: s.Description, Parameters: s.Parameters}
	}
	return out
}

func (a *runnerAdapter) Exec(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
	t, ok := a.r.Get(name)
	if !ok {
		return core.ToolOutcome{}, false
	}
	res := safeExec(ctx, t, args)
	return core.ToolOutcome{Content: res.Content, IsError: res.IsError, Summary: summaryOf(name, res)}, true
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
