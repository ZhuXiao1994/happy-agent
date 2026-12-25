package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"happy-agent/internal/i18n"
)

// lastList 造 /last 用的两条最近会话（分属两个工作区，最新在前）。
func lastList() []RecentSessionInfo {
	return []RecentSessionInfo{
		{ID: "20261201-164041-aaaa", Title: "A 项目的老对话", Workspace: `C:\w\projA`, Updated: "12-01 16:40", Turns: 2},
		{ID: "20261201-170003-bbbb", Title: "B 项目的最新对话", Workspace: `C:\w\projB`, Updated: "12-01 17:00", Turns: 4},
	}
}

// /last 2 → 直接切到第二条（工作区 + 会话都要跟着换）。
func TestLastNumericSwitches(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list}
	r, out := newTestREPL(fs, "/last 2\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if fs.lastSessID != list[1].ID || fs.lastSessWS != list[1].Workspace {
		t.Fatalf("应切到第 2 条 (%s @ %s)，实际 (%s @ %s)",
			list[1].ID, list[1].Workspace, fs.lastSessID, fs.lastSessWS)
	}
	if !strings.Contains(got, "工作区已切换") {
		t.Errorf("应明确提示工作区已切换，实际:\n%s", got)
	}
	if !strings.Contains(got, list[1].Workspace) || !strings.Contains(got, list[1].ID) {
		t.Errorf("提示里应带新工作区与会话 id，实际:\n%s", got)
	}
	// 顶栏欢迎页不会变，所以"从哪来"也要打出来，否则看起来像没切。
	if !strings.Contains(got, "→") {
		t.Errorf("提示里应带 旧工作区 → 新工作区，实际:\n%s", got)
	}
}

// /last 无参（整行终端）：列出全部条目 + 工作区，然后编号选择。
func TestLastListsEntriesWithWorkspace(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list}
	r, out := newTestREPL(fs, "/last\n1\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	for _, s := range list {
		if !strings.Contains(got, s.Workspace) {
			t.Errorf("列表应显示工作区 %s，实际:\n%s", s.Workspace, got)
		}
		if !strings.Contains(got, s.Title) {
			t.Errorf("列表应显示标题 %q，实际:\n%s", s.Title, got)
		}
	}
	if !strings.Contains(got, "1)") || !strings.Contains(got, "2)") {
		t.Errorf("列表应带编号，实际:\n%s", got)
	}
	if fs.lastSessID != list[0].ID {
		t.Errorf("输入 1 应切到第 1 条，实际 %q", fs.lastSessID)
	}
}

// 逐键菜单可用时：菜单里选中哪条就切哪条（不再走编号输入）。
func TestLastMenuSelectsEntry(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list}
	r, out := newTestREPL(fs, "")
	var menuOpts []string
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		menuOpts = options
		return 1, true
	}
	r.handleCommand("/last")
	r.out.Flush()

	if len(menuOpts) != len(list) {
		t.Fatalf("菜单项数应为 %d，实得 %d（%v）", len(list), len(menuOpts), menuOpts)
	}
	if fs.lastSessID != list[1].ID || fs.lastSessWS != list[1].Workspace {
		t.Fatalf("菜单选第 2 项应切到 %s，实际 %q", list[1].ID, fs.lastSessID)
	}
	if !strings.Contains(stripANSI(out.String()), "工作区已切换") {
		t.Errorf("应提示已切换，实际:\n%s", stripANSI(out.String()))
	}
}

// 菜单可用时**不再额外打印一份列表**（用户实测反馈：内容重复，多余）。
func TestLastMenuDoesNotPrintDuplicateList(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list}
	r, out := newTestREPL(fs, "")
	var menuOpts []string
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		menuOpts = options
		return 0, true // 选中第 1 条
	}
	r.handleCommand("/last")
	r.out.Flush()

	got := stripANSI(out.String())
	if strings.Contains(got, "最近有内容更新的会话") {
		t.Errorf("菜单可用时不该再打印列表表头，实际:\n%s", got)
	}
	if strings.Contains(got, list[0].Title) || strings.Contains(got, list[1].Title) {
		t.Errorf("菜单可用时不该再逐条打印列表，实际:\n%s", got)
	}
	// 菜单选项本身必须带工作区路径（否则没法按项目挑）。
	if len(menuOpts) != len(list) {
		t.Fatalf("菜单项数应为 %d，实得 %d", len(list), len(menuOpts))
	}
	for i, o := range menuOpts {
		if !strings.Contains(o, list[i].Workspace) {
			t.Errorf("菜单第 %d 项应含工作区 %s，实得 %q", i+1, list[i].Workspace, o)
		}
	}
}

// id 前缀也能直接切（跨工作区，不用先 /cd）。
func TestLastIDPrefix(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list}
	r, _ := newTestREPL(fs, "")
	r.handleCommand("/last 20261201-170003")

	if fs.lastSessID != list[1].ID {
		t.Errorf("前缀 20261201-170003 应切到 %s，实际 %q", list[1].ID, fs.lastSessID)
	}
}

// 没有可用会话：给出提示，且不切换。
func TestLastNone(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last")

	if fs.lastSessID != "" {
		t.Errorf("没有候选时不应切换，实际 %q", fs.lastSessID)
	}
	if !strings.Contains(stripANSI(out.String()), "最近没有带内容的会话") {
		t.Errorf("应提示没有可切换会话，实际:\n%s", stripANSI(out.String()))
	}
}

// 越界序号：报无效选择，不切换。
func TestLastInvalidIndex(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: lastList()}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last 9")

	if fs.lastSessID != "" {
		t.Errorf("越界序号不应切换，实际 %q", fs.lastSessID)
	}
	if !strings.Contains(stripANSI(out.String()), "无效选择") {
		t.Errorf("应提示无效选择，实际:\n%s", stripANSI(out.String()))
	}
}

// 选中的就是当前会话：明确"无需切换"，不重复打开同一个文件。
func TestLastCurrentSessionNoop(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list, sessionID: list[0].ID}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last 1")

	if fs.lastSessID != "" {
		t.Errorf("当前会话不应再切一次，实际 %q", fs.lastSessID)
	}
	if !strings.Contains(stripANSI(out.String()), "已经在当前会话") {
		t.Errorf("应提示已经在当前会话，实际:\n%s", stripANSI(out.String()))
	}
}

// 切换失败（工作区被删/权限等）：把原因原样报出来。
func TestLastSwitchFailed(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: lastList(),
		switchSessErr: context.DeadlineExceeded}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last 1")

	if !strings.Contains(stripANSI(out.String()), "切换失败") {
		t.Errorf("应提示切换失败，实际:\n%s", stripANSI(out.String()))
	}
}

// 读列表失败：报错而不是显示"没有会话"。
func TestLastListFailed(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", recentErr: context.DeadlineExceeded}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last")

	got := stripANSI(out.String())
	if !strings.Contains(got, "读取最近会话失败") {
		t.Errorf("应提示读取失败，实际:\n%s", got)
	}
	if strings.Contains(got, "最近没有带内容的会话") {
		t.Errorf("读失败不该被当成'没有会话'，实际:\n%s", got)
	}
}

// 切回会话后：先报「工作区已切换」，再回放该会话最近的对话（用户要的顺序）。
func TestLastShowsSwitchThenDialog(t *testing.T) {
	list := lastList()
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list,
		recentDialog: []ConversationLine{
			{Role: "user", Text: "第一个问题"},
			{Role: "assistant", Text: "第一个回答"},
			{Role: "user", Text: "第二个问题"},
			{Role: "assistant", Text: "第二个回答"},
		}}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last 1")
	r.out.Flush()

	got := stripANSI(out.String())
	iSwitch := strings.Index(got, "工作区已切换")
	iHeader := strings.Index(got, "最近的对话")
	if iSwitch < 0 || iHeader < 0 {
		t.Fatalf("应同时有切换提示与回放表头，实际:\n%s", got)
	}
	if iSwitch > iHeader {
		t.Errorf("顺序应为 先切换提示(%d) 再对话回放(%d)，实际:\n%s", iSwitch, iHeader, got)
	}
	for _, want := range []string{"第一个问题", "第二个回答"} {
		if !strings.Contains(got, want) {
			t.Errorf("回放应包含 %q，实际:\n%s", want, got)
		}
	}
	if i := strings.Index(got, "第一个问题"); i >= 0 && i < iHeader {
		t.Errorf("对话内容应出现在表头之后，实际:\n%s", got)
	}
}

// 回放条数受 lastDialogLines 限制：长历史只回放最近几条，不淹屏。
func TestLastDialogLimited(t *testing.T) {
	list := lastList()
	many := make([]ConversationLine, 0, 20)
	for i := 0; i < 20; i++ {
		many = append(many, ConversationLine{Role: "user", Text: fmt.Sprintf("消息 %d", i)})
	}
	fs := &fakeSession{mode: "default", boundary: "workspace", recent: list, recentDialog: many}
	r, out := newTestREPL(fs, "")
	r.handleCommand("/last 1")

	got := stripANSI(out.String())
	if strings.Contains(got, "消息 0") {
		t.Errorf("回放不该包含最早的消息，实际:\n%s", got)
	}
	if !strings.Contains(got, "消息 19") {
		t.Errorf("回放应包含最新消息，实际:\n%s", got)
	}
}

// /last 必须注册进命令注册表（联想与 /help 可见），且 HelpKey 真有文案。
func TestLastRegistered(t *testing.T) {
	for _, c := range commandRegistry {
		if c.Name == "/last" {
			help := i18n.T(c.HelpKey)
			if c.HelpKey == "" || help == c.HelpKey {
				t.Fatalf("/last 缺少有效文案（HelpKey=%q）", c.HelpKey)
			}
			return
		}
	}
	t.Fatal("/last 未注册进 commandRegistry")
}
