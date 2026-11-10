package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// 调了不存在的工具时，模型应该知道有哪些工具可用。
//
// 里程碑 149：原来只回 "unknown tool: X"，模型只能再猜一轮。
// 而它最常犯的错是大小写不匹配（read vs Read）。
func TestClosestName(t *testing.T) {
	avail := []string{"Bash", "Edit", "Glob", "Grep", "Read", "Write"}
	cases := []struct {
		in   string
		want string
	}{
		{"read", "Read"},            // 大小写不匹配
		{"READ", "Read"},            // 全大写
		{"Greb", "Grep"},            // 拼错一个字母
		{"writ", "Write"},           // 漏字母
		{"bash", "Bash"},            // 最常见的那种
		{"CompletelyDifferent", ""}, // 差太远，不该瞎猜
	}
	for _, c := range cases {
		if got := closestName(c.in, avail); got != c.want {
			t.Errorf("closestName(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestClosestNameEmpty(t *testing.T) {
	if got := closestName("Read", nil); got != "" {
		t.Errorf("空候选应返回空串，实得 %q", got)
	}
}

// 未知工具的错误信息要列出可用工具。
func TestUnknownToolMessageListsTools(t *testing.T) {
	s := NewSession(LoopConfig{
		Model: &stubModel{onStream: func(req ModelRequest) []ModelDelta {
			return []ModelDelta{
				{ToolIndex: 0, ToolID: "c1", ToolName: "read", ToolArgs: `{}`},
				{Stop: "tool_calls"},
			}
		}},
		Tools:    &rejectingRunner{known: map[string]bool{"Read": true, "Write": true}},
		MaxTurns: 2,
	})
	s.Run(context.Background(), "试试")

	var content string
	for _, m := range s.History().Snapshot() {
		if m.Role == RoleTool && m.ToolResult != nil && m.ToolResult.IsError {
			content = m.ToolResult.Content
		}
	}
	if content == "" {
		t.Fatal("应有 IsError 的 tool_result")
	}
	if !strings.Contains(content, "可用工具") {
		t.Errorf("应列出可用工具，实得 %q", content)
	}
	if !strings.Contains(content, "Read") {
		t.Errorf("应提到 Read，实得 %q", content)
	}
	if !strings.Contains(content, "是不是 Read") {
		t.Errorf("应对大小写错误给出提示，实得 %q", content)
	}
	t.Logf("提示: %s", content)
}

// rejectingRunner 对不认识的名字返回 ok=false——
// 真实 Registry 的语义就是这样，而 stubRunner 总是 ok=true，
// 所以 `!ok` 这条分支一直没被测过（里程碑 149 才发现）。
type rejectingRunner struct{ known map[string]bool }

func (r *rejectingRunner) Specs() []ToolSpec {
	var out []ToolSpec
	for n := range r.known {
		out = append(out, ToolSpec{Name: n, Parameters: json.RawMessage(`{}`)})
	}
	return out
}
func (r *rejectingRunner) SpecsReadOnly() []ToolSpec { return r.Specs() }
func (r *rejectingRunner) Exec(ctx context.Context, name string, args []byte) (ToolOutcome, bool) {
	if !r.known[name] {
		return ToolOutcome{}, false
	}
	return ToolOutcome{Content: "ok"}, true
}
