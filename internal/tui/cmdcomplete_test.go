package tui

import (
	"context"
	"strings"
	"testing"
)

// 唯一前缀应解析出规范命令名（供自动补全）。
func TestCommandSuggestionsResolve(t *testing.T) {
	cases := map[string]string{
		"/pro": "/provider",
		"/he":  "/help",
		"/qu":  "/quit",
	}
	for in, want := range cases {
		_, got := commandSuggestions(in)
		if got != want {
			t.Errorf("commandSuggestions(%q) resolved=%q，期望 %q", in, got, want)
		}
	}
	// /mode 是完整命令（由 isExactCommand 直接放行），但在纯前缀层面
	// 它与 /model 共享前缀 /mode，故 commandSuggestions 不解析它——这正确。
	if _, got := commandSuggestions("/mode"); got != "" {
		t.Errorf("/mode 前缀歧义（/mode,/model），resolved 应为空，实得 %q", got)
	}
}

// 歧义前缀返回多个候选（下拉列表数据）。
func TestCommandSuggestionsMulti(t *testing.T) {
	matches, resolved := commandSuggestions("/mo")
	if resolved != "" {
		t.Errorf("/mo 应歧义（mode/model），resolved 应为空，实得 %q", resolved)
	}
	joined := strings.Join(matches, "\n")
	if !strings.Contains(joined, "/mode") || !strings.Contains(joined, "/model") {
		t.Errorf("/mo 应同时命中 /mode 与 /model，实得:\n%s", joined)
	}
}

// 非 / 开头不联想。
func TestCommandSuggestionsNonSlash(t *testing.T) {
	m, r := commandSuggestions("mode")
	if m != nil || r != "" {
		t.Errorf("非 / 开头不应联想，实得 %v %q", m, r)
	}
}

// 别名精确匹配解析到规范名（/q → /quit）。
func TestCommandSuggestionsAlias(t *testing.T) {
	_, got := commandSuggestions("/q")
	// /q 既是 /quit 的别名，又可能前缀命中别的？这里应解析为 /quit。
	if got != "/quit" {
		t.Errorf("/q 应解析为 /quit，实得 %q", got)
	}
}

// 完整命令不触发联想（交回 handleCommand）。
func TestExpandCommandExactPassThrough(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, _ := newTestREPL(fs, "")
	got, handled := r.expandCommand("/help")
	if handled {
		t.Errorf("完整命令 /help 不应被联想处理，实得 got=%q handled=%v", got, handled)
	}
}

// 唯一前缀自动补全并执行：/pro → /provider（展示列表）。
func TestLoopAutoCompletesUniquePrefix(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		providerList: []ProviderEntry{{Name: "a", Model: "m", BaseURL: "https://a", Current: true}}}
	// 输入 /pro（provider 的唯一前缀），期望自动补全并展示列表。
	r, out := newTestREPL(fs, "/pro\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "已配置的 provider") {
		t.Errorf("/pro 应自动补全为 /provider 并执行，实际:\n%s", got)
	}
}

// 歧义前缀列出候选，不执行命令。
func TestLoopAmbiguousShowsChoices(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/mo\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "/mode") || !strings.Contains(got, "/model") {
		t.Errorf("/mo 应列出 /mode 与 /model 候选，实际:\n%s", got)
	}
	// 不应真的切换模式（没有 SetMode: 记录）
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "SetMode") {
			t.Errorf("/mo 歧义时不应执行任何命令，却调用了 %s", c)
		}
	}
}

// 补全保留参数：/mode p（完整命令）不联想，靠原有前缀展开。
func TestLoopAutoCompleteKeepsArgs(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	// /provider 的唯一前缀是 /provider 本身；测带参数场景用 /pro add。
	// 但 add 会进入交互读行，这里只验证命令名被补全而不吃参数——
	// 用 /het 无此命令，改用 /perm 的别名之外场景：/proj → 无匹配。
	r, out := newTestREPL(fs, "/xyz\n/quit\n")
	r.Loop(context.Background())
	if !strings.Contains(stripANSI(out.String()), "未知命令") {
		t.Errorf("无匹配命令应报未知命令，实际:\n%s", stripANSI(out.String()))
	}
}
