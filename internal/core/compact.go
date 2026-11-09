package core

import (
	"fmt"
	"strings"
)

// Compactor 负责在上下文超限时压缩历史（docs/04 §3）。
type Compactor struct {
	// KeepRecentTurns 压缩时保留的最近轮数。
	KeepRecentTurns int
	// MicroKeepReads 保留最近多少条 Read 结果不被丢弃。
	MicroKeepReads int
}

// NewCompactor 创建压缩器。
func NewCompactor() *Compactor {
	return &Compactor{KeepRecentTurns: 3, MicroKeepReads: 3}
}

// MicroCompact 做确定性裁剪，不消耗模型调用（docs/04 §3.2）。
// 返回裁剪后的历史与是否产生了实际裁剪。
func (c *Compactor) MicroCompact(msgs []Message, targetTokens int) ([]Message, bool) {
	if len(msgs) == 0 {
		return msgs, false
	}
	out := make([]Message, len(msgs))
	copy(out, msgs)

	// 找最后一条 user 消息的位置作为"最近轮次"边界
	keepFrom := len(out)
	userSeen := 0
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Role == RoleUser {
			userSeen++
			if userSeen > c.KeepRecentTurns {
				keepFrom = i + 1
				break
			}
		}
	}
	if keepFrom > len(out) {
		keepFrom = len(out)
	}

	changed := false
	tokens := tokensOf(out)
	if tokens <= targetTokens {
		return out, false
	}

	// 策略 1：丢弃较旧的 Read 结果（收益最大）
	readIdx := []int{}
	for i := 0; i < keepFrom; i++ {
		m := out[i]
		if m.Role == RoleTool && m.ToolResult != nil && !m.ToolResult.IsError {
			if looksLikeRead(m.ToolResult.Content) {
				readIdx = append(readIdx, i)
			}
		}
	}
	dropCount := len(readIdx) - c.MicroKeepReads
	for _, idx := range readIdx {
		if dropCount <= 0 {
			break
		}
		orig := out[idx].ToolResult.Content
		lines := strings.Count(orig, "\n")
		out[idx].ToolResult.Content = fmt.Sprintf("[文件内容已省略，原 %d 行]", lines)
		out[idx].Meta.Synthetic = true
		dropCount--
		changed = true
	}

	// 策略 2：折叠旧的 Bash 输出
	// 维护增量 token 计数，避免每轮调用 tokensOf（否则是 O(n²)）。
	curTokens := tokensOf(out)

	// 策略 2.5（M4）：合并连续重复的失败结果，只留最后一次。
	//
	// 场景：模型连续重试同一条失败命令（同样的报错刷 5 遍），
	// 保留最后一次足够，前面的纯属噪声。
	curTokens += dropRepeatedFailures(out, keepFrom)

	// 策略 2.6（M3）：删除同一 Grep/Glob 重复调用的旧结果。
	//
	// 场景：模型对同一个 pattern 反复 Grep（改了其它文件后重查），
	// 旧结果已经过时，留着既占 token 又可能误导。
	curTokens += dropStaleSearchResults(out, keepFrom)

	for i := 0; i < keepFrom; i++ {
		if curTokens <= targetTokens {
			break
		}
		m := &out[i]
		if m.Role == RoleTool && m.ToolResult != nil && !m.ToolResult.IsError && !m.Meta.Synthetic {
			lines := strings.Split(m.ToolResult.Content, "\n")
			if len(lines) > 30 {
				before := estimateMessage(*m, 1.0)
				m.ToolResult.Content = strings.Join(lines[:5], "\n") + "\n...\n" + strings.Join(lines[len(lines)-10:], "\n")
				m.Meta.Synthetic = true
				curTokens += estimateMessage(*m, 1.0) - before
				changed = true
			}
		}
	}

	// 策略 3：仍超预算则丢弃最旧的消息（保底，防止无 tool 结果时压缩失效）
	if curTokens > targetTokens && keepFrom > 0 {
		for i := 0; i < keepFrom && curTokens > targetTokens; i++ {
			// 不删 user 消息，避免丢失任务意图；优先删较早的 assistant 与 tool
			if out[i].Role == RoleUser {
				continue
			}
			before := estimateMessage(out[i], 1.0)
			out[i].Text = ""
			if out[i].ToolResult != nil {
				out[i].ToolResult.Content = "[已省略]"
				out[i].ToolResult.IsError = false
			}
			out[i].Meta.Synthetic = true
			out[i].Meta.Dropped = true
			curTokens += estimateMessage(out[i], 1.0) - before
			changed = true
		}
	}

	// 移除被标记为丢弃且已空的消息
	final := make([]Message, 0, len(out))
	for _, m := range out {
		if m.Meta.Dropped && strings.TrimSpace(m.Text) == "" && m.ToolResult == nil {
			continue
		}
		final = append(final, m)
	}
	return final, changed
}

// NeedsCompact 判断是否需要压缩。
func (c *Compactor) NeedsCompact(msgs []Message, budget int) bool {
	return tokensOf(msgs) >= int(float64(budget)*0.80) // docs/04 §1 阈值 80%
}

// Sanitize 修复消息序列的合法性（docs/04 §3.5）。
// 关键不变量：每个 tool_call 必须有对应的 tool_result，且 tool 消息必须紧跟在 assistant 后。
func Sanitize(msgs []Message) []Message {
	var out []Message
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		switch m.Role {
		case RoleTool:
			// 只有当前面紧跟带 tool_calls 的 assistant，且 callID 匹配时才保留
			if len(out) > 0 {
				prev := out[len(out)-1]
				if prev.Role == RoleAssistant && len(prev.ToolCalls) > 0 && m.ToolResult != nil {
					if hasCall(prev.ToolCalls, m.ToolResult.CallID) {
						out = append(out, m)
						continue
					}
				}
				// 前一条已经是 tool 结果，继续检查它所属的 assistant
				if prev.Role == RoleTool {
					if j := findOwner(out, m.ToolResult); j >= 0 {
						out = append(out, m)
						continue
					}
				}
			}
			// 孤立的 tool 消息：丢弃
			continue
		case RoleAssistant:
			// 若 assistant 带 tool_calls 但后面没有对应的 tool 结果，则移除这些 tool_calls
			if len(m.ToolCalls) > 0 {
				kept := m.ToolCalls
				var valid []ToolCall
				for _, tc := range kept {
					if hasResultAfter(msgs, i, tc.ID) {
						valid = append(valid, tc)
					}
				}
				if len(valid) == 0 {
					m.ToolCalls = nil
					if strings.TrimSpace(m.Text) == "" {
						continue // 空 assistant 且无工具调用，丢弃
					}
				} else {
					m.ToolCalls = valid
				}
			}
			// 避免连续两条 assistant
			if len(out) > 0 && out[len(out)-1].Role == RoleAssistant {
				out[len(out)-1].Text += "\n" + m.Text
				continue
			}
			out = append(out, m)
		default:
			out = append(out, m)
		}
	}
	return out
}

func hasCall(calls []ToolCall, id string) bool {
	for _, c := range calls {
		if c.ID == id {
			return true
		}
	}
	return false
}

// findOwner 向前找到拥有该 tool result 的 assistant。
func findOwner(prior []Message, tr *ToolResult) int {
	for i := len(prior) - 1; i >= 0; i-- {
		if prior[i].Role == RoleAssistant && hasCall(prior[i].ToolCalls, tr.CallID) {
			return i
		}
		if prior[i].Role == RoleUser {
			return -1
		}
	}
	return -1
}

// hasResultAfter 判断 assistant 之后是否有该 call 的结果。
func hasResultAfter(msgs []Message, from int, callID string) bool {
	for j := from + 1; j < len(msgs); j++ {
		if msgs[j].Role == RoleTool && msgs[j].ToolResult != nil && msgs[j].ToolResult.CallID == callID {
			return true
		}
		if msgs[j].Role == RoleAssistant {
			return false
		}
	}
	return false
}

// looksLikeRead 粗略识别 Read 工具的结果（行号格式 6 位 + →）。
func looksLikeRead(content string) bool {
	if len(content) < 10 {
		return false
	}
	if idx := strings.Index(content, "→"); idx > 0 && idx <= 8 {
		return true
	}
	return false
}

func tokensOf(msgs []Message) int {
	n := 0
	for _, m := range msgs {
		n += estimateMessage(m, 1.0)
	}
	return n
}

// dropRepeatedFailures 合并"连续且完全相同"的失败结果，只保留最后一条
// （docs/04 M4）。返回节省的 token 估算。
func dropRepeatedFailures(msgs []Message, limit int) int {
	if limit > len(msgs) {
		limit = len(msgs)
	}
	saved := 0
	seen := map[string]int{} // 错误内容 → 最后一次出现的下标
	for i := 0; i < limit; i++ {
		m := msgs[i]
		if m.Role != RoleTool || m.ToolResult == nil || !m.ToolResult.IsError {
			continue
		}
		if m.ToolResult.Content == "" {
			continue
		}
		if prev, dup := seen[m.ToolResult.Content]; dup {
			// 同一错误又出现了：省略更早那条
			if msgs[prev].ToolResult != nil &&
				msgs[prev].ToolResult.Content == m.ToolResult.Content {
				saved += estimateText(msgs[prev].ToolResult.Content)
				msgs[prev].ToolResult.Content = "[重复的错误已省略]"
				msgs[prev].Meta.Synthetic = true
			}
		}
		seen[m.ToolResult.Content] = i
	}
	return saved
}

// dropStaleSearchResults 删除同一 Grep/Glob 重复调用的旧结果（docs/04 M3）。
//
// 识别方式：tool 结果的 CallID 回溯到 assistant 的 ToolCalls，
// 取 (工具名, 参数) 作为签名；同签名只保留最后一次。
func dropStaleSearchResults(msgs []Message, limit int) int {
	// 建 callID → (name, args)
	type sig struct{ name, args string }
	callSig := map[string]sig{}
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			callSig[tc.ID] = sig{name: tc.Name, args: string(tc.Args)}
		}
	}

	// 找每个签名最后一次出现的位置
	lastSeen := map[sig]int{}
	for i := 0; i < limit && i < len(msgs); i++ {
		m := msgs[i]
		if m.Role != RoleTool || m.ToolResult == nil {
			continue
		}
		s, ok := callSig[m.ToolResult.CallID]
		if !ok || (s.name != "Grep" && s.name != "Glob") {
			continue
		}
		lastSeen[s] = i
	}

	saved := 0
	for i := 0; i < limit && i < len(msgs); i++ {
		m := msgs[i]
		if m.Role != RoleTool || m.ToolResult == nil {
			continue
		}
		s, ok := callSig[m.ToolResult.CallID]
		if !ok || (s.name != "Grep" && s.name != "Glob") {
			continue
		}
		if lastSeen[s] == i {
			continue // 最后一次，保留
		}
		if m.ToolResult.Content == "" || m.ToolResult.Content == "[更早的同参数搜索结果已省略]" {
			continue
		}
		saved += estimateText(m.ToolResult.Content)
		msgs[i].ToolResult.Content = "[更早的同参数搜索结果已省略]"
		msgs[i].Meta.Synthetic = true
	}
	return saved
}
