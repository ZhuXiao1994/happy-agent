package tui

import (
	"context"
	"strings"
	"testing"
)

// T4：/mcp list 应打印每个 server 的状态（已连接/未连接/失败）。
func TestMCPListShowsStatuses(t *testing.T) {
	fs := &fakeSession{
		mode: "default", boundary: "workspace",
		mcpStats: []MCPStatus{
			{Name: "fs", Connected: true, ToolCount: 3},
			{Name: "gh", Connected: false},
			{Name: "boom", Error: "initialize 失败: EOF"},
		},
	}
	r, out := newTestREPL(fs, "/mcp list\n/quit\n")
	r.Loop(context.Background())
	s := out.String()
	if !strings.Contains(s, "fs") || !strings.Contains(s, "gh") {
		t.Errorf("应列出 server 名，实际:\n%s", s)
	}
	if !strings.Contains(s, "已连接") || !strings.Contains(s, "未连接") {
		t.Errorf("应显示已连接/未连接状态，实际:\n%s", s)
	}
	if !strings.Contains(s, "连接失败") {
		t.Errorf("应显示失败状态，实际:\n%s", s)
	}
}

// T4：/mcp tools 应列出工具名与描述；带 server 过滤只显示该 server。
func TestMCPToolsListingAndFilter(t *testing.T) {
	fs := &fakeSession{
		mode: "default", boundary: "workspace",
		mcpStats: []MCPStatus{{Name: "fs", Connected: true, ToolCount: 2}},
		mcpToolInfos: []MCPToolInfo{
			{Server: "fs", Name: "fs__read_file", Description: "[MCP:fs] read a file"},
			{Server: "fs", Name: "fs__write_file", Description: "[MCP:fs] write a file"},
			{Server: "gh", Name: "gh__issue", Description: "[MCP:gh] issue"},
		},
	}
	// 全部
	r, out := newTestREPL(fs, "/mcp tools\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "fs__read_file") {
		t.Errorf("应列出所有工具，实际:\n%s", out.String())
	}
	// 过滤 gh
	r2, out2 := newTestREPL(fs, "/mcp tools gh\n/quit\n")
	r2.Loop(context.Background())
	s2 := out2.String()
	if !strings.Contains(s2, "gh__issue") {
		t.Errorf("过滤 gh 应显示 gh__issue，实际:\n%s", s2)
	}
	if strings.Contains(s2, "fs__read_file") {
		t.Errorf("过滤 gh 不应显示 fs 的工具，实际:\n%s", s2)
	}
}

// T4：无参 /mcp 无配置时应给提示而非卡住。
func TestMCPNoConfigured(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/mcp\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "没有配置任何 MCP server") {
		t.Errorf("无配置应给提示，实际:\n%s", out.String())
	}
}

// T4：/mcp on <server> 应调用 MCPSetEnabled(server,true)。
func TestMCPEnableCommand(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		mcpStats: []MCPStatus{{Name: "fs"}}}
	r, out := newTestREPL(fs, "/mcp on fs\n/quit\n")
	r.Loop(context.Background())
	if fs.lastMCPEnable != "fs" || !fs.lastMCPEnabled {
		t.Errorf("应调用 MCPSetEnabled(fs,true)，实得 name=%q enabled=%v", fs.lastMCPEnable, fs.lastMCPEnabled)
	}
	if !strings.Contains(out.String(), "已连接并注册") {
		t.Errorf("应提示已启用，实际:\n%s", out.String())
	}
}

// T4：/mcp off <server> 应调用 MCPSetEnabled(server,false)。
func TestMCPDisableCommand(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		mcpStats: []MCPStatus{{Name: "fs", Connected: true, ToolCount: 2}}}
	r, out := newTestREPL(fs, "/mcp off fs\n/quit\n")
	r.Loop(context.Background())
	if fs.lastMCPEnable != "fs" || fs.lastMCPEnabled {
		t.Errorf("应调用 MCPSetEnabled(fs,false)，实得 name=%q enabled=%v", fs.lastMCPEnable, fs.lastMCPEnabled)
	}
	if !strings.Contains(out.String(), "已断开") {
		t.Errorf("应提示已断开，实际:\n%s", out.String())
	}
}

// T4：/mcp on 缺参数应给用法。
func TestMCPEnableMissingArg(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/mcp on\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "用法") {
		t.Errorf("缺参数应给用法，实际:\n%s", out.String())
	}
	if fs.lastMCPEnable != "" {
		t.Errorf("缺参数不应调用 MCPSetEnabled，却调用了 %q", fs.lastMCPEnable)
	}
}

// T4：/mcp on 失败应报错。
func TestMCPEnableFailureReported(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		mcpStats: []MCPStatus{{Name: "fs"}}, mcpSetErr: errString("connect failed")}
	r, out := newTestREPL(fs, "/mcp on fs\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "操作 MCP server 失败") {
		t.Errorf("失败应报错，实际:\n%s", out.String())
	}
}

// T4：无参 /mcp 有配置时，整行模式退化数字选择 → 选中 server 后弹操作；
// 这里选“查看工具”应打印该 server 工具。
func TestMCPMenuNumericSelect(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		mcpStats: []MCPStatus{{Name: "fs", Connected: true, ToolCount: 1}},
		mcpToolInfos: []MCPToolInfo{
			{Server: "fs", Name: "fs__read", Description: "[MCP:fs] read"},
		}}
	// "/mcp" → 列 server 数字选择；输入 1 选 fs → 二级操作；输入 1 选“查看工具”。
	r, out := newTestREPL(fs, "/mcp\n1\n1\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "fs__read") {
		t.Errorf("菜单选“查看工具”应打印 fs__read，实际:\n%s", out.String())
	}
}

// errString 是测试用 error 类型。
type errString string

func (e errString) Error() string { return string(e) }
