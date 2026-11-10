package tui

import (
	"sort"
	"strings"
)

// completionState 描述当前输入下的补全状态（纯数据，便于测试）。
type completionState struct {
	Candidates []string // 候选命令（每行 "命令  说明"），空表示不补全
	Prefix     string   // 当前正在补全的前缀（以 / 开头）
	Active     bool     // 是否处于补全场景（以 / 开头且尚未输入空格）
}

// computeCompletion 根据当前输入行计算补全候选。
//
// 规则（里程磑 181）：
//   - 只有整行以 '/' 开头、且还不含空格时，才进入补全场景
//     （即用户还在敲命令名，没开始敲参数）。
//   - 该场景下给出所有以输入为前缀的命令候选。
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
	matches, _ := commandSuggestions(input)
	if len(matches) == 0 {
		return completionState{Active: true, Prefix: input}
	}
	return completionState{Candidates: matches, Prefix: input, Active: true}
}

// commonPrefix 返回一组候选的公共前缀（用于 Tab 一键补全到最长公共前缀）。
// 候选形如 "/mode  说明"，这里只取命令名部分算公共前缀。
func commonPrefix(cands []string) string {
	if len(cands) == 0 {
		return ""
	}
	names := make([]string, len(cands))
	for i, c := range cands {
		if idx := strings.Index(c, " "); idx >= 0 {
			names[i] = c[:idx]
		} else {
			names[i] = c
		}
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
