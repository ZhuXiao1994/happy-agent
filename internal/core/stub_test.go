package core

import (
	"context"
	"encoding/json"
)

// stubRunner 是内部测试用的 ToolRunner。
type stubRunner struct {
	outcomes map[string]ToolOutcome
}

func (r *stubRunner) Specs() []ToolSpec {
	return []ToolSpec{{Name: "Read", Parameters: json.RawMessage(`{}`)}}
}
func (r *stubRunner) SpecsReadOnly() []ToolSpec { return r.Specs() }
func (r *stubRunner) Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
	out, ok := r.outcomes[name]
	if !ok {
		return ToolOutcome{Content: "no", IsError: true, Summary: "err"}, true
	}
	return out, true
}

// stubModel 是内联脚本化的 Model 实现。
type stubModel struct {
	onStream func(req ModelRequest) []ModelDelta
	err      error
}

func (m *stubModel) Name() string { return "stub" }

func (m *stubModel) Stream(ctx context.Context, req ModelRequest) (<-chan ModelDelta, error) {
	if m.err != nil {
		return nil, m.err
	}
	ch := make(chan ModelDelta)
	go func() {
		defer close(ch)
		for _, d := range m.onStream(req) {
			select {
			case <-ctx.Done():
				return
			case ch <- d:
			}
		}
	}()
	return ch, nil
}
