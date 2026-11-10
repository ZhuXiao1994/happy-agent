package core

import "strings"

// toolNames 返回当前可用的工具名（排序后，便于稳定输出）。
//
// 用途：模型调了不存在的工具时，把可选项直接告诉它（里程碑 149）。
func (s *Session) toolNames() []string {
	specs := s.cfg.Tools.Specs()
	names := make([]string, 0, len(specs))
	for _, sp := range specs {
		names = append(names, sp.Name)
	}
	// 简单插入排序，工具数很少（< 20），不需要 sort 包
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return names
}

// closestName 在候选里找与目标最接近的一个（不区分大小写的完全匹配优先，
// 其次是编辑距离 ≤ 2 的）。
//
// 为什么需要：模型最常犯的错是**大小写不匹配**（`read` vs `Read`），
// 其次是漏字母（`Greb` vs `Grep`）。直接指出最接近的那个，比让它再猜一轮划算。
func closestName(target string, candidates []string) string {
	if len(candidates) == 0 {
		return ""
	}
	low := strings.ToLower(target)
	// 1. 忽略大小写完全相同
	for _, c := range candidates {
		if strings.ToLower(c) == low {
			return c
		}
	}
	// 2. 编辑距离最小的（阈值 2，避免给出毫不相干的建议）
	best, bestDist := "", 3
	for _, c := range candidates {
		d := editDistance(low, strings.ToLower(c))
		if d < bestDist {
			best, bestDist = c, d
		}
	}
	return best
}

// editDistance 是 Levenshtein 距离（只用于短字符串，无需优化）。
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}
