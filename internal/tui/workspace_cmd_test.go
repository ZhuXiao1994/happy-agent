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

// 里程碑 216：/workspace 无参列"最近用过的项目"（倒序），而不是当前目录的子目录。
// 用户反馈：列子目录等于 dir /ad，切进 cmd/、internal/ 毫无意义。
func TestWorkspaceSelectsRecentProjects(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj",
		recentWS: []WorkspaceEntry{
			{Name: "beta", Path: "/proj/beta", Updated: "12-16 11:46"},
			{Name: "alpha", Path: "/proj/alpha", Updated: "12-01 19:51"},
		},
		// 子目录不该被列出（只在没有任何项目记录时才兜底）。
		wsChildren: []WorkspaceEntry{{Name: "cmd", Path: "/proj/cmd"}},
	}
	r, out := newTestREPL(fs, "/workspace\n2\n/quit\n")
	r.Loop(context.Background())

	if fs.lastSwitch != "/proj/alpha" {
		t.Errorf("应切换到第 2 个项目 alpha，实得 %q（输出:\n%s）", fs.lastSwitch, out.String())
	}
	if strings.Contains(out.String(), "/proj/cmd") {
		t.Errorf("有项目记录时不应列子目录，实际输出:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "12-16 11:46") {
		t.Errorf("项目项应显示最后活动时间，实际输出:\n%s", out.String())
	}
}

// 里程碑 216：一条项目记录都没有时，退回老行为（列当前工作区子目录），保证首次可用。
func TestWorkspaceFallsBackToChildren(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj",
		wsChildren: []WorkspaceEntry{
			{Name: "alpha", Path: "/proj/alpha"},
			{Name: "beta", Path: "/proj/beta"},
		}}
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

// 里程碑 219（用户实测）：/workspace 菜单里按 Esc 取消后，下一条命令不能被吞。
//
// 原来取消与"菜单不可用"都返回 false，流程继续打"输入编号"并读一行，
// 用户紧接着敲的 /quit 就被当成编号读走——表现为"要按两次 /quit 才退出"。
func TestMenuCancelDoesNotSwallowNextCommand(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj",
		recentWS: []WorkspaceEntry{{Name: "alpha", Path: "/proj/alpha"}}}
	r, out := newTestREPL(fs, "/workspace\n/quit\n")
	// 模拟用户按 Esc：测试注入约定 (-1,false) = 主动取消。
	r.menuFn = func(string, []string, int) (int, bool) { return -1, false }
	r.Loop(context.Background())

	got := out.String()
	if strings.Contains(got, "输入编号") {
		t.Errorf("Esc 取消后不应再提示输入编号（说明被当成菜单不可用），实际输出:\n%s", got)
	}
	if strings.Contains(got, "已取消") {
		t.Errorf("Esc 取消后不应消费下一行输入（/quit 被读成了编号），实际输出:\n%s", got)
	}
	if fs.lastSwitch != "" {
		t.Errorf("Esc 取消后不应切换工作区，实得 %q", fs.lastSwitch)
	}
}

// 里程碑 219：取消只影响当次命令，下一条命令的输入照常可用。
func TestMenuCancelDoesNotAffectNextCommand(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", wsRoot: "/proj",
		recentWS: []WorkspaceEntry{{Name: "alpha", Path: "/proj/alpha"}, {Name: "beta", Path: "/proj/beta"}}}
	// 第一次 /workspace 被 Esc；第二次 /workspace 选 2，应正常切换。
	r, out := newTestREPL(fs, "/workspace\n/workspace\n2\n/quit\n")
	calls := 0
	r.menuFn = func(_ string, _ []string, _ int) (int, bool) {
		calls++
		if calls == 1 {
			return -1, false // Esc
		}
		return 1, true // 选第二项 beta
	}
	r.Loop(context.Background())

	if fs.lastSwitch != "/proj/beta" {
		t.Errorf("取消后的下一条命令应正常工作（切到 beta），实得 %q（输出:\n%s）", fs.lastSwitch, out.String())
	}
}

// contextErr 是测试用的简单 error。
type contextErr string

func (e contextErr) Error() string { return string(e) }
