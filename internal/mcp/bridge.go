package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"happy-agent/internal/tools"
)

// Bridge 把 MCP 工具包装成 tools.Tool（docs/09 §4）。
type Bridge struct {
	client  *Client
	prefix  string
	descMax int
}

// NewBridge 创建桥接器。prefix 为工具名前缀（默认 server 名）。
func NewBridge(c *Client, prefix string, descMax int) *Bridge {
	if prefix == "" {
		prefix = c.Name()
	}
	if descMax <= 0 {
		descMax = 400
	}
	return &Bridge{client: c, prefix: prefix, descMax: descMax}
}

// Tools 返回全部包装后的工具。
func (b *Bridge) Tools() []tools.Tool {
	var out []tools.Tool
	for _, t := range b.client.Tools() {
		out = append(out, &bridgedTool{
			bridge: b,
			orig:   t,
			name:   qualify(b.prefix, t.Name),
		})
	}
	return out
}

// RawTools 返回该 server 暴露的原始 MCP 工具（未经包装）。
// 供全局描述预算剪枝在"包装成 tools.Tool 之前"按原始 schema 统计 token
// （见 BudgetTools）：包装后的 Describe() 已做单条截断，无法再反映原始大小。
func (b *Bridge) RawTools() []Tool { return b.client.Tools() }

// qualify 生成 <prefix>__<name> 形式的工具名（docs/09 §4）。
func qualify(prefix, name string) string {
	p := sanitize(prefix)
	n := sanitize(name)
	if p == "" {
		return n
	}
	return p + "__" + n
}

// sanitize 把工具名规范为模型友好的标识符。
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		case r == '-', r == '.', r == ' ':
			b.WriteRune('_')
		}
	}
	return b.String()
}

type bridgedTool struct {
	bridge *Bridge
	orig   Tool
	name   string
	// brief 为 true 时 Describe() 只返回 name + 首句（截断到 briefMaxRunes 字符），
	// 用于"总量预算剪枝"中被降级的工具（docs/09 §5 第 2 步）。
	brief bool
}

// briefMaxRunes 是被降级工具的"首句"最大字符数（docs/09 §5：80 字符）。
const briefMaxRunes = 80

func (t *bridgedTool) Name() string { return t.name }

func (t *bridgedTool) Parallel() bool {
	// MCP 工具默认串行：未知副作用，不能并发（docs/09 §7）
	return false
}

func (t *bridgedTool) Capability() tools.Capability {
	return tools.Capability{Kind: tools.KindExternal, ReadOnly: false}
}

func (t *bridgedTool) Describe() string {
	// 降级模式：只给 name + 首句（docs/09 §5 第 2 步）。名字已在 ToolSpec.Name 里，
	// 这里仍带一行极短描述，让模型知道它大概干什么，但不占上下文。
	if t.brief {
		if first := firstSentence(t.orig.Description); first != "" {
			return fmt.Sprintf("[MCP:%s·精简] %s", t.bridge.client.Name(), first)
		}
		return fmt.Sprintf("[MCP:%s·精简] %s", t.bridge.client.Name(), t.orig.Name)
	}
	d := strings.TrimSpace(t.orig.Description)
	if d == "" {
		d = "MCP tool from " + t.bridge.client.Name()
	}
	// 描述长度控制（docs/09 §5）
	if len(d) > t.bridge.descMax {
		d = truncateUTF8(d, t.bridge.descMax) + "…"
	}
	return fmt.Sprintf("[MCP:%s] %s", t.bridge.client.Name(), d)
}

func (t *bridgedTool) Schema() json.RawMessage {
	if len(t.orig.InputSchema) == 0 {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return t.orig.InputSchema
}

func (t *bridgedTool) Exec(ctx context.Context, args json.RawMessage) tools.Result {
	text, err := t.bridge.client.Call(ctx, t.orig.Name, args)
	if err != nil {
		return tools.Result{IsError: true, Content: fmt.Sprintf("MCP 工具 %s 失败: %v", t.orig.Name, err)}
	}
	return tools.Result{Content: text}
}

func truncateUTF8(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// firstSentence 取一段描述的第一个句子（到首个换行 / 句号为止），
// 并截断到 briefMaxRunes 字符。用于降级工具的一行摘要（docs/09 §5）。
func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// 只在首行内找句子结束符（换行本身就是天然边界）。
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	cut := len(s)
	for _, sep := range []string{"。", ". ", "！", "!", "？", "?"} {
		if i := strings.Index(s, sep); i >= 0 && i+len(sep) < cut {
			cut = i + len(sep)
		}
	}
	s = strings.TrimSpace(s[:cut])
	return truncateUTF8(s, briefMaxRunes)
}

// estimateTokens 粗略估算一段文本的 token 数。
//
// 不追求精确（各模型分词器不同），只用于"总量是否超预算"的判据。
// 采用保守的按字节折算：ASCII 约 4 字节/token，中文 UTF-8 约 3 字节/字、约 1.5 字/token。
// 取 len/3 作为上界估计（偏差在可接受范围；偏大则更早触发剪枝，安全侧）。
func estimateTokens(s string) int {
	if s == "" {
		return 0
	}
	return (len(s) + 2) / 3
}

// ToolBudgetInfo 描述一个被预算剪枝评估过的工具，供 /mcp tools 与日志诊断。
// 这是一个**只读快照**，不持有具体工具实例，避免在 UI 层耦合 tools.Tool。
type ToolBudgetInfo struct {
	Server string
	Name   string // 原始 MCP 工具名（非 <prefix>__<name>）
	Tokens int    // 估算 token（description + schema）
	Brief  bool   // 是否被降级为"首句"模式
}

// nameMentioned 判断工具（server 名或原始工具名）是否在 text 里被"模糊提及"。
//
// 这是 docs/09 §5 "优先保留被对话提及过的工具"的判定：
//   - 大小写不敏感；
//   - 只要 server 名或工具名（去分隔符后）作为子串出现即算提及；
//   - 名字过短（<3 字符）不做子串匹配，避免 "ls"、"db" 之类误命中一切文本。
//
// text 传用户最近一条消息（agent 没主动提及工具名，所以用用户输入近似）。
func nameMentioned(server, tool, text string) bool {
	if text == "" {
		return false
	}
	lt := strings.ToLower(text)
	for _, cand := range []string{server, tool} {
		c := strings.ToLower(strings.TrimSpace(cand))
		if len(c) < 3 {
			continue
		}
		if strings.Contains(lt, c) {
			return true
		}
	}
	return false
}

// BudgetTools 按全局 token 预算剪枝一批已包装工具（docs/09 §5）。
//
// all 是全部已包装工具（每个实现 *bridgedTool）。budget 是所有 MCP 工具描述 + schema
// 估算 token 的**总预算**（默认 4000）；userText 用于判定"被提及"的工具并优先保留。
//
// 算法（对应设计承诺）：
//  1. 统计全部工具 (name + describe + schema) 的估算 token 总和；
//  2. 未超预算：原样返回；
//  3. 超预算：分两档——被提及的（必留完整）、未提及的（可降级）。
//     先对"未提及"的按 token 从大到小降级为 brief（省得最多先省），
//     直到总量进预算或无可再降。仍然超预算时，被提及的也按同样顺序降级。
//
// 返回：剪枝后的工具切片（顺序与 all 一致）+ 每个工具的预算快照。
func BudgetTools(all []tools.Tool, budget int, userText string) ([]tools.Tool, []ToolBudgetInfo) {
	if budget <= 0 {
		budget = 4000
	}
	// 只处理 bridgedTool；其它类型（理论上不会有）原样保留、不计预算。
	type item struct {
		bt     *bridgedTool
		tokens int
		keep   bool
	}
	items := make([]item, 0, len(all))
	total := 0
	for _, tl := range all {
		bt, ok := tl.(*bridgedTool)
		if !ok {
			continue
		}
		n := estimateTokens(bt.Name()) + estimateTokens(bt.Describe()) + estimateTokens(string(bt.Schema()))
		keep := nameMentioned(bt.bridge.client.Name(), bt.orig.Name, userText)
		items = append(items, item{bt: bt, tokens: n, keep: keep})
		total += n
	}

	infos := make([]ToolBudgetInfo, 0, len(items))
	// 未超预算：全部完整，不动。
	if total <= budget {
		out := make([]tools.Tool, len(all))
		copy(out, all)
		for _, it := range items {
			infos = append(infos, ToolBudgetInfo{
				Server: it.bt.bridge.client.Name(), Name: it.bt.orig.Name, Tokens: it.tokens, Brief: false,
			})
		}
		return out, infos
	}

	// 超预算：先降级未提及的（token 大者优先），再降被提及的。
	order := make([]*item, 0, len(items))
	for i := range items {
		order = append(order, &items[i])
	}
	// 稳定排序：未提及(keep=false)排在前（优先被降级）；同档内 token 大者优先
	// （省得最多的先省，用最少降级换最大节省）。
	sort.SliceStable(order, func(a, b int) bool {
		ia, ib := order[a], order[b]
		if ia.keep != ib.keep {
			return !ia.keep // a 未提及 → 排前
		}
		return ia.tokens > ib.tokens
	})
	for _, it := range order {
		if total <= budget {
			break
		}
		if it.bt.brief {
			continue
		}
		before := estimateTokens(it.bt.Describe())
		it.bt.brief = true
		after := estimateTokens(it.bt.Describe())
		total -= (before - after)
	}
	for _, it := range items {
		infos = append(infos, ToolBudgetInfo{
			Server: it.bt.bridge.client.Name(), Name: it.bt.orig.Name, Tokens: it.tokens, Brief: it.bt.brief,
		})
	}
	out := make([]tools.Tool, len(all))
	copy(out, all)
	return out, infos
}
