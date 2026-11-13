package tui

import (
	"sort"
	"strings"
)

// commandSpec 是一条命令的元数据，供联想补全与帮助共用。
// Aliases 是别名（如 /q → /quit）；Help 是简短说明。
type commandSpec struct {
	Name    string
	Aliases []string
	Help    string
}

// commandRegistry 是所有可联想命令的单一事实源。
//
// 里程碑 180：新增命令时只改这里，联想与 /help 都从它派生，
// 避免"加了命令但联想列表里没有"的不一致。
var commandRegistry = []commandSpec{
	{Name: "/mode", Help: "切换运行模式（plan/default/yolo/goal）"},
	{Name: "/model", Help: "查看 / 切换 provider 与模型"},
	{Name: "/provider", Help: "查看 / 新增 / 删除供应商配置"},
	{Name: "/perm", Help: "切换文件边界（global/workspace）"},
	{Name: "/lang", Help: "切换界面语言（zh/en）"},
	{Name: "/think", Help: "设置思考深度（off/low/medium/high）"},
	{Name: "/pojia", Help: "切换破甲 / 查看注入计数"},
	{Name: "/diff", Help: "列出本会话未回滚的文件改动"},
	{Name: "/clean", Help: "清理过期快照备份（需确认）"},
	{Name: "/undo", Help: "回滚最近 n 轮文件改动"},
	{Name: "/sessions", Help: "列出历史会话"},
	{Name: "/new", Help: "开一个新对话（清空当前上下文）"},
	{Name: "/resume", Help: "恢复指定会话"},
	{Name: "/help", Aliases: []string{"/h"}, Help: "查看帮助"},
	{Name: "/quit", Aliases: []string{"/exit", "/q"}, Help: "退出"},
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
			matches = append(matches, c.Name+"  "+c.Help)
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
