package tui

import (
	"context"
	"strings"
	"testing"
)

// T5：/cd 无参应打印当前工作区（操作者拍板：无参 /cd = 打印当前工作区）。
func TestCDNoArgPrintsCurrent(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj/alpha"}
	r, out := newTestREPL(fs, "/cd\n/quit\n")
	r.Loop(context.Background())

	if !strings.Contains(out.String(), "/proj/alpha") {
		t.Errorf("无参 /cd 应打印当前工作区，实际输出:\n%s", out.String())
	}
	// 不该触发切换。
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "SwitchWorkspace:") {
			t.Fatalf("无参 /cd 不应触发切换，却调用了 %s", c)
		}
	}
}

// T5：/cd <path> 应把路径原样交给 SwitchWorkspace（相对/绝对相对解析在 main 侧）。
func TestCDWithArgSwitches(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj/alpha"}
	r, out := newTestREPL(fs, "/cd ../beta\n/quit\n")
	r.Loop(context.Background())

	if fs.lastSwitch != "../beta" {
		t.Errorf("/cd 应把参数 ../beta 交给切换，实得 %q", fs.lastSwitch)
	}
	if !strings.Contains(out.String(), "已切换到工作区") {
		t.Errorf("应提示切换成功，实际输出:\n%s", out.String())
	}
}

// T5：/cd 切换失败应报错、不谎报成功。
func TestCDFailureReported(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj/alpha",
		wsSwitchErr: contextErr("路径不存在")}
	r, out := newTestREPL(fs, "/cd /nope\n/quit\n")
	r.Loop(context.Background())

	if strings.Contains(out.String(), "已切换到工作区") {
		t.Errorf("切换失败不应提示成功，实际输出:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "切换工作区失败") {
		t.Errorf("应提示切换失败，实际输出:\n%s", out.String())
	}
}

// T5：/cd 支持带引号含空格的完整命令串解析（复用 parseQuotedArgs）。
func TestCDQuotedPath(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj/alpha"}
	r, _ := newTestREPL(fs, `/cd "C:\a b\proj"`+"\n/quit\n")
	r.Loop(context.Background())

	if fs.lastSwitch != `C:\a b\proj` {
		t.Errorf("带引号路径应整体交给切换，实得 %q", fs.lastSwitch)
	}
}

// T5：/workspace 无参、有子目录、整行模式（非交互）退化为数字选择。
func TestWorkspaceSelectByNumber(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj",
		wsChildren: []WorkspaceEntry{
			{Name: "alpha", Path: "/proj/alpha"},
			{Name: "beta", Path: "/proj/beta"},
		}}
	// 输入 "2" 选中第二项 beta。
	r, out := newTestREPL(fs, "/workspace\n2\n/quit\n")
	r.Loop(context.Background())

	if fs.lastSwitch != "/proj/beta" {
		t.Errorf("应切换到第 2 项 beta，实得 %q（输出:\n%s）", fs.lastSwitch, out.String())
	}
}

// T5：/workspace 无子目录应给提示而非报错/卡住。
func TestWorkspaceNoChildren(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj"}
	r, out := newTestREPL(fs, "/workspace\n/quit\n")
	r.Loop(context.Background())

	if !strings.Contains(out.String(), "没有可选的子目录") {
		t.Errorf("无子目录应给提示，实际输出:\n%s", out.String())
	}
}

// T5：/workspace <path> 带参等价于 /cd <path>。
func TestWorkspaceWithArgEqualsCD(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj"}
	r, _ := newTestREPL(fs, "/workspace ../other\n/quit\n")
	r.Loop(context.Background())

	if fs.lastSwitch != "../other" {
		t.Errorf("/workspace <path> 应等价 /cd，实得 %q", fs.lastSwitch)
	}
}

// contextErr 是测试用的简单 error。
type contextErr string

func (e contextErr) Error() string { return string(e) }
