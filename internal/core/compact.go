package core

import (
	"fmt"
	"strings"
)

// Compactor 负责在上下文超限时压缩历史（docs/04 §3）。
type Compactor struct {
	// KeepRecentTurns 压缩时保留的最近轮数（仅作兜底；主策略已改为按 token 预算保留）。
	KeepRecentTurns int
	// MicroKeepReads 保留最近多少条 Read 结果不被丢弃。
	MicroKeepReads int
	// RetainRatio 是保留尾部的 token 预算比例（相对可用预算）。
	// 参照 DSH：默认保留最近 16% 的原文（按 token，而非按轮数）。
	// 0 表示退化为按 KeepRecentTurns 轮数保留（旧行为）。
	RetainRatio float64
}

// NewCompactor 创建压缩器。
func NewCompactor() *Compactor {
	return &Compactor{KeepRecentTurns: 3, MicroKeepReads: 3, RetainRatio: 0.16}
}

// keepFromByTokens 从尾部往前累加 token，返回"从该下标起逐字保留"的边界下标。
// retainTokens<=0 时退化为按 KeepRecentTurns 轮数（旧行为），兼容纯轮数调用。
//
// 返回的边界随后会被 toolPairingBalancedBeforeIndex 再往前退，保证不切断
// 一个 step 的 tool_call/tool_result 配对——这替代了"压完靠 Sanitize 事后修复"
// 的做法（Sanitize 会整条丢弃孤立消息，丢信息）。
func (c *Compactor) keepFromByTokens(msgs []Message, retainTokens int) int {
	if retainTokens <= 0 {
		// 退化：按轮数找边界（保持旧语义）。
		// 返回"最近 KeepRecentTurns 轮起点"；轮次不足时返回 len（表示全部可裁）。
		userSeen := 0
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == RoleUser && !msgs[i].Meta.Synthetic {
				userSeen++
				if userSeen > c.KeepRecentTurns {
					return i + 1
				}
			}
		}
		return len(msgs)
	}
	accumulated := 0
	keepFrom := len(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		accumulated += estimateMessage(msgs[i], 1.0)
		keepFrom = i
		if accumulated >= retainTokens {
			break
		}
	}
	return keepFrom
}

// toolPairingBalancedBeforeIndex 判断在 msgs[idx] 处切分是否"平衡"：
// idx 之前的所有 tool 结果都能找到对应 assistant 调用，且 idx 处不会留下
// 悬空的 tool_call/result 配对。参考 DSH toolPairingBalancedBefore。
//
// 简化实现：从 idx 往前扫，若 idx 后紧跟的是 tool 消息，则 idx 必须落在其
// 所属 assistant（带 tool_calls）之前——即不能把 assistant(tool_call) 留在尾部
// 之外、却把它的 tool 结果留在尾部之内。做法：若 msgs[idx] 是 tool 消息，
// 往前退到发起它的 assistant 之前。
func toolPairingBalancedBeforeIndex(msgs []Message, idx int) bool {
	if idx <= 0 || idx >= len(msgs) {
		return true
	}
	// 若边界正好落在一条 tool 消息上，说明尾部以 tool 开头却没有对应 assistant，
	// 不平衡，需继续往前退。
	return msgs[idx].Role != RoleTool
}

// MicroCompact 做确定性裁剪，不消耗模型调用（docs/04 §3.2）。
// 返回裁剪后的历史与是否产生了实际裁剪。
//
// retainTokens（可选）是"保留尾部"的 token 预算；给出时按 token 保留近端原文，
// 并把切分边界向后推到 tool 配对平衡处（不切断一个 step 的 call/result）。
// 省略时退化为按 KeepRecentTurns 轮数保留（旧行为，供既有测试/调用）。
func (c *Compactor) MicroCompact(msgs []Message, targetTokens int, retainTokens ...int) ([]Message, bool) {
	if len(msgs) == 0 {
		return msgs, false
	}
	out := make([]Message, len(msgs))
	copy(out, msgs)

	// 计算"逐字保留尾部"的边界：优先按 token 预算，退化按轮数。
	retain := 0
	if len(retainTokens) > 0 {
		retain = retainTokens[0]
	}
	keepFrom := c.keepFromByTokens(out, retain)
	// 边界落在 tool 消息上说明会切断配对，继续往前退。
	for keepFrom > 0 && !toolPairingBalancedBeforeIndex(out, keepFrom) {
		keepFrom--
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
