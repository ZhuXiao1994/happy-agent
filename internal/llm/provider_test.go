package llm

import (
	"errors"
	"testing"
)

// streamOf 把固定的 Delta 序列做成一个已关闭的带缓冲通道。
func streamOf(ds ...Delta) <-chan Delta {
	ch := make(chan Delta, len(ds))
	for _, d := range ds {
		ch <- d
	}
	close(ch)
	return ch
}

// tc 取 index 处的工具调用，越界直接失败。
func tc(t *testing.T, res ChatResult, i int) (id, name, args string) {
	t.Helper()
	if len(res.ToolCalls) <= i {
		t.Fatalf("toolcalls=%d, want >%d: %+v", len(res.ToolCalls), i, res.ToolCalls)
	}
	c := res.ToolCalls[i]
	return c.ID, c.Name, string(c.Args)
}

// 1) 多个 tool call 按 index 分开拼接（分片交错到达也不能串味）。
func TestCollect_SeparatesToolCallsByIndex(t *testing.T) {
	res := Collect(streamOf(
		Delta{ToolCall: &ToolCallDelta{Index: 0, ID: "call_a", Name: "read_file", Args: `{"path":"a`}},
		Delta{ToolCall: &ToolCallDelta{Index: 1, ID: "call_b", Name: "list_dir", Args: `{"dir":"b`}},
		Delta{ToolCall: &ToolCallDelta{Index: 0, Args: `.go"}`}},
		Delta{ToolCall: &ToolCallDelta{Index: 1, Args: `"}`}},
		Delta{StopReason: StopToolCalls},
	))

	if len(res.ToolCalls) != 2 {
		t.Fatalf("toolcalls=%d want 2: %+v", len(res.ToolCalls), res.ToolCalls)
	}
	id0, name0, args0 := tc(t, res, 0)
	if id0 != "call_a" || name0 != "read_file" || args0 != `{"path":"a.go"}` {
		t.Fatalf("call0 = %q/%q/%s", id0, name0, args0)
	}
	id1, name1, args1 := tc(t, res, 1)
	if id1 != "call_b" || name1 != "list_dir" || args1 != `{"dir":"b"}` {
		t.Fatalf("call1 = %q/%q/%s", id1, name1, args1)
	}
	// 顺序按首次出现（index 升序）保留。
	if res.ToolCalls[0].ID != "call_a" || res.ToolCalls[1].ID != "call_b" {
		t.Fatalf("order = %q,%q", res.ToolCalls[0].ID, res.ToolCalls[1].ID)
	}
}

// 2) 同一个 tool call 的 args 分片按顺序拼成一个完整 JSON。
func TestCollect_AppendsArgsInOrder(t *testing.T) {
	res := Collect(streamOf(
		Delta{ToolCall: &ToolCallDelta{Index: 0, ID: "c1", Name: "write_file", Args: `{"pa`}},
		Delta{ToolCall: &ToolCallDelta{Index: 0, Args: `th":"x.t`}},
		Delta{ToolCall: &ToolCallDelta{Index: 0, Args: `xt","lines":[1`}},
		Delta{ToolCall: &ToolCallDelta{Index: 0, Args: `,2,3]}`}},
	))

	_, name, args := tc(t, res, 0)
	if name != "write_file" {
		t.Fatalf("name=%q", name)
	}
	if want := `{"path":"x.txt","lines":[1,2,3]}`; args != want {
		t.Fatalf("args=%s want %s", args, want)
	}
}

// 3) args 不是合法 JSON（或为空）时替换成 {}。
func TestCollect_InvalidArgsReplacedWithEmptyObject(t *testing.T) {
	cases := []struct {
		name string
		ds   []Delta
	}{
		{
			name: "非法 JSON",
			ds: []Delta{
				{ToolCall: &ToolCallDelta{Index: 0, ID: "c1", Name: "bash", Args: `{"cmd":`}},
			},
		},
		{
			name: "拼接后仍是残片",
			ds: []Delta{
				{ToolCall: &ToolCallDelta{Index: 0, ID: "c1", Name: "bash", Args: `{"cmd":"l`}},
				{ToolCall: &ToolCallDelta{Index: 0, Args: `s`}}, // 少了收尾引号和 }
			},
		},
		{
			name: "完全没有 args",
			ds: []Delta{
				{ToolCall: &ToolCallDelta{Index: 0, ID: "c1", Name: "now"}},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Collect(streamOf(c.ds...))
			_, name, args := tc(t, res, 0)
			if name == "" {
				t.Fatalf("name 丢了: %+v", res.ToolCalls[0])
			}
			if args != `{}` {
				t.Fatalf("args=%s want {}", args)
			}
		})
	}
}

// 4) 没有 name 的 tool call 应被跳过，且不影响其它调用。
func TestCollect_SkipsToolCallWithoutName(t *testing.T) {
	res := Collect(streamOf(
		// index 0：只有 args，从未出现 name。
		Delta{ToolCall: &ToolCallDelta{Index: 0, ID: "ghost", Args: `{"x":1}`}},
		// index 1：正常调用。
		Delta{ToolCall: &ToolCallDelta{Index: 1, ID: "real", Name: "grep", Args: `{"q":"foo"}`}},
	))

	if len(res.ToolCalls) != 1 {
		t.Fatalf("toolcalls=%d want 1: %+v", len(res.ToolCalls), res.ToolCalls)
	}
	id, name, args := tc(t, res, 0)
	if id != "real" || name != "grep" || args != `{"q":"foo"}` {
		t.Fatalf("got %q/%q/%s", id, name, args)
	}
	if res.StopReason != StopToolCalls {
		t.Fatalf("stop=%q want %q", res.StopReason, StopToolCalls)
	}
}

// 5) 流里出现 Err 时应提前返回，StopReason 为 StopNone，Err 之后的内容不再收集。
func TestCollect_StopsOnError(t *testing.T) {
	res := Collect(streamOf(
		Delta{Text: "部分"},
		Delta{Text: "输出"},
		Delta{Err: errors.New("连接中断")},
		// 以下内容不应被聚合：Err 后立即返回。
		Delta{Text: "不该出现"},
		Delta{StopReason: StopEnd},
		Delta{ToolCall: &ToolCallDelta{Index: 0, ID: "c1", Name: "bash", Args: `{}`}},
	))

	if res.StopReason != StopNone {
		t.Fatalf("stop=%q want StopNone", res.StopReason)
	}
	if res.Text != "部分输出" {
		t.Fatalf("text=%q want 部分输出", res.Text)
	}
	if len(res.ToolCalls) != 0 {
		t.Fatalf("Err 后仍聚合了工具调用: %+v", res.ToolCalls)
	}
}

// 6) StopToolCalls 不应被后续的 stop 覆盖。
func TestCollect_ToolCallsStopNotOverwritten(t *testing.T) {
	res := Collect(streamOf(
		Delta{ToolCall: &ToolCallDelta{Index: 0, ID: "c1", Name: "bash", Args: `{"cmd":"ls"}`}},
		Delta{StopReason: StopToolCalls},
		Delta{StopReason: StopEnd}, // 例如随后的 [DONE]/stop 帧
	))

	if res.StopReason != StopToolCalls {
		t.Fatalf("stop=%q want %q", res.StopReason, StopToolCalls)
	}
	if len(res.ToolCalls) != 1 {
		t.Fatalf("toolcalls=%d want 1", len(res.ToolCalls))
	}
}
