package tui

import (
	"sort"
	"strings"
)

// completionState 描述当前输入下的补全状态（纯数据，便于测试）。
type completionState struct {
	Candidates []string // 候选命令（每行 "命令  说明"），空表示不补全
	Prefix     string   // 当前正在补全的前缀（以 / 开头）
	Resolved   string   // 唯一可补全的规范命令名；空表示需要展示列表
	Active     bool     // 是否处于补全场景（以 / 开头且尚未输入空格）
}

// computeCompletion 根据当前输入行计算补全候选。
//
// 规则（里程碑 181 / 214）：
//   - 只有整行以 '/' 开头、且还不含空格时，才进入补全场景
//     （即用户还在敲命令名，没开始敲参数）。
//   - 该场景下给出所有以输入为前缀的**规范命令名**候选（别名不参与，见
//     commandSuggestions）；Resolved 非空表示该前缀唯一命中，可直接补全。
//   - 一旦出现空格（开始敲参数）或不是 '/' 开头，候选清空。
//
// 这是逐键联想的"大脑"，与终端无关，可完整单测。
func computeCompletion(input string) completionState {
	if !strings.HasPrefix(input, "/") {
		return completionState{}
	}
	if strings.ContainsAny(input, " \t") {
		return completionState{} // 已在敲参数，不再联想命令名
	}
	matches, resolved := commandSuggestions(input)
	return completionState{
		Candidates: matches,
		Prefix:     input,
		Resolved:   resolved,
		Active:     true,
	}
}

// tabComplete 返回按 Tab 后应该写进输入行的命令名；"" 表示这次 Tab 无法
// 唯一补全（调用方保持输入不变，候选列表照旧展示，用户可 ↑↓ 选）。
//
// 里程碑 214：三级判定，先看"唯一命中"，再看"公共前缀真的变长了"。
// 之前只看候选数量与公共前缀，于是 "/ex"（旧逻辑里还命中别名 /exit →
// /quit）的公共前缀塌成 "/"，Tab 就成了空操作。
func tabComplete(cs completionState) string {
	if !cs.Active {
		return ""
	}
	if cs.Resolved != "" {
		return cs.Resolved
	}
	if len(cs.Candidates) == 1 {
		return cmdName(cs.Candidates[0])
	}
	// 多候选：只有公共前缀比当前输入更长才值得补（/mod → /mode）。
	if pre := commonPrefix(cs.Candidates); len(pre) > len(cs.Prefix) {
		return pre
	}
	return ""
}

// cmdName 从 "命令  说明" 里取出命令名（补全/选择都只用名字部分）。
//
// 里程碑 214：原来住在 interactive_reader_windows.go 里，但 completion.go 的
// 纯逻辑（commonPrefix/tabComplete）也要用；挪到这里，非 Windows 也能编译。
func cmdName(cand string) string {
	if idx := strings.Index(cand, "  "); idx >= 0 {
		return cand[:idx]
	}
	if idx := strings.Index(cand, " "); idx >= 0 {
		return cand[:idx]
	}
	return cand
}

// commonPrefix 返回一组候选的公共前缀（用于 Tab 一键补全到最长公共前缀）。
// 候选形如 "/mode  说明"，这里只取命令名部分算公共前缀。
func commonPrefix(cands []string) string {
	if len(cands) == 0 {
		return ""
	}
	names := make([]string, len(cands))
	for i, c := range cands {
		names[i] = cmdName(c)
	}
	pre := names[0]
	for _, n := range names[1:] {
		for !strings.HasPrefix(n, pre) {
			pre = pre[:len(pre)-1]
			if pre == "" {
				return ""
			}
		}
	}
	return pre
}

// sortedUnique 去重并排序，保留稳定输出。
func sortedUnique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
