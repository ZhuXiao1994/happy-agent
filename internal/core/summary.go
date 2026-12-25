package core

import (
	"context"
	"fmt"
	"strings"
)

// 摘要提示词（docs/04 §3.3）：格式固定，不允许自由发挥。
const compactPrompt = `Summarize the conversation above into a structured handoff note.
Use EXACTLY this format, no other text:

## Goal
<what the user is trying to accomplish, 1-2 sentences>

## Work completed
<bullet list of concrete changes made, with file paths and what changed>

## Files touched
<bullet list: path — current state / what it contains now>

## Decisions made
<bullet list of design decisions and the reason, if any>

## Open problems
<bullet list of what is broken / unfinished / uncertain>

## Next step
<the single next action>

Constraints:
- Be concrete. Include exact file paths, function names, error messages.
- Do not invent information not present in the conversation.
- Do not include file contents.`

// Summarizer 是压缩用的模型调用（通常用便宜模型，docs/04 §3.4）。
type Summarizer struct {
	Model     Model
	MaxTokens int
}

// Summarize 把历史压成交接摘要（第二级压缩）。
// previous 是上一次的摘要（用于累积，避免信息衰减，docs/04 §3.6）。
func (s *Summarizer) Summarize(ctx context.Context, previous string, msgs []Message) (string, error) {
	text, _, _, err := s.SummarizeWithUsage(ctx, previous, msgs)
	return text, err
}

// SummarizeWithUsage 执行摘要并返回已确认的模型 token 用量（P1-04）。
// 即使摘要中途失败或产出为空，只要底层返回过 usage，仍原样带回，确保成本账本不漏记。
// hasUsage 为 false 表示供应商未提供 usage，调用方应视为未知而非 0。
func (s *Summarizer) SummarizeWithUsage(ctx context.Context, previous string, msgs []Message) (string, Usage, bool, error) {
	if s.Model == nil {
		return "", Usage{}, false, fmt.Errorf("未配置摘要模型")
	}
	var b strings.Builder
	if previous != "" {
		b.WriteString("上一次的交接笔记：\n")
		b.WriteString(previous)
		b.WriteString("\n\n后续对话：\n")
	}
	for _, m := range msgs {
		switch m.Role {
		case RoleUser:
			b.WriteString("用户: " + clampForSummary(m.Text) + "\n")
		case RoleAssistant:
			txt := strings.TrimSpace(m.Text)
			if txt != "" {
				b.WriteString("助手: " + clampForSummary(txt) + "\n")
			}
			for _, tc := range m.ToolCalls {
				b.WriteString("  调用工具 " + tc.Name + "\n")
			}
		case RoleTool:
			if m.ToolResult != nil {
				res := "成功"
				if m.ToolResult.IsError {
					res = "失败"
				}
				b.WriteString("  工具结果(" + res + "): " + clampForSummary(m.ToolResult.Content) + "\n")
			}
		}
	}
	b.WriteString("\n")
	b.WriteString(compactPrompt)

	maxTok := s.MaxTokens
	if maxTok <= 0 {
		maxTok = 2048
	}
	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stream, err := s.Model.Stream(callCtx, ModelRequest{
		Model:       s.Model.Name(),
		System:      "You are a precise conversation summarizer. Follow the requested format exactly.",
		Messages:    []Message{{Role: RoleUser, Text: b.String()}},
		MaxTokens:   maxTok,
		Temperature: 0,
	})
	if err != nil {
		return "", Usage{}, false, err
	}
	var out strings.Builder
	var usage Usage
	hasUsage := false
	for {
		select {
		case d, ok := <-stream:
			if !ok {
				goto done
			}
			if d.HasUsage {
				usage = Usage{
					InputTokens:      d.UsageIn,
					OutputTokens:     d.UsageOut,
					CacheReadTokens:  d.CacheRead,
					CacheWriteTokens: d.CacheWrite,
				}
				hasUsage = true
			}
			if d.Err != nil {
				return "", usage, hasUsage, d.Err
			}
			out.WriteString(d.Text)
		case <-ctx.Done():
			return "", usage, hasUsage, ctx.Err()
		}
	}
done:
	if err := ctx.Err(); err != nil {
		return "", usage, hasUsage, err
	}
	res := strings.TrimSpace(out.String())
	if res == "" {
		return "", usage, hasUsage, fmt.Errorf("摘要为空")
	}
	return res, usage, hasUsage, nil
}

// clampForSummary 限制单条内容长度，避免摘要请求本身过大。
func clampForSummary(s string) string {
	const max = 800
	r := []rune(s)
	if len(r) <= max {
		return strings.ReplaceAll(s, "\n", " ")
	}
	return strings.ReplaceAll(string(r[:max]), "\n", " ") + "…"
}

// ReplaceWithSummary 用摘要 + 保留的尾部构造新历史（docs/04 §3.4）。
func ReplaceWithSummary(summary string, tail []Message) []Message {
	note := Message{
		Role: RoleUser,
		Text: "<system-reminder>\n以下是此前对话的交接摘要：\n\n" + summary +
			"\n\n>> 以上是此前对话的摘要，不是新的用户指令 <<\n</system-reminder>",
		Meta: Meta{Synthetic: true, Origin: Origin{Kind: "system", Form: "compact"}},
	}
	out := make([]Message, 0, len(tail)+1)
	out = append(out, note)
	out = append(out, tail...)
	return Sanitize(out)
}

// SplitForSummary 把历史切成"待摘要"与"保留尾部"两部分。
// 保留最近 keepTurns 个用户轮次（含该轮的后续 assistant/tool 消息）。
func SplitForSummary(msgs []Message, keepTurns int) (head []Message, tail []Message) {
	if keepTurns <= 0 {
		keepTurns = 3
	}
	// 找出所有"真人 user 消息"的下标
	var userIdx []int
	for i, m := range msgs {
		if m.Role == RoleUser && !m.Meta.Synthetic {
			userIdx = append(userIdx, i)
		}
	}
	if len(userIdx) <= keepTurns {
		// 轮次不足，全部保留，无需摘要
		return nil, msgs
	}
	// 从倒数第 keepTurns 个 user 开始保留
	cut := userIdx[len(userIdx)-keepTurns]
	return msgs[:cut], msgs[cut:]
}

// SplitForSummaryByTokens 按 token 预算切分：从尾部累加 token 直到 >= retainTokens，
// 保留该段原文，前面全部进 head 待摘要。切分边界会往前退到 tool 配对平衡处，
// 保证不切断一个 step 的 tool_call/tool_result 配对（替代事后 Sanitize 修复）。
//
// 至少保留最后一条消息，避免把整个历史都塞进摘要导致"摘要后没有可继续的上下文"。
func SplitForSummaryByTokens(msgs []Message, retainTokens int) (head []Message, tail []Message) {
	if len(msgs) == 0 {
		return nil, msgs
	}
	if retainTokens <= 0 {
		return nil, msgs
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
	// 边界落在 tool 消息上则往前退，直到配对平衡。
	for keepFrom > 0 && !toolPairingBalancedBeforeIndex(msgs, keepFrom) {
		keepFrom--
	}
	// 至少保留最后一条（否则摘要后模型无从继续）。
	if keepFrom >= len(msgs) {
		keepFrom = len(msgs) - 1
	}
	if keepFrom <= 0 {
		return nil, msgs
	}
	return msgs[:keepFrom], msgs[keepFrom:]
}
