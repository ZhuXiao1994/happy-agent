package core

// History 是内存中的会话消息序列，带 token 估算。
type History struct {
	msgs     []Message
	tokens   int
	estRatio float64 // 估算校准系数（默认 1.0）
}

// NewHistory 创建空历史。
func NewHistory() *History {
	return &History{estRatio: 1.0}
}

// Append 追加一条消息并更新 token 估算。
func (h *History) Append(m Message) {
	h.msgs = append(h.msgs, m)
	h.tokens += estimateMessage(m, h.estRatio)
}

// Len 返回消息条数。
func (h *History) Len() int { return len(h.msgs) }

// Tokens 返回估算 token 总数。
func (h *History) Tokens() int { return h.tokens }

// Snapshot 返回深拷贝副本，可安全传给 provider。
func (h *History) Snapshot() []Message {
	out := make([]Message, len(h.msgs))
	for i, m := range h.msgs {
		cp := m
		if len(m.Images) > 0 {
			// 深拷贝图片切片，避免 Snapshot 与原始历史共享底层数组
			// （压缩/重建时会替换历史，共享会导致图片数据被意外修改）。
			cp.Images = make([]ImagePart, len(m.Images))
			for j, im := range m.Images {
				cp.Images[j] = ImagePart{MediaType: im.MediaType, Data: im.Data}
				if len(im.Data) > 0 {
					cp.Images[j].Data = append([]byte(nil), im.Data...)
				}
			}
		}
		if len(m.ToolCalls) > 0 {
			cp.ToolCalls = make([]ToolCall, len(m.ToolCalls))
			copy(cp.ToolCalls, m.ToolCalls)
		}
		if m.ToolResult != nil {
			tr := *m.ToolResult
			cp.ToolResult = &tr
		}
		out[i] = cp
	}
	return out
}

// Last 返回最后一条消息（不存在时返回零值）。
func (h *History) Last() Message {
	if len(h.msgs) == 0 {
		return Message{}
	}
	return h.msgs[len(h.msgs)-1]
}

// Reset 清空历史。
func (h *History) Reset() {
	h.msgs = nil
	h.tokens = 0
}

// ReplaceAll 用新消息序列整体替换历史（压缩用）。
func (h *History) ReplaceAll(msgs []Message) {
	h.msgs = msgs
	h.tokens = tokensOf(msgs)
}

// SetEstRatio 更新估算校准系数（用 provider 返回的 usage 校准，docs/04 §1.1）。
func (h *History) SetEstRatio(r float64) {
	if r > 0.3 && r < 3.0 {
		h.estRatio = r
	}
}

// estimateMessage 是粗略 token 估算：英文 ~4 字符/token，中文按 1.5 倍计。
func estimateMessage(m Message, ratio float64) int {
	n := estimateText(m.Text)
	// 图片的 token 成本与分辨率/模型有关，无法精确估算。这里给每张图一个保守的
	// 固定估值（按"低分辨率图约 85 token、高约 1000+"取中间偏保守的 400），
	// 目的是让压缩逻辑知道"这条消息不便宜"，避免误判为纯文本而漏压。
	for range m.Images {
		n += 400
	}
	for _, tc := range m.ToolCalls {
		n += estimateText(tc.Name) + int(float64(len(tc.Args))/4)
	}
	if m.ToolResult != nil {
		n += estimateText(m.ToolResult.Content)
	}
	if ratio > 0 {
		n = int(float64(n) * ratio)
	}
	return n
}

// estimateText 估算文本 token 数：英文 ~4 字符/token，CJK 按 1.5 倍计。
// 快速路径：纯 ASCII 时直接用字节长度，免逐 rune 遍历（热路径，每轮都会调）。
func estimateText(s string) int {
	if s == "" {
		return 0
	}
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return len(s) / 4
	}
	// 混合内容：逐 rune 统计
	n := 0
	for _, r := range s {
		if r < 128 {
			n += 1
		} else {
			n += 6 // 以 1/4 为单位累加：ASCII 1，CJK 6（=1.5*4）
		}
	}
	return n / 4
}
