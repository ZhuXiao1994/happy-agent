package tui

import (
	"strings"
	"testing"

	"happy-agent/internal/core"
)

func coreToolStart(name, args string) core.Event {
	return core.Event{Kind: core.EvToolStart, ToolStart: &core.ToolStartInfo{Name: name, Args: args}}
}

func coreToolEnd(name, summary, content string, isErr bool) core.Event {
	return core.Event{Kind: core.EvToolEnd, ToolEnd: &core.ToolEndInfo{
		Name: name, Summary: summary, Content: content, IsError: isErr,
	}}
}

// 里程碑 206：工具开始行要显示"目标"（Bash 命令 / 文件路径 / 匹配模式），
// 否则终端上只有一个 "● Bash"，用户不知道它执行了什么。
func TestToolArgsSummary(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{"Bash", `{"command":"Get-ChildItem -Recurse"}`, "$ Get-ChildItem -Recurse"},
		{"Bash", `{"command":"a\nb"}`, "$ a …"},
		{"Bash", `{"command":"  "}`, ""},
		{"Read", `{"path":"internal/core/loop.go"}`, "internal/core/loop.go"},
		{"Edit", `{"path":"a.txt","old_string":"x","new_string":"y"}`, "a.txt"},
		{"Write", `{"path":"b.txt","content":"hello"}`, "b.txt"},
		{"Glob", `{"pattern":"**/*.go"}`, "**/*.go"},
		{"Grep", `{"pattern":"TODO","path":"internal"}`, "TODO  (internal)"},
		{"Grep", `{"pattern":"TODO"}`, "TODO"},
		// 外部工具（MCP）参数结构未知：不猜，只显示工具名。
		{"mcp__fs__read", `{"file":"x"}`, ""},
		// 非法 JSON 不应 panic。
		{"Bash", `{not json`, ""},
	}
	for _, c := range cases {
		if got := ToolArgsSummary(c.name, c.args); got != c.want {
			t.Errorf("%s %s → %q，期望 %q", c.name, c.args, got, c.want)
		}
	}
	// 超长命令截断，避免一行铺满整个终端历史。
	long := ToolArgsSummary("Bash", `{"command":"`+strings.Repeat("x", 500)+`"}`)
	if len([]rune(long)) > toolArgMaxRunes+3 {
		t.Errorf("超长命令应截断，实得 %d 字符", len([]rune(long)))
	}
}

// 工具结束后的有限输出预览：Bash 总是显示（最多 3 行），失败结果也显示，
// 其它成功工具不显示（文件正文不是给用户逐行读的）。
func TestToolOutputPreview(t *testing.T) {
	// 4 行输出 → 2 行内容 + 1 行省略说明。
	lines := ToolOutputPreview("Bash", "l1\nl2\nl3\nl4\n", false)
	if len(lines) != 3 || lines[0] != "l1" || lines[1] != "l2" ||
		!strings.Contains(lines[2], "共 4 行") {
		t.Fatalf("Bash 输出预览不对: %v", lines)
	}
	// 2 行输出原样显示。
	if got := ToolOutputPreview("Bash", "a\r\nb\r\n", false); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("CRLF 输出预览不对: %v", got)
	}
	// 空输出不产生预览（Bash 的"成功但无输出"占位句也不算输出）。
	if got := ToolOutputPreview("Bash", "  \n\n", false); got != nil {
		t.Fatalf("空输出不应预览，实得 %v", got)
	}
	if got := ToolOutputPreview("Bash", "(命令成功，无输出)", false); got != nil {
		t.Fatalf("无输出占位句不应预览，实得 %v", got)
	}
	// 非 Bash 的成功结果不预览。
	if got := ToolOutputPreview("Read", "package main\n...", false); got != nil {
		t.Fatalf("Read 成功结果不应预览，实得 %v", got)
	}
	// 非 Bash 的失败结果要显示错误正文前几行。
	got := ToolOutputPreview("Edit", "old_string not found\nhint: ...", true)
	if len(got) != 2 || !strings.Contains(got[0], "not found") {
		t.Fatalf("失败结果应预览，实得 %v", got)
	}
	// 权限拒绝：摘要里已经带原因，预览不重复。
	if got := ToolOutputPreview("Bash", "权限拒绝：当前处于 plan 模式（只读），不能修改文件；如需写入请 /mode default", true); got != nil {
		t.Fatalf("权限拒绝不应重复预览，实得 %v", got)
	}
	// 超长单行截断。
	long := ToolOutputPreview("Bash", strings.Repeat("y", 500), false)
	if len(long) != 1 || len([]rune(long[0])) > toolPreviewLineRunes+1 {
		t.Fatalf("超长单行应截断，实得 %d 字符", len([]rune(long[0])))
	}
}

// REPL 的 sink 必须把参数与输出预览渲染出来（不止是工具名/摘要）。
func TestREPLSinkShowsToolCommandAndOutput(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "")
	sink := r.EventSink()
	sink(coreToolStart("Bash", `{"command":"Get-ChildItem -Recurse"}`))
	sink(coreToolEnd("Bash", "Bash 完成", "file1.go\nfile2.go\n", false))
	r.out.Flush()
	got := stripANSI(out.String())
	for _, want := range []string{"● Bash", "Get-ChildItem -Recurse", "Bash 完成", "file1.go"} {
		if !strings.Contains(got, want) {
			t.Errorf("输出应含 %q，实际:\n%s", want, got)
		}
	}
}
