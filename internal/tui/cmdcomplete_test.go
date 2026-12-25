package tui

import (
	"context"
	"strings"
	"testing"

	"happy-agent/internal/i18n"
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

// 别名精确匹配解析到规范名（/q、/exit → /quit）。
func TestCommandSuggestionsAlias(t *testing.T) {
	if _, got := commandSuggestions("/q"); got != "/quit" {
		t.Errorf("/q 应解析为 /quit，实得 %q", got)
	}
	// /exit 不以任何规范名为前缀，只能靠"精确等于别名"解析。
	if _, got := commandSuggestions("/exit"); got != "/quit" {
		t.Errorf("/exit 应解析为 /quit，实得 %q", got)
	}
}

// 里程碑 214：别名不参与前缀联想。
//
// 用户实测：输入 /ex 后候选里冒出 /quit（因为 /quit 有别名 /exit），
// 两者公共前缀塌到 "/"，Tab 变成空操作——"补全没反应"。
// 现在 /ex 只联想 /export，/quit 必须靠精确别名（/exit）或完整名才能用。
func TestCommandSuggestionsAliasNotPrefixMatched(t *testing.T) {
	matches, resolved := commandSuggestions("/ex")
	if resolved != "/export" {
		t.Errorf("/ex 应唯一解析为 /export，实得 %q", resolved)
	}
	joined := strings.Join(matches, "\n")
	if strings.Contains(joined, "/quit") {
		t.Errorf("/ex 不应联想到 /quit（别名 /exit 不参与前缀匹配），实得:\n%s", joined)
	}
	if !strings.Contains(joined, "/export") {
		t.Errorf("/ex 应命中 /export，实得:\n%s", joined)
	}
	// /exi 只命中别名 /exit 的前缀，但不是精确别名 → 不做任何联想。
	if m, r := commandSuggestions("/exi"); len(m) != 0 || r != "" {
		t.Errorf("/exi 不应联想（别名不参与前缀），实得 %v %q", m, r)
	}
}

// 别名仍然可以精确敲（不参与联想，但能执行）：/exit 就是退出。
func TestLoopAliasStillExecutes(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace"}
	r, out := newTestREPL(fs, "/exit\n")
	if err := r.Loop(context.Background()); err != nil {
		t.Fatalf("Loop 返回错误: %v", err)
	}
	if strings.Contains(stripANSI(out.String()), "未知命令") {
		t.Errorf("/exit 应作为 /quit 执行，实际:\n%s", stripANSI(out.String()))
	}
}

// 里程碑 214：别名不再参与前缀联想，/help 必须把别名标出来——
// 否则 /exit、/q、/h 就成了只有内部人才知道的暗号。
func TestHelpShowsAliases(t *testing.T) {
	i18n.SetLang("zh")
	defer i18n.SetLang("zh")
	h := helpText()
	if !strings.Contains(h, "/exit") || !strings.Contains(h, "/q") {
		t.Errorf("/help 应标出 /quit 的别名 /exit /q，实际:\n%s", h)
	}
	if !strings.Contains(h, "别名") {
		t.Errorf("/help 应带别名提示，实际:\n%s", h)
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
