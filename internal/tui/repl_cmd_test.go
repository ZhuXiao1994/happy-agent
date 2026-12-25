package tui

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/i18n"
)

// fakeSession 只实现 REPL 命令会碰到的部分。
type fakeSession struct {
	mode     string
	boundary string
	pojia    bool
	thinking string // 思考深度（/think 测试用）
	commands []string
	// sessions 非空时 /sessions 会列出它们——
	// 里程碑 144 的提示行只在**有会话时**才打印，
	// 所以测提示必须提供一个非空列表。
	sessions []SessionInfo
	// undoCount/undoErr 让 /undo 的三条分支都能被测到。
	undoCount int
	undoErr   error
	resumeErr error
	// runFinal 是 Run 返回的 Final（用来测"提示是否被打印"）。
	runFinal string
	// 模型状态（/model 测试用）。
	modelProv    string
	modelName    string
	modelBaseURL string
	modelChoices []string
	switchErr    error
	// provider 管理（/provider 测试用）。
	providerList   []ProviderEntry
	providerAddErr error
	providerRmErr  error
	// 模型列表拉取（配置 provider 时选模型用）。
	fetchModelsResult []string
	fetchModelsErr    error
	modelCaps         map[string]int // 模型 ID → context_limit（FetchModelCaps 用）
	lastFetchURL      string
	lastFetchKey      string
	// /provider 二级菜单（禁用/编辑）。
	disableErr      error
	updateErr       error
	defaultErr      error
	lastUpdateEntry ProviderEntry
	lang            string
	// /compact 测试用。
	compactBefore, compactAfter int
	compactChanged              bool
	compactSummarized           bool
	// /upload 测试用：记录最近一次收到的原始路径（验证大小写保留）。
	lastUploadPaths []string
	// /cd、/workspace 测试用（T5）。
	wsRoot      string
	wsChildren  []WorkspaceEntry
	recentWS    []WorkspaceEntry
	recentWSErr error
	wsListErr   error
	wsSwitchErr error
	lastSwitch  string
	// /mcp 测试用（T4）。
	mcpStats       []MCPStatus
	mcpToolInfos   []MCPToolInfo
	mcpSetErr      error
	lastMCPEnable  string
	lastMCPEnabled bool
	// /export 测试用（里程碑 208）。
	exportRecords []ExportRecord
	exportErr     error
	sessionID     string
	// /last 测试用（里程碑 215）。
	recent        []RecentSessionInfo
	recentErr     error
	switchSessErr error
	lastSessWS    string
	lastSessID    string
	contextTokens int
	recentDialog  []ConversationLine
	// /clear 测试用（里程碑 221）。
	cleared  bool
	clearErr error
}

func (f *fakeSession) Run(ctx context.Context, text string) core.TurnResult {
	f.commands = append(f.commands, "RUN:"+text)
	return core.TurnResult{Reason: "completed", Final: f.runFinal}
}
func (f *fakeSession) SetMode(m string) { f.commands = append(f.commands, "SetMode:"+m); f.mode = m }
func (f *fakeSession) Mode() string     { return f.mode }
func (f *fakeSession) SetThinking(level string) {
	f.thinking = level
	f.commands = append(f.commands, "SetThinking:"+level)
}
func (f *fakeSession) Thinking() string { return f.thinking }
func (f *fakeSession) SetBoundary(b string) {
	f.commands = append(f.commands, "SetBoundary:"+b)
	f.boundary = b
}
func (f *fakeSession) Lang() string { return f.lang }
func (f *fakeSession) SetLang(l string) string {
	f.commands = append(f.commands, "SetLang:"+l)
	f.lang = l
	return l
}
func (f *fakeSession) Boundary() string                { return f.boundary }
func (f *fakeSession) SetPojia(on bool) bool           { f.pojia = on; return true }
func (f *fakeSession) Pojia() bool                     { return f.pojia }
func (f *fakeSession) Undo(n int) (int, error)         { return f.undoCount, f.undoErr }
func (f *fakeSession) PendingChanges() []PendingChange { return nil }
func (f *fakeSession) SnapshotUsage() (int, int64)     { return 0, 0 }
func (f *fakeSession) CleanSnapshots() (int, int64)    { return 0, 0 }
func (f *fakeSession) SnapshotError() error            { return nil }
func (f *fakeSession) RecordError() error              { return nil }
func (f *fakeSession) Sessions() []SessionInfo         { return f.sessions }
func (f *fakeSession) NewSession() error {
	f.commands = append(f.commands, "NewSession")
	return nil
}

// ClearSession（/clear，里程碑 221）。
func (f *fakeSession) ClearSession() error {
	f.commands = append(f.commands, "ClearSession")
	if f.clearErr != nil {
		return f.clearErr
	}
	f.cleared = true
	f.contextTokens = 0
	f.recentDialog = nil
	return nil
}
func (f *fakeSession) DeleteSessions(prefixes []string) ([]string, error) {
	f.commands = append(f.commands, "DeleteSessions:"+strings.Join(prefixes, ","))
	return prefixes, nil
}
func (f *fakeSession) Resume(prefix string) error { return f.resumeErr }
func (f *fakeSession) SessionID() string          { return f.sessionID }

// RecentSessions / SwitchSession（/last，里程碑 215）。
func (f *fakeSession) RecentSessions(limit int) ([]RecentSessionInfo, error) {
	if f.recentErr != nil {
		return nil, f.recentErr
	}
	out := f.recent
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeSession) SwitchSession(workspace, id string) error {
	f.commands = append(f.commands, "SwitchSession:"+workspace+"#"+id)
	f.lastSessWS, f.lastSessID = workspace, id
	if f.switchSessErr != nil {
		return f.switchSessErr
	}
	f.wsRoot = workspace
	f.sessionID = id
	return nil
}

func (f *fakeSession) ContextTokens() int { return f.contextTokens }

func (f *fakeSession) RecentDialog(limit int) []ConversationLine {
	out := f.recentDialog
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func (f *fakeSession) ExportRecords() ([]ExportRecord, error) {
	return f.exportRecords, f.exportErr
}
func (f *fakeSession) SetGoalObjective(obj string) { f.commands = append(f.commands, "SetGoal:"+obj) }
func (f *fakeSession) PojiaStats() PojiaStatsInfo  { return PojiaStatsInfo{} }

func (f *fakeSession) ModelStatus() ModelStatusInfo {
	return ModelStatusInfo{
		Current:    f.modelProv,
		Model:      f.modelName,
		BaseURL:    f.modelBaseURL,
		Choices:    f.modelChoices,
		Switchable: len(f.modelChoices) > 0,
	}
}
func (f *fakeSession) SwitchModel(name string) error {
	f.commands = append(f.commands, "SwitchModel:"+name)
	if f.switchErr != nil {
		return f.switchErr
	}
	f.modelProv = name
	return nil
}
func (f *fakeSession) SetModel(model string) error {
	f.commands = append(f.commands, "SetModel:"+model)
	if f.switchErr != nil {
		return f.switchErr
	}
	f.modelName = model
	return nil
}

func (f *fakeSession) ProviderList() []ProviderEntry { return f.providerList }
func (f *fakeSession) AddProvider(e ProviderEntry) error {
	f.commands = append(f.commands, "AddProvider:"+e.Name)
	if f.providerAddErr != nil {
		return f.providerAddErr
	}
	f.providerList = append(f.providerList, e)
	return nil
}
func (f *fakeSession) RemoveProvider(name string) error {
	f.commands = append(f.commands, "RemoveProvider:"+name)
	if f.providerRmErr != nil {
		return f.providerRmErr
	}
	return nil
}
func (f *fakeSession) FetchModels(baseURL, apiKey string) ([]string, error) {
	f.lastFetchURL = baseURL
	f.lastFetchKey = apiKey
	if f.fetchModelsErr != nil {
		return nil, f.fetchModelsErr
	}
	return f.fetchModelsResult, nil
}
func (f *fakeSession) FetchModelCaps(baseURL, apiKey string) ([]ModelCaps, error) {
	if f.fetchModelsErr != nil {
		return nil, f.fetchModelsErr
	}
	out := make([]ModelCaps, 0, len(f.fetchModelsResult))
	for _, id := range f.fetchModelsResult {
		out = append(out, ModelCaps{ID: id, ContextLimit: f.modelCaps[id]})
	}
	return out, nil
}
func (f *fakeSession) Compact(ctx context.Context) (int, int, bool, bool) {
	f.commands = append(f.commands, "Compact")
	return f.compactBefore, f.compactAfter, f.compactChanged, f.compactSummarized
}
func (f *fakeSession) SessionStats() SessionStatsInfo { return SessionStatsInfo{} }

// UploadAttachments 是 /upload 的测试桩：记录调用并把每个路径回报为"已注入文本"，
// 供 repl_cmd_test 验证命令分发/参数大小写保留/多文件处理。
func (f *fakeSession) UploadAttachments(paths []string) []UploadResult {
	f.commands = append(f.commands, "Upload:"+strings.Join(paths, ","))
	f.lastUploadPaths = append([]string(nil), paths...)
	out := make([]UploadResult, 0, len(paths))
	for _, p := range paths {
		out = append(out, UploadResult{Path: p, Name: p, Kind: "text", Size: 3, Injected: true})
	}
	return out
}

// WorkspaceInfo / WorkspaceChildren / SwitchWorkspace（T5）。
func (f *fakeSession) WorkspaceInfo() WorkspaceInfo {
	name := ""
	if f.wsRoot != "" {
		name = filepath.Base(f.wsRoot)
	}
	return WorkspaceInfo{Root: f.wsRoot, Name: name}
}
func (f *fakeSession) WorkspaceChildren() ([]WorkspaceEntry, error) {
	if f.wsListErr != nil {
		return nil, f.wsListErr
	}
	return f.wsChildren, nil
}
func (f *fakeSession) RecentWorkspaces(limit int) ([]WorkspaceEntry, error) {
	if f.recentWSErr != nil {
		return nil, f.recentWSErr
	}
	if limit > 0 && len(f.recentWS) > limit {
		return f.recentWS[:limit], nil
	}
	return f.recentWS, nil
}
func (f *fakeSession) SwitchWorkspace(path string) error {
	f.commands = append(f.commands, "SwitchWorkspace:"+path)
	f.lastSwitch = path
	if f.wsSwitchErr != nil {
		return f.wsSwitchErr
	}
	f.wsRoot = path
	return nil
}

// MCP 运行时管理（T4）。
func (f *fakeSession) MCPStatuses() []MCPStatus { return f.mcpStats }
func (f *fakeSession) MCPTools(server string) []MCPToolInfo {
	if server == "" {
		return f.mcpToolInfos
	}
	out := make([]MCPToolInfo, 0)
	for _, t := range f.mcpToolInfos {
		if t.Server == server {
			out = append(out, t)
		}
	}
	return out
}
func (f *fakeSession) MCPSetEnabled(server string, enabled bool) error {
	f.commands = append(f.commands, fmt.Sprintf("MCPSetEnabled:%s=%v", server, enabled))
	f.lastMCPEnable = server
	f.lastMCPEnabled = enabled
	return f.mcpSetErr
}

func (f *fakeSession) SetProviderDisabled(name string, disabled bool) error {
	f.commands = append(f.commands, fmt.Sprintf("SetDisabled:%s=%v", name, disabled))
	if f.disableErr != nil {
		return f.disableErr
	}
	return nil
}
func (f *fakeSession) UpdateProvider(name string, e ProviderEntry) error {
	f.commands = append(f.commands, "UpdateProvider:"+name)
	f.lastUpdateEntry = e
	if f.updateErr != nil {
		return f.updateErr
	}
	return nil
}
func (f *fakeSession) SetDefaultProvider(name string) error {
	f.commands = append(f.commands, "SetDefaultProvider:"+name)
	if f.defaultErr != nil {
		return f.defaultErr
	}
	return nil
}

func newTestREPL(s Session, input string) (*REPL, *bytes.Buffer) {
	var out bytes.Buffer
	r := New(s, "")
	r.interactive = false // 测试走整行读取（管道喂输入），不走逐键
	r.out = bufio.NewWriter(&out)
	r.in = bufio.NewReader(strings.NewReader(input))
	return r, &out
}

// 非法模式名必须被拒绝，且**不调用 SetMode**。
//
// 里程碑 89 的缺陷是"回显切换成功但实际退化"；
// 里程碑 130 的批量变异扫描发现 REPL 命令层完全没有单元测试——
// 把非法名判定改成 false，所有测试照样通过。
func TestREPLRejectsInvalidMode(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/mode badmode\n/quit\n")
	r.Loop(context.Background())

	for _, c := range fs.commands {
		if strings.HasPrefix(c, "SetMode:badmode") {
			t.Fatal("非法模式名不应调用 SetMode")
		}
	}
	if !strings.Contains(out.String(), "未知模式") {
		t.Errorf("应提示未知模式，实际输出:\n%s", out.String())
	}
}

// 合法模式名必须被接受。
func TestREPLAcceptsValidModes(t *testing.T) {
	for _, m := range []string{"plan", "yolo", "goal", "default"} {
		fs := &fakeSession{mode: "default", boundary: "workspace"}
		input := "/mode " + m + "\n/quit\n"
		if m == "goal" {
			// /mode goal 不带判据会追问，再给一句避免卡住
			input = "/mode goal\n完成标准\n/quit\n"
		}
		r, _ := newTestREPL(fs, input)
		r.Loop(context.Background())
		if fs.mode != m {
			t.Errorf("/mode %s 后模式应为 %s，实得 %s", m, m, fs.mode)
		}
	}
}

// /perm 非法值应给用法提示，不改边界。
func TestREPLRejectsInvalidBoundary(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/perm bogus\n/quit\n")
	r.Loop(context.Background())

	if fs.boundary != "workspace" {
		t.Errorf("非法边界不应改变设置，实得 %s", fs.boundary)
	}
	if !strings.Contains(out.String(), "用法") {
		t.Errorf("应给用法提示，实际输出:\n%s", out.String())
	}
}

// 未知命令不应被执行。
func TestREPLUnknownCommand(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/nosuchcommand\n/quit\n")
	r.Loop(context.Background())

	if !strings.Contains(out.String(), "未知命令") {
		t.Errorf("应提示未知命令，实际输出:\n%s", out.String())
	}
}

// REPL 的 sink 也要提示压缩（里程碑 133：两条渲染路径都曾漏掉 EvCompacted）。
func TestREPLSinkShowsCompacted(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "")
	sink := r.EventSink()
	sink(core.Event{
		Kind: core.EvCompacted,
		Text: &core.TextDelta{Delta: "一段摘要"},
	})
	r.out.Flush()

	if !strings.Contains(out.String(), "上下文已压缩") {
		t.Errorf("REPL sink 应提示压缩，实际输出: %q", out.String())
	}
	t.Logf("输出: %s", strings.TrimSpace(out.String()))
}

// 命令提示里提到的命令必须真实存在。
//
// 里程碑 144：/sessions 的提示曾写"用 /sessions <id前缀> 恢复"，
// 而实际恢复命令是 /resume——用户照着提示操作必然失败。
// 这类纯文本错误只有"当一次用户"才能发现。
func TestREPLHintsReferenceRealCommands(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		sessions: []SessionInfo{{ID: "20260101-000000-abcd", Updated: "01-01 00:00", Turns: 2}}}
	r, out := newTestREPL(fs, "/sessions\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "历史会话") {
		t.Fatalf("测试前提失效：没有列出会话，提示行不会打印。输出:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		// 找出形如 "用 /xxx ..." 的提示
		if !strings.Contains(line, "用 /") {
			continue
		}
		idx := strings.Index(line, "用 /")
		rest := line[idx+len("用 /"):]
		end := strings.IndexAny(rest, " <")
		if end < 0 {
			continue
		}
		cmd := "/" + rest[:end]

		// 第一版判据只检查"这个命令存在"，结果不通过：
		// /sessions 本身是合法命令（只是列会话），所以"用 /sessions 恢复"照样过。
		// 正确判据要看**提示要用户做什么**：说"恢复"，那就必须是 /resume。
		switch {
		case strings.Contains(line, "恢复"):
			if cmd != "/resume" {
				t.Errorf("提示说用 %q 恢复，但恢复命令是 /resume", cmd)
			}
		default:
			// 其他提示：至少得是真命令
			fs2 := &fakeSession{mode: "default", boundary: "workspace"}
			r2, out2 := newTestREPL(fs2, cmd+"\n/quit\n")
			r2.Loop(context.Background())
			if strings.Contains(stripANSI(out2.String()), "未知命令") {
				t.Errorf("提示里提到了 %q，但 REPL 不认识这个命令", cmd)
			}
		}
	}
}

// /sessions 列表要提示"可复制 id 前缀直接 /resume"（可用性缺口，模型 13 记录）。
func TestREPLSessionsShowsPrefixHint(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		sessions: []SessionInfo{{ID: "20260101-000000-abcd", Updated: "01-01 00:00", Turns: 2}}}
	r, out := newTestREPL(fs, "/sessions\n/quit\n")
	r.Loop(context.Background())
	got := stripANSI(out.String())
	if !strings.Contains(got, "/resume") {
		t.Errorf("会话列表应提示可用 /resume <前缀> 恢复，实际:\n%s", got)
	}
	if !strings.Contains(got, "前缀") {
		t.Errorf("应提示可复制前缀，实际:\n%s", got)
	}
}

// /undo 的三条分支都要能走到。
//
// 里程碑 150：fakeSession.Undo 原来固定返回 (0, nil)，
// 只覆盖"成功"一条；"没有可回滚"和"回滚失败"两条分支从没被测过。
func TestREPLUndoBranches(t *testing.T) {
	t.Run("没有可回滚", func(t *testing.T) {
		fs := &fakeSession{mode: "default", boundary: "workspace",
			undoErr: errors.New("没有可回滚的改动")}
		r, out := newTestREPL(fs, "/undo\n/quit\n")
		r.Loop(context.Background())
		got := stripANSI(out.String())
		if !strings.Contains(got, "没有可回滚的改动") {
			t.Errorf("应提示没有可回滚，实际:\n%s", got)
		}
		if strings.Contains(got, "回滚失败") {
			t.Errorf("不该报成失败（那是正常状态），实际:\n%s", got)
		}
	})

	t.Run("回滚失败", func(t *testing.T) {
		fs := &fakeSession{mode: "default", boundary: "workspace",
			undoErr: errors.New("磁盘只读")}
		r, out := newTestREPL(fs, "/undo\n/quit\n")
		r.Loop(context.Background())
		got := stripANSI(out.String())
		if !strings.Contains(got, "回滚失败") {
			t.Errorf("应报失败，实际:\n%s", got)
		}
		if !strings.Contains(got, "磁盘只读") {
			t.Errorf("应带上具体原因，实际:\n%s", got)
		}
	})

	t.Run("回滚成功", func(t *testing.T) {
		fs := &fakeSession{mode: "default", boundary: "workspace", undoCount: 3}
		r, out := newTestREPL(fs, "/undo 2\n/quit\n")
		r.Loop(context.Background())
		got := stripANSI(out.String())
		if !strings.Contains(got, "已回滚 3 个文件") {
			t.Errorf("应报回滚数，实际:\n%s", got)
		}
	})
}

// /resume 的三条分支。
func TestREPLResumeBranches(t *testing.T) {
	t.Run("缺参数", func(t *testing.T) {
		fs := &fakeSession{mode: "default", boundary: "workspace"}
		r, out := newTestREPL(fs, "/resume\n/quit\n")
		r.Loop(context.Background())
		if !strings.Contains(stripANSI(out.String()), "用法: /resume") {
			t.Errorf("应给用法提示，实际:\n%s", stripANSI(out.String()))
		}
	})

	t.Run("恢复失败", func(t *testing.T) {
		fs := &fakeSession{mode: "default", boundary: "workspace",
			resumeErr: errors.New("找不到匹配的会话")}
		r, out := newTestREPL(fs, "/resume zzzz\n/quit\n")
		r.Loop(context.Background())
		got := stripANSI(out.String())
		if !strings.Contains(got, "找不到匹配的会话") {
			t.Errorf("应显示原因，实际:\n%s", got)
		}
	})

	t.Run("恢复成功", func(t *testing.T) {
		fs := &fakeSession{mode: "default", boundary: "workspace"}
		r, out := newTestREPL(fs, "/resume 20260101\n/quit\n")
		r.Loop(context.Background())
		if !strings.Contains(stripANSI(out.String()), "已恢复会话") {
			t.Errorf("应提示已恢复，实际:\n%s", stripANSI(out.String()))
		}
	})
}

// Run 的返回值里如果有"Bash 改动提示"，REPL 必须打出来。
//
// 里程碑 167：REPL 原来写 `r.Sess.Run(ctx, text)`——丢弃返回值。
// 而提示正是拼在 res.Final 里的，于是**交互模式下完全看不到**。
//
// 这是"多路径只改一条"的第 6 次（43/92/117/122/133/135/167）。
func TestREPLShowsBashChangeNotice(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	fs.runFinal = "改好了。\n\n" + core.BashChangeHeader + "\n  · 删除 a.txt\n  · 新建 b.txt"

	r, out := newTestREPL(fs, "做点事\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, core.BashChangeHeader) {
		t.Errorf("应显示 Bash 改动提示，实际输出:\n%s", got)
	}
	if !strings.Contains(got, "删除 a.txt") {
		t.Errorf("应列出具体改动，实际输出:\n%s", got)
	}
	// 正文不应被重复打印（它已经由 sink 流式渲染过）
	if strings.Count(got, "改好了。") > 1 {
		t.Errorf("正文被重复打印了:\n%s", got)
	}
}

// 没有提示时不该凭空多打东西。
func TestREPLNoNoticeWhenAbsent(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	fs.runFinal = "改好了。"

	r, out := newTestREPL(fs, "做点事\n/quit\n")
	r.Loop(context.Background())

	if strings.Contains(stripANSI(out.String()), core.BashChangeHeader) {
		t.Error("没有改动时不该显示提示")
	}
}

// /undo 部分成功时必须显示"已回滚 N 个"，不能只说"回滚失败"。
//
// 里程碑 171：原来只要 err != nil 就走"回滚失败"分支，
// 用户以为一个文件都没恢复，实际前面几个已经改回去了。
func TestREPLUndoPartialSuccess(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		undoCount: 2, undoErr: errors.New("第 3 个文件写入失败")}
	r, out := newTestREPL(fs, "/undo 3\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "已回滚 2 个文件") {
		t.Errorf("部分成功时应说明已回滚数量，实际:\n%s", got)
	}
	if !strings.Contains(got, "第 3 个文件写入失败") {
		t.Errorf("应带上失败原因，实际:\n%s", got)
	}
	if strings.Contains(got, "回滚失败:") {
		t.Errorf("部分成功不该报成完全失败，实际:\n%s", got)
	}
}

// 完全失败（0 个）仍应报"回滚失败"。
func TestREPLUndoTotalFailure(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		undoCount: 0, undoErr: errors.New("快照目录只读")}
	r, out := newTestREPL(fs, "/undo\n/quit\n")
	r.Loop(context.Background())

	if !strings.Contains(stripANSI(out.String()), "回滚失败") {
		t.Errorf("0 个回滚时应报失败，实际:\n%s", stripANSI(out.String()))
	}
}

// /model 无参：拉当前供应商的模型列表并弹选择菜单。
func TestREPLModelShowsStatus(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelProv: "opendesign", modelName: "deepseek-v4.1-flash",
		lastFetchURL:      "https://amr/v1",
		fetchModelsResult: []string{"deepseek-chat", "deepseek-v4.1-flash"}}
	fs.modelBaseURL = "https://amr/v1"
	r, out := newTestREPL(fs, "/model\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "deepseek-v4.1-flash") {
		t.Errorf("应显示当前模型，实际:\n%s", got)
	}
	if !strings.Contains(got, "deepseek-chat") {
		t.Errorf("应列出可选的模型（来自 /models），实际:\n%s", got)
	}
	if fs.lastFetchURL != "https://amr/v1" {
		t.Errorf("应用当前供应商 base_url 拉模型列表，实际: %q", fs.lastFetchURL)
	}
}

// /model <模型名>：应调用 SetModel（只换模型，不换供应商）。
func TestREPLModelSwitches(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelProv: "opendesign", modelName: "deepseek-v4.1-flash"}
	r, out := newTestREPL(fs, "/model deepseek-chat\n/quit\n")
	r.Loop(context.Background())

	set := false
	for _, c := range fs.commands {
		if c == "SetModel:deepseek-chat" {
			set = true
		}
		if strings.HasPrefix(c, "SwitchModel:") {
			t.Errorf(" /model 不应调用 SwitchModel（那是 /provider 的事），实际命令: %v", fs.commands)
		}
	}
	if !set {
		t.Fatalf("应调用 SetModel:deepseek-chat，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已切换") {
		t.Errorf("应提示切换成功，实际:\n%s", stripANSI(out.String()))
	}
}

// /model 拉取失败时应退回手输模型名并调用 SetModel。
func TestREPLModelFetchFallback(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelProv: "opendesign", modelName: "cur-model",
		modelBaseURL:   "https://amr/v1",
		fetchModelsErr: errors.New("网络不通")}
	r, out := newTestREPL(fs, "/model\nmanual-model\n/quit\n")
	r.Loop(context.Background())

	for _, c := range fs.commands {
		if c == "SetModel:manual-model" {
			return
		}
	}
	t.Fatalf("拉取失败应退回手输并调用 SetModel:manual-model，实际命令: %v（输出:\n%s）",
		fs.commands, stripANSI(out.String()))
}

// /model 切换失败应报错，不误报成功。
func TestREPLModelSwitchError(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelProv: "opendesign", modelName: "m",
		switchErr: errors.New("缺少 API key")}
	r, out := newTestREPL(fs, "/model deepseek\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "切换模型失败") {
		t.Errorf("切换失败应报错，实际:\n%s", got)
	}
	if strings.Contains(got, "已切换") {
		t.Errorf("失败时不应报'已切换'，实际:\n%s", got)
	}
}

// /provider 无参：列出 provider，标出当前。
func TestREPLProviderList(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{
			{Name: "opendesign", Model: "deepseek-v4.1-flash", BaseURL: "https://a/v1", HasKey: true, Current: true},
			{Name: "deepseek", Model: "deepseek-chat", BaseURL: "https://api.deepseek.com/v1"},
		}}
	r, out := newTestREPL(fs, "/provider\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "opendesign") || !strings.Contains(got, "deepseek-chat") {
		t.Errorf("应列出所有 provider，实际:\n%s", got)
	}
	if !strings.Contains(got, "*") {
		t.Errorf("应标出当前 provider（*），实际:\n%s", got)
	}
	if !strings.Contains(got, "有 key") || !strings.Contains(got, "无 key") {
		t.Errorf("应显示 key 状态，实际:\n%s", got)
	}
}

// /provider add <名字>：交互问 base_url/key，然后拉模型列表（这里 fake 无列表
// → 回退手输 model）。
func TestREPLProviderAdd(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	// 顺序：base_url → api_key →（无模型列表→手输 model）
	input := "/provider add myprov\nhttps://x/v1\nsk-abc123\nmodel-x\n/quit\n"
	r, out := newTestREPL(fs, input)
	r.Loop(context.Background())

	added := false
	for _, c := range fs.commands {
		if c == "AddProvider:myprov" {
			added = true
		}
	}
	if !added {
		t.Fatalf("应调用 AddProvider:myprov，实际命令: %v", fs.commands)
	}
	got := stripANSI(out.String())
	if !strings.Contains(got, "已新增") {
		t.Errorf("应提示新增成功，实际:\n%s", got)
	}
}

// /provider add 用 @环境变量 时走 KeyEnv 而非明文。
func TestREPLProviderAddKeyEnv(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	// 顺序：base_url → @KEY →（无模型列表→手输 model）
	input := "/provider add p2\nhttps://x/v1\n@MY_KEY\nm\n/quit\n"
	r, _ := newTestREPL(fs, input)
	r.Loop(context.Background())

	// AddProvider 把 entry 追加进 providerList，检查最后一个的 KeyEnv。
	if len(fs.providerList) == 0 {
		t.Fatal("应新增一个 provider")
	}
	last := fs.providerList[len(fs.providerList)-1]
	if last.KeyEnv != "MY_KEY" {
		t.Errorf("@MY_KEY 应解析为 KeyEnv=MY_KEY，实得 %q (APIKey=%q)", last.KeyEnv, last.APIKey)
	}
	if last.APIKey != "" {
		t.Errorf("用环境变量时不应设置明文 APIKey，实得 %q", last.APIKey)
	}
}

// /provider add 缺名字应报用法。
func TestREPLProviderAddNoName(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/provider add\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(stripANSI(out.String()), "用法") {
		t.Errorf("缺名字应提示用法，实际:\n%s", stripANSI(out.String()))
	}
}

// /provider rm 成功删除。
func TestREPLProviderRemove(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "x"}, {Name: "y"}}}
	r, out := newTestREPL(fs, "/provider rm x\n/quit\n")
	r.Loop(context.Background())

	found := false
	for _, c := range fs.commands {
		if c == "RemoveProvider:x" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应调用 RemoveProvider:x，实际: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已删除") {
		t.Errorf("应提示删除成功，实际:\n%s", stripANSI(out.String()))
	}
}

// /provider 后输入编号：切换对应 provider（这就是"可选项能选"）。
func TestREPLProviderSelectByNumber(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelProv: "opendesign",
		providerList: []ProviderEntry{
			{Name: "deepseek", Model: "deepseek-chat", Current: false},
			{Name: "opendesign", Model: "m", Current: true},
		}}
	// 列表第 1 项是 deepseek → 回车后弹操作菜单；
	// deepseek 非当前，菜单第 1 项是"切换为当前" → 输入 1 切换。
	r, out := newTestREPL(fs, "/provider\n1\n1\n/quit\n")
	r.Loop(context.Background())

	switched := false
	for _, c := range fs.commands {
		if c == "SwitchModel:deepseek" {
			switched = true
		}
	}
	if !switched {
		t.Fatalf("选中 deepseek 再选切换应切换到 deepseek，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已切换") {
		t.Errorf("应提示切换成功，实际:\n%s", stripANSI(out.String()))
	}
}

// 选中 provider 后菜单里选"设为默认"→ 调用 SetDefaultProvider。
func TestREPLProviderActionSetDefault(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	// 选第 2 项 b（非当前）→ 菜单：1.切换 2.设为默认 3.禁用 4.编辑 5.删除 6.取消
	// 选 2 设为默认。
	r, out := newTestREPL(fs, "/provider\n2\n2\n/quit\n")
	r.Loop(context.Background())

	def := false
	for _, c := range fs.commands {
		if c == "SetDefaultProvider:b" {
			def = true
		}
	}
	if !def {
		t.Fatalf("选设为默认应调用 SetDefaultProvider:b，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已把") || !strings.Contains(stripANSI(out.String()), "默认") {
		t.Errorf("应提示已设为默认，实际:\n%s", stripANSI(out.String()))
	}
}

// 选中 provider 后菜单里选"删除"→ 二次确认 yes → 删除。
func TestREPLProviderActionDelete(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	// 选第 2 项 b（非当前）→ 菜单：切换(1) 禁用(2) 编辑(3) 删除(4) 取消(5)
	// 选 4 删除 → 确认 yes。
	r, out := newTestREPL(fs, "/provider\n2\n5\nyes\n/quit\n")
	r.Loop(context.Background())

	removed := false
	for _, c := range fs.commands {
		if c == "RemoveProvider:b" {
			removed = true
		}
	}
	if !removed {
		t.Fatalf("选删除应调用 RemoveProvider:b，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已删除") {
		t.Errorf("应提示删除成功，实际:\n%s", stripANSI(out.String()))
	}
}

// 选中 provider 后菜单里选"禁用"→ 调用 SetProviderDisabled(true)。
func TestREPLProviderActionDisable(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	// 选第 2 项 b（非当前）→ 菜单：切换(1) 禁用(2) 编辑(3) 删除(4) 取消(5)
	// 选 2 禁用。
	r, out := newTestREPL(fs, "/provider\n2\n3\n/quit\n")
	r.Loop(context.Background())

	disabled := false
	for _, c := range fs.commands {
		if c == "SetDisabled:b=true" {
			disabled = true
		}
	}
	if !disabled {
		t.Fatalf("选禁用应调用 SetProviderDisabled(b,true)，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已禁用") {
		t.Errorf("应提示已禁用，实际:\n%s", stripANSI(out.String()))
	}
}

// 已禁用的 provider 在菜单里显示"启用"而不是"禁用"。
func TestREPLProviderActionEnable(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b", Disabled: true}}}
	// 选第 2 项 b（已禁用、非当前）→ 菜单：切换(1) 启用(2) 编辑(3) 删除(4) 取消(5)
	r, out := newTestREPL(fs, "/provider\n2\n3\n/quit\n")
	r.Loop(context.Background())

	enabled := false
	for _, c := range fs.commands {
		if c == "SetDisabled:b=false" {
			enabled = true
		}
	}
	if !enabled {
		t.Fatalf("已禁用的项菜单应是启用并调用 SetProviderDisabled(b,false)，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已启用") {
		t.Errorf("应提示已启用，实际:\n%s", stripANSI(out.String()))
	}
}

// 编辑 provider 改 model 后，应探测该模型的上下文窗口并写入 ContextSize。
func TestREPLProviderEditProbesContextSize(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList:      []ProviderEntry{{Name: "a", Current: true, Model: "old-m", BaseURL: "https://a"}},
		fetchModelsResult: []string{"old-m", "new-m"},
		modelCaps:         map[string]int{"new-m": 1048000}}
	// 选第 1 项 a → 菜单 3 编辑 → base_url 保持 → key 保持 → model 选 3(new-m)
	r, _ := newTestREPL(fs, "/provider\n1\n3\n\n\n3\n/quit\n")
	r.Loop(context.Background())

	if fs.lastUpdateEntry.ContextSize != 1048000 {
		t.Errorf("编辑后应探测到 context=1048000 写入，实得 %d", fs.lastUpdateEntry.ContextSize)
	}
}

// 探针拿不到（网关无 caps）时 ContextSize 为 0，不影响保存。
func TestREPLProviderEditNoCapsKeepsZero(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList:      []ProviderEntry{{Name: "a", Current: true, Model: "old-m", BaseURL: "https://a"}},
		fetchModelsResult: []string{"old-m", "new-m"},
		modelCaps:         map[string]int{}} // new-m 无 caps
	r, _ := newTestREPL(fs, "/provider\n1\n3\n\n\n3\n/quit\n")
	r.Loop(context.Background())

	if fs.lastUpdateEntry.ContextSize != 0 {
		t.Errorf("无 caps 时应保持 0，实得 %d", fs.lastUpdateEntry.ContextSize)
	}
}

// 选中 provider 后选"编辑"，改 model，空回车保持其它项。
func TestREPLProviderActionEdit(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true, Model: "old-m", BaseURL: "https://a"},
			{Name: "b", Model: "b-m", BaseURL: "https://b"}}}
	// 选第 2 项 b → 菜单选 3 编辑 → base_url 空回车(保持) → model 填 new-m → key 空回车(保持)
	r, out := newTestREPL(fs, "/provider\n2\n4\n\nnew-m\n\n/quit\n")
	r.Loop(context.Background())

	updated := false
	for _, c := range fs.commands {
		if c == "UpdateProvider:b" {
			updated = true
		}
	}
	if !updated {
		t.Fatalf("编辑应调用 UpdateProvider:b，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已更新") {
		t.Errorf("应提示已更新，实际:\n%s", stripANSI(out.String()))
	}
}

// /provider 后输入无效编号：报错，不切换。
func TestREPLProviderSelectInvalid(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	r, out := newTestREPL(fs, "/provider\n99\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "无效选择") {
		t.Errorf("无效编号应报错，实际:\n%s", got)
	}
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "SwitchModel") {
			t.Errorf("无效选择不应切换，却调用 %s", c)
		}
	}
}

// /provider 列表末尾有"新增"项：列表为空时也能新增。
// 空列表 → 只有 1 个选项（新增），输入 1 → 进入 add 流程。
func TestREPLProviderAddViaMenuEmptyList(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	// 1 = 选"新增"；随后依次回答 name/base_url/key，再手输 model（fake 无列表）
	input := "/provider\n1\nnewp\nhttps://x/v1\nsk-123\nm-x\n/quit\n"
	r, out := newTestREPL(fs, input)
	r.Loop(context.Background())

	added := false
	for _, c := range fs.commands {
		if c == "AddProvider:newp" {
			added = true
		}
	}
	if !added {
		t.Fatalf("空列表选新增应进入 add 流程并新增 newp，实际命令: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "已新增") {
		t.Errorf("应提示新增成功，实际:\n%s", stripANSI(out.String()))
	}
}

// 有 2 个 provider 时，第 3 项是"新增"：输入 3 → add 流程。
func TestREPLProviderAddViaMenuWithExisting(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	// 第3项=新增；回答 name/base_url/key，再手输 model
	input := "/provider\n3\nc\nhttps://c/v1\nsk-c\nm-c\n/quit\n"
	r, _ := newTestREPL(fs, input)
	r.Loop(context.Background())

	added := false
	for _, c := range fs.commands {
		if c == "AddProvider:c" {
			added = true
		}
	}
	if !added {
		t.Fatalf("选第3项应新增 provider c，实际命令: %v", fs.commands)
	}
}

// 逐键菜单路径：注入 menuFn 选中"新增"项，验证会进入 add 流程。
// （真实 selectMenu 依赖 console，测试环境跑不到，所以用注入覆盖这条分支。）
func TestREPLProviderAddViaMenuFn(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	// 2 个 provider → opts=[a,b,+新增]，addIdx=2。注入菜单直接返回新增项。
	// 随后 add 流程从 input 读 name/url/key，再手输 model。
	input := "/provider\nz\nhttps://z/v1\nsk-z\nm-z\n/quit\n"
	r, _ := newTestREPL(fs, input)
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		// 断言最后一项确实是"新增"。
		if len(options) != 3 || !strings.Contains(options[2], "新增") {
			t.Fatalf("菜单应有 3 项且末项为新增，实得 %v", options)
		}
		return 2, true // 选中"新增"
	}
	r.Loop(context.Background())

	added := false
	for _, c := range fs.commands {
		if c == "AddProvider:z" {
			added = true
		}
	}
	if !added {
		t.Fatalf("菜单选中新增应进入 add 并新增 z，实际命令: %v", fs.commands)
	}
}

// 逐键菜单路径：注入 menuFn 选中某个 provider，再在操作菜单选"切换"。
func TestREPLProviderSwitchViaMenuFn(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true}, {Name: "b"}}}
	r, _ := newTestREPL(fs, "/provider\n/quit\n")
	call := 0
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		call++
		if call == 1 {
			return 1, true // 列表里选第 2 项 b
		}
		// 第二次是 b 的操作菜单；b 非当前 → 第 0 项是"切换为当前"。
		return 0, true
	}
	r.Loop(context.Background())

	switched := false
	for _, c := range fs.commands {
		if c == "SwitchModel:b" {
			switched = true
		}
	}
	if !switched {
		t.Fatalf("菜单选中 b 再选切换应切换到 b，实际命令: %v", fs.commands)
	}
}

// 配置 provider 时从拉取的模型列表里选，而不是手打模型名。
func TestREPLProviderAddPicksModelFromList(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		fetchModelsResult: []string{"deepseek-chat", "deepseek-reasoner", "deepseek-v4.1-flash"}}
	// 顺序：name → base_url → key → 输入编号 3 选 deepseek-v4.1-flash
	input := "/provider add p\nhttps://x/v1\nsk-k\n3\n/quit\n"
	r, out := newTestREPL(fs, input)
	r.Loop(context.Background())

	// 应把选中的模型写进 provider。
	if len(fs.providerList) == 0 {
		t.Fatalf("应新增 provider，实际:\n%s", stripANSI(out.String()))
	}
	last := fs.providerList[len(fs.providerList)-1]
	if last.Model != "deepseek-v4.1-flash" {
		t.Errorf("应选中第3项 deepseek-v4.1-flash，实得 %q", last.Model)
	}
	// 应把用户输入的 base_url 传给拉取。
	if fs.lastFetchURL != "https://x/v1" {
		t.Errorf("拉取应使用 base_url=https://x/v1，实得 %q", fs.lastFetchURL)
	}
	if fs.lastFetchKey != "sk-k" {
		t.Errorf("拉取应使用输入的 key，实得 %q", fs.lastFetchKey)
	}
}

// 模型列表拉取失败时回退手输。
func TestREPLProviderAddModelFetchFailsFallback(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		fetchModelsErr: errFake}
	// name → url → key → 手输 model
	input := "/provider add p\nhttps://x/v1\nsk-k\nmanual-model\n/quit\n"
	r, out := newTestREPL(fs, input)
	r.Loop(context.Background())

	if len(fs.providerList) == 0 {
		t.Fatalf("拉取失败应回退手输并成功新增，实际:\n%s", stripANSI(out.String()))
	}
	last := fs.providerList[len(fs.providerList)-1]
	if last.Model != "manual-model" {
		t.Errorf("应使用手输 model=manual-model，实得 %q", last.Model)
	}
	got := stripANSI(out.String())
	if !strings.Contains(got, "拉取模型列表失败") {
		t.Errorf("应提示拉取失败，实际:\n%s", got)
	}
}

var errFake = errors.New("network unreachable")

// 无参 /mode 走逐键菜单：注入 menuFn 选中某项应切换模式。
// 里程碑 188：/mode 无参改成和 /provider 一致的交互菜单。
func TestREPLModeMenuSelects(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/mode\n/quit\n")
	var seenTitle string
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		seenTitle = title
		// modeChoices = plan,default,yolo,goal → 选 2 (yolo)
		return 2, true
	}
	r.Loop(context.Background())

	if !strings.Contains(seenTitle, "选择模式") {
		t.Errorf("菜单标题应包含“选择模式”，实际: %q", seenTitle)
	}
	if fs.mode != "yolo" {
		t.Errorf("应切换到 yolo，实际 %q", fs.mode)
	}
	if !strings.Contains(out.String(), "模式已切换为 yolo") {
		t.Errorf("应提示已切换，实际输出:\n%s", out.String())
	}
}

// 无参 /mode 菜单不可用（menuFn 返回 ok=false）→ 退回数字选择。
func TestREPLModeMenuFallsBackToNumber(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	// 菜单不可用，随后输入 “1”(plan) 切换。
	r, out := newTestREPL(fs, "/mode\n1\n/quit\n")
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		return 0, false // 菜单不可用，走数字兜底
	}
	r.Loop(context.Background())

	if fs.mode != "plan" {
		t.Errorf("数字 1 应切到 plan，实际 %q", fs.mode)
	}
	if !strings.Contains(out.String(), "模式已切换为 plan") {
		t.Errorf("应提示已切换，实际输出:\n%s", out.String())
	}
}

// 无参 /mode 菜单路径选 goal：应切换并设置 awaitGoalCriteria（追问判据），
// 随后下一条消息被当作判据。这里只验证切到 goal 且提示追问。
func TestREPLModeMenuGoalAsksCriteria(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/mode\n/quit\n")
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		return 3, true // goal
	}
	r.Loop(context.Background())

	if fs.mode != "goal" {
		t.Errorf("应切到 goal，实际 %q", fs.mode)
	}
	if !r.awaitGoalCriteria {
		t.Error("切到 goal 后应置 awaitGoalCriteria 等待判据")
	}
	if !strings.Contains(out.String(), "判据") {
		t.Errorf("应提示输入判据，实际输出:\n%s", out.String())
	}
}

// /think 带参：合法值应调用 SetThinking。
func TestREPLThinkSetsLevel(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/think high\n/quit\n")
	r.Loop(context.Background())
	if fs.thinking != "high" {
		t.Errorf("thinking 应为 high，实际 %q", fs.thinking)
	}
	if !strings.Contains(out.String(), "思考深度已设为 high") {
		t.Errorf("应提示已设置，实际:\n%s", out.String())
	}
}

// /think 非法值必须拒绝，不调用 SetThinking。
func TestREPLThinkRejectsInvalid(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/think ultra\n/quit\n")
	r.Loop(context.Background())
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "SetThinking:") {
			t.Fatal("非法值不应调用 SetThinking")
		}
	}
	if !strings.Contains(out.String(), "未知思考深度") {
		t.Errorf("应提示未知思考深度，实际:\n%s", out.String())
	}
}

// /think 无参走菜单：注入 menuFn 选 medium。
func TestREPLThinkMenuSelects(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/think\n/quit\n")
	var title string
	r.menuFn = func(t string, options []string, def int) (int, bool) {
		title = t
		return 2, true // off,low,medium,high → index2 = medium
	}
	r.Loop(context.Background())
	if !strings.Contains(title, "思考深度") {
		t.Errorf("菜单标题应含思考深度，实际 %q", title)
	}
	if fs.thinking != "medium" {
		t.Errorf("应设为 medium，实际 %q", fs.thinking)
	}
	if !strings.Contains(out.String(), "思考深度已设为 medium") {
		t.Errorf("应提示已设置，实际:\n%s", out.String())
	}
}

// /think 无参菜单不可用 → 数字兜底（输入 1 = off）。
func TestREPLThinkMenuFallbackNumber(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/think\n1\n/quit\n")
	r.menuFn = func(t string, options []string, def int) (int, bool) { return 0, false }
	r.Loop(context.Background())
	if fs.thinking != "off" {
		t.Errorf("数字 1 应设为 off，实际 %q", fs.thinking)
	}
	_ = out
}

// /new 应调用 NewSession 并提示已开始新对话。
func TestREPLNewStartsNewSession(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/new\n/quit\n")
	r.Loop(context.Background())
	found := false
	for _, c := range fs.commands {
		if c == "NewSession" {
			found = true
		}
	}
	if !found {
		t.Fatal("/new 应调用 NewSession")
	}
	if !strings.Contains(out.String(), "已开始新对话") {
		t.Errorf("应提示已开始新对话，实际:\n%s", out.String())
	}
}

// /new 后上下文用量应归零（底栏 ctx 清零）。
func TestREPLNewResetsContextUsed(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, _ := newTestREPL(fs, "/new\n/quit\n")
	r.bar.ContextUsed = 9999
	r.bar.TokPerSec = 100
	r.Loop(context.Background())
	if r.bar.ContextUsed != 0 {
		t.Errorf("/new 后 ContextUsed 应为 0，实际 %d", r.bar.ContextUsed)
	}
}

// /compact 应调用 Compact 并展示 before→after。
func TestREPLCompact(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		compactBefore: 12000, compactAfter: 5000, compactChanged: true}
	r, out := newTestREPL(fs, "/compact\n/quit\n")
	r.Loop(context.Background())
	found := false
	for _, c := range fs.commands {
		if c == "Compact" {
			found = true
		}
	}
	if !found {
		t.Fatal("/compact 应调用 Compact")
	}
	if !strings.Contains(out.String(), "12000") || !strings.Contains(out.String(), "5000") {
		t.Errorf("应展示 12000 → 5000，实际:\n%s", out.String())
	}
}

// /compact 无可压内容时应提示"无需压缩"。
func TestREPLCompactNoop(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", compactChanged: false}
	r, out := newTestREPL(fs, "/compact\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "无需压缩") {
		t.Errorf("应提示无需压缩，实际:\n%s", out.String())
	}
}

// /sessions rm <前缀> 应调用 DeleteSessions 并报告删除。
func TestREPLSessionsRm(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/sessions rm abc def\n/quit\n")
	r.Loop(context.Background())
	var got string
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "DeleteSessions:") {
			got = c
		}
	}
	if got != "DeleteSessions:abc,def" {
		t.Fatalf("应删除 abc,def，实际调用 %q", got)
	}
	if !strings.Contains(out.String(), "已删除 2 个会话") {
		t.Errorf("应提示已删除，实际:\n%s", out.String())
	}
}

// /sessions rm 无参数应报用法，不调用 DeleteSessions。
func TestREPLSessionsRmNoArgs(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/sessions rm\n/quit\n")
	r.Loop(context.Background())
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "DeleteSessions:") {
			t.Fatal("无参数不应调用 DeleteSessions")
		}
	}
	if !strings.Contains(out.String(), "用法") {
		t.Errorf("应提示用法，实际:\n%s", out.String())
	}
}

// /sessions 无历史会话时提示为空。
func TestREPLSessionsEmpty(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/sessions\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(out.String(), "没有历史会话") {
		t.Errorf("空列表应提示没有历史会话，实际:\n%s", out.String())
	}
}

// 无参 /pojia 应弹菜单选开/关（不再直接 toggle）。
func TestREPLPojiaMenuSelects(t *testing.T) {
	fs := &fakeSession{pojia: false}
	r, out := newTestREPL(fs, "/pojia\n/quit\n")
	var title string
	r.menuFn = func(t string, opts []string, def int) (int, bool) {
		title = t
		return 0, true // 选第一项=开启
	}
	r.Loop(context.Background())
	if !strings.Contains(title, "破甲") {
		t.Errorf("菜单标题应含破甲，实际 %q", title)
	}
	if !fs.pojia {
		t.Errorf("/pojia 选开启后应 pojia=true")
	}
	if !strings.Contains(out.String(), "破甲: 开") {
		t.Errorf("应提示破甲开，实际:\n%s", out.String())
	}
}

// 状态栏应显示破甲开/关。
func TestStatusBarShowsPojia(t *testing.T) {
	on := renderBottomBar(statusData{Pojia: true, CacheHitPct: -1})
	if !strings.Contains(on, "破甲") {
		t.Errorf("破甲开时状态栏应含破甲，实际 %q", on)
	}
	off := renderBottomBar(statusData{Pojia: false, CacheHitPct: -1})
	if !strings.Contains(off, "破甲") {
		t.Errorf("破甲关时状态栏也应含破甲，实际 %q", off)
	}
	if on == off {
		t.Errorf("破甲开/关的状态栏文本不应相同")
	}
}

// /lang en 直接切英文并回显。
func TestREPLLangSwitch(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/lang en\n/quit\n")
	r.Loop(context.Background())
	found := false
	for _, c := range fs.commands {
		if c == "SetLang:en" {
			found = true
		}
	}
	if !found {
		t.Fatalf("/lang en 应调用 SetLang:en，实际: %v", fs.commands)
	}
	if !strings.Contains(stripANSI(out.String()), "语言已切换") {
		t.Errorf("应回显语言已切换，实际:\n%s", stripANSI(out.String()))
	}
}

// /lang 无参走逐键菜单：注入 menuFn 选 English 应切英文。
func TestREPLLangMenuSelects(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", lang: "zh"}
	r, out := newTestREPL(fs, "/lang\n/quit\n")
	var seenTitle string
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		seenTitle = title
		return 1, true // 第 2 项 = English
	}
	r.Loop(context.Background())

	if !strings.Contains(seenTitle, "界面语言") {
		t.Errorf("菜单标题应含「界面语言」，实际: %q", seenTitle)
	}
	if fs.lang != "en" {
		t.Errorf("应切到 en，实际 %q", fs.lang)
	}
	if !strings.Contains(stripANSI(out.String()), "语言已切换") {
		t.Errorf("应提示已切换，实际:\n%s", stripANSI(out.String()))
	}
}

// /lang 无参菜单不可用 → 数字兜底选 2 切英文。
func TestREPLLangMenuFallsBackToNumber(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace", lang: "zh"}
	r, out := newTestREPL(fs, "/lang\n2\n/quit\n")
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		return 0, false
	}
	r.Loop(context.Background())
	if fs.lang != "en" {
		t.Errorf("数字 2 应切英文，实际 %q（输出:\n%s）", fs.lang, stripANSI(out.String()))
	}
}

// 切英文后 helpText 与联想列表应显示英文说明。
func TestHelpAndSuggestI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	h := helpText()
	if !strings.Contains(h, "switch run mode") {
		t.Errorf("英文 helpText 应含英文说明，实际:\n%s", h)
	}
	if !strings.Contains(h, "Available commands:") {
		t.Errorf("英文表头应为 Available commands:，实际:\n%s", h)
	}
	if strings.Contains(h, "切换运行模式") {
		t.Errorf("英文 helpText 不应再含中文说明:\n%s", h)
	}
	matches, _ := commandSuggestions("/mo")
	joined := strings.Join(matches, "\n")
	if !strings.Contains(joined, "switch run mode") && !strings.Contains(joined, "view / switch") {
		t.Errorf("英文联想应含英文说明，实际:\n%s", joined)
	}
}

// 中文时 helpText 仍为中文。
func TestHelpZHDefault(t *testing.T) {
	i18n.SetLang("zh")
	h := helpText()
	if !strings.Contains(h, "可用命令") || !strings.Contains(h, "切换运行模式") {
		t.Errorf("中文 helpText 应为中文，实际:\n%s", h)
	}
}

// en 下未知命令提示应为英文。
func TestUnknownCmdI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/cc\n/quit\n")
	r.Loop(context.Background())
	got := stripANSI(out.String())
	if !strings.Contains(got, "unknown command") {
		t.Errorf("en 下未知命令应为英文，实际:\n%s", got)
	}
	if strings.Contains(got, "未知命令") {
		t.Errorf("en 下不应含中文未知命令，实际:\n%s", got)
	}
}

// zh 下未知命令仍为中文（默认）。
func TestUnknownCmdZH(t *testing.T) {
	i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/cc\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(stripANSI(out.String()), "未知命令") {
		t.Errorf("zh 下应为中文未知命令，实际:\n%s", stripANSI(out.String()))
	}
}

// en 下 /model 拉取提示与菜单标题应为英文。
func TestModelMenuI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelBaseURL:      "https://x/v1",
		fetchModelsResult: []string{"m1", "m2"}}
	r, out := newTestREPL(fs, "/model\n/quit\n")
	var seenTitle string
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		seenTitle = title
		return 0, true
	}
	r.Loop(context.Background())
	if !strings.Contains(seenTitle, "select model") {
		t.Errorf("en 下菜单标题应为英文 select model，实际: %q", seenTitle)
	}
	_ = out
}

// en 下 /provider 列表标题应为英文。
func TestProviderListI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true, Model: "m", BaseURL: "https://a"}}}
	r, out := newTestREPL(fs, "/provider\n/quit\n")
	r.menuFn = func(title string, options []string, def int) (int, bool) { return 0, false }
	r.Loop(context.Background())
	got := stripANSI(out.String())
	if !strings.Contains(got, "configured providers:") {
		t.Errorf("en 下应为 configured providers:，实际:\n%s", got)
	}
}

// en 下 /sessions 空列表、/diff 空、/undo 空、/resume 用法 应为英文。
func TestSessionsSnapshotI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/sessions\n/resume\n/diff\n/quit\n")
	r.Loop(context.Background())
	got := stripANSI(out.String())
	if !strings.Contains(got, "no session history in this workspace") {
		t.Errorf("en /sessions 空列表应为英文，实际:\n%s", got)
	}
	if !strings.Contains(got, "usage: /resume") {
		t.Errorf("en /resume 用法应为英文，实际:\n%s", got)
	}
	if !strings.Contains(got, "no file changes this session") {
		t.Errorf("en /diff 空应为英文，实际:\n%s", got)
	}
}

// en 下 provider 新增流程提示应为英文（走菜单"新增"，第一问是名字）。
func TestProviderAddI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true, Model: "m", BaseURL: "https://a"}}}
	r, out := newTestREPL(fs, "/provider\n\n/quit\n")
	// 菜单里选最后一项"新增"
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		return len(options) - 1, true
	}
	r.Loop(context.Background())
	got := stripANSI(out.String())
	if !strings.Contains(got, "new provider name") {
		t.Errorf("en 下 provider 新增名字提示应为英文，实际:\n%s", got)
	}
}

// en 下 /pojia stats、/think 提示、provider 操作菜单标题应为英文。
func TestMiscI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Current: true, Model: "m", BaseURL: "https://a"}}}
	r, out := newTestREPL(fs, "/think off\n/pojia stats\n/quit\n")
	r.Loop(context.Background())
	got := stripANSI(out.String())
	if !strings.Contains(got, "thinking depth set to") {
		t.Errorf("en /think 应为英文，实际:\n%s", got)
	}
}

// en 下 modeDesc/thinkDesc 返回英文。
func TestModeThinkDescI18n(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	if modeDesc("plan") == "" || strings.ContainsAny(modeDesc("plan"), "只读规划") {
		t.Errorf("en modeDesc(plan) 应为英文，实得 %q", modeDesc("plan"))
	}
	if strings.ContainsAny(thinkDesc("off"), "不思考") {
		t.Errorf("en thinkDesc(off) 应为英文，实得 %q", thinkDesc("off"))
	}
}

type cachedFakeSession struct {
	*fakeSession
	cached     map[string][]string
	fetchCalls int
}

func (c *cachedFakeSession) CachedModels(provider string) ([]string, bool) {
	ms := c.cached[provider]
	return ms, len(ms) > 0
}

func (c *cachedFakeSession) FetchModels(baseURL, apiKey string) ([]string, error) {
	c.fetchCalls++
	return c.fakeSession.FetchModels(baseURL, apiKey)
}

// /model 命中本地缓存时，不应再实时请求网关；/model refresh 才触发网络刷新。
func TestREPLModelUsesCacheAndRefreshesOnDemand(t *testing.T) {
	cs := &cachedFakeSession{
		fakeSession: &fakeSession{
			mode: "default", boundary: "workspace",
			modelProv: "openkodo", modelName: "m1", modelBaseURL: "https://api.openkodo.ai/v1",
			fetchModelsResult: []string{"m1", "m2", "m3-fresh"},
		},
		cached: map[string][]string{
			"openkodo": {"m1", "m2-cached"},
		},
	}

	r, _ := newTestREPL(cs, "/model\n/quit\n")
	var seenOpts []string
	r.menuFn = func(title string, options []string, def int) (int, bool) {
		seenOpts = append([]string(nil), options...)
		return 1, true // 选 m2-cached
	}
	r.Loop(context.Background())

	if cs.fetchCalls != 0 {
		t.Fatalf("命中缓存时 /model 不应请求网关，实得 fetchCalls=%d", cs.fetchCalls)
	}
	if len(seenOpts) < 3 || !strings.Contains(seenOpts[1], "m2-cached") || !strings.Contains(seenOpts[len(seenOpts)-1], "刷新模型列表") {
		t.Fatalf("菜单应包含缓存模型与刷新项，实得: %v", seenOpts)
	}
	foundSet := false
	for _, cmd := range cs.commands {
		if cmd == "SetModel:m2-cached" {
			foundSet = true
		}
	}
	if !foundSet {
		t.Fatalf("选择缓存模型后应调用 SetModel:m2-cached，实得: %v", cs.commands)
	}

	// /model refresh 显式强制刷新时才调用 FetchModels
	r2, _ := newTestREPL(cs, "/model refresh\n/quit\n")
	r2.menuFn = func(title string, options []string, def int) (int, bool) {
		return 2, true // 选 m3-fresh
	}
	r2.Loop(context.Background())
	if cs.fetchCalls != 1 {
		t.Fatalf("/model refresh 应触发 1 次 FetchModels，实得 %d", cs.fetchCalls)
	}
}
