package tui

import (
	"sort"
	"strings"

	"happy-agent/internal/i18n"
)

// commandSpec 是一条命令的元数据，供联想补全与帮助共用。
// Aliases 是别名（如 /q → /quit）；HelpKey 是 i18n 文案 key。
type commandSpec struct {
	Name    string
	Aliases []string
	HelpKey string
}

// help 返回当前语言下的命令说明。
func (c commandSpec) help() string { return i18n.T(c.HelpKey) }

// commandRegistry 是所有可联想命令的单一事实源。
//
// 里程碑 180：新增命令时只改这里，联想与 /help 都从它派生，
// 避免"加了命令但联想列表里没有"的不一致。
//
// i18n：Help 改为 HelpKey，运行时按 /lang 取对应语言文案。
var commandRegistry = []commandSpec{
	{Name: "/mode", HelpKey: "cmd.mode"},
	{Name: "/model", HelpKey: "cmd.model"},
	{Name: "/provider", HelpKey: "cmd.provider"},
	{Name: "/mcp", HelpKey: "cmd.mcp"},
	{Name: "/perm", HelpKey: "cmd.perm"},
	{Name: "/lang", HelpKey: "cmd.lang"},
	{Name: "/think", HelpKey: "cmd.think"},
	{Name: "/pojia", HelpKey: "cmd.pojia"},
	{Name: "/diff", HelpKey: "cmd.diff"},
	{Name: "/clean", HelpKey: "cmd.clean"},
	{Name: "/compact", HelpKey: "cmd.compact"},
	{Name: "/undo", HelpKey: "cmd.undo"},
	{Name: "/sessions", HelpKey: "cmd.sessions"},
	{Name: "/new", HelpKey: "cmd.new"},
	{Name: "/resume", HelpKey: "cmd.resume"},
	{Name: "/cd", HelpKey: "cmd.cd"},
	{Name: "/workspace", HelpKey: "cmd.workspace"},
	{Name: "/upload", HelpKey: "cmd.upload"},
	{Name: "/help", Aliases: []string{"/h"}, HelpKey: "cmd.help"},
	{Name: "/quit", Aliases: []string{"/exit", "/q"}, HelpKey: "cmd.quit"},
}

// commandSuggestions 返回以 prefix 开头的命令（含别名命中）。
//
// 返回 (matches, resolved)：
//   - resolved 非空表示 prefix 恰好唯一命中某个命令名（可用于自动补全），
//     值为规范命令名；
//   - matches 是用于"下拉列表"展示的候选项（按名字排序，去重）。
//
// 判定只按"命令名或别名的前缀"。prefix 必须以 '/' 开头才联想。
func commandSuggestions(prefix string) (matches []string, resolved string) {
	if !strings.HasPrefix(prefix, "/") {
		return nil, ""
	}
	seen := map[string]bool{}
	for _, c := range commandRegistry {
		names := append([]string{c.Name}, c.Aliases...)
		hit := false
		for _, n := range names {
			if strings.HasPrefix(n, prefix) {
				hit = true
			}
		}
		if hit && !seen[c.Name] {
			seen[c.Name] = true
			matches = append(matches, c.Name+"  "+c.help())
		}
	}
	sort.Strings(matches)
	// 唯一精确前缀（按规范名判断）：只有一个命令的规范名以 prefix 开头。
	var names []string
	for _, c := range commandRegistry {
		if strings.HasPrefix(c.Name, prefix) {
			names = append(names, c.Name)
		}
	}
	if len(names) == 1 {
		resolved = names[0]
	} else if len(names) == 0 {
		// 前缀只命中别名？例如 "/q" 精确等于别名。别名精确匹配直接返回规范名。
		for _, c := range commandRegistry {
			for _, a := range c.Aliases {
				if a == prefix {
					resolved = c.Name
				}
			}
		}
	}
	return matches, resolved
}
