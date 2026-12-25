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
	{Name: "/notify", HelpKey: "cmd.notify"},
	{Name: "/think", HelpKey: "cmd.think"},
	{Name: "/pojia", HelpKey: "cmd.pojia"},
	{Name: "/diff", HelpKey: "cmd.diff"},
	{Name: "/clean", HelpKey: "cmd.clean"},
	{Name: "/compact", HelpKey: "cmd.compact"},
	{Name: "/undo", HelpKey: "cmd.undo"},
	{Name: "/sessions", HelpKey: "cmd.sessions"},
	{Name: "/trash", HelpKey: "cmd.trash"},
	{Name: "/new", HelpKey: "cmd.new"},
	{Name: "/clear", HelpKey: "cmd.clear"},
	{Name: "/resume", HelpKey: "cmd.resume"},
	{Name: "/last", HelpKey: "cmd.last"},
	{Name: "/export", HelpKey: "cmd.export"},
	{Name: "/cd", HelpKey: "cmd.cd"},
	{Name: "/workspace", HelpKey: "cmd.workspace"},
	{Name: "/upload", HelpKey: "cmd.upload"},
	{Name: "/help", Aliases: []string{"/h"}, HelpKey: "cmd.help"},
	{Name: "/quit", Aliases: []string{"/exit", "/q"}, HelpKey: "cmd.quit"},
}

// commandSuggestions 返回以 prefix 开头的命令（**只匹配规范命令名，不匹配别名**）。
//
// 返回 (matches, resolved)：
//   - resolved 非空表示 prefix 恰好唯一命中某个命令名（可用于自动补全），
//     值为规范命令名；
//   - matches 是用于"下拉列表"展示的候选项（按名字排序）。
//
// 里程碑 214：别名不再参与前缀联想。
//
// 之前 /quit 的别名 /exit 也参与匹配，用户敲 "/ex" 时同时命中 /export 与 /quit；
// 两者的公共前缀塌到 "/"，Tab 变成空操作——表现就是"按 Tab 补不出来"，候选里还
// 冒出一个毫不相关的 /quit。别名现在只剩两种用途：
//   - 精确命中可直接执行（/q、/exit、/h，见 isExactCommand）；
//   - 精确等于别名时解析成规范名（/exit → /quit），供 expandCommand 使用。
//
// prefix 必须以 '/' 开头才联想。
func commandSuggestions(prefix string) (matches []string, resolved string) {
	if !strings.HasPrefix(prefix, "/") {
		return nil, ""
	}
	var names []string
	for _, c := range commandRegistry {
		if strings.HasPrefix(c.Name, prefix) {
			names = append(names, c.Name)
			matches = append(matches, c.Name+"  "+c.help())
		}
	}
	sort.Strings(matches)
	// 唯一精确前缀（按规范名判断）：只有一个命令的规范名以 prefix 开头。
	if len(names) == 1 {
		resolved = names[0]
	} else if len(names) == 0 {
		// 前缀没命中任何规范名：只有"精确等于某个别名"才解析到规范名。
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
