package mcp

import (
	"strings"
	"testing"

	"happy-agent/internal/tools"
)

// mkFakeClient 造一个只带名字的 Client（不连进程），仅用于给 bridge 提供 Name()。
// 它不实现任何真实 RPC —— BudgetTools 只读 client.Name()，不调用网络。
func mkFakeClient(name string) *Client { return &Client{name: name} }

// mkBridged 造一个 bridgedTool，description 长度可控，用于预算测试。
func mkBridged(server, toolName, desc string) *bridgedTool {
	c := mkFakeClient(server)
	b := NewBridge(c, server, 400)
	return &bridgedTool{
		bridge: b,
		orig:   Tool{Name: toolName, Description: desc},
		name:   qualify(server, toolName),
	}
}

// TestEstimateTokens 估算函数基本单调性：越长 token 越多，空串为 0。
func TestEstimateTokens(t *testing.T) {
	if got := estimateTokens(""); got != 0 {
		t.Fatalf("空串应为 0，实得 %d", got)
	}
	if estimateTokens("abcd") >= estimateTokens("abcdefghijklmnop") {
		t.Fatal("更长文本应估出更多 token")
	}
}

// TestFirstSentence 取首句 + 截断。
func TestFirstSentence(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Read a file. It has many uses.", "Read a file."},
		{"第一句。第二句。", "第一句。"},
		{"line one\nline two", "line one"},
		{"", ""},
	}
	for _, c := range cases {
		if got := firstSentence(c.in); got != c.want {
			t.Errorf("firstSentence(%q)=%q want %q", c.in, got, c.want)
		}
	}
	// 超长首句被截断到 briefMaxRunes。
	long := strings.Repeat("a", 200)
	if got := firstSentence(long); len([]rune(got)) > briefMaxRunes {
		t.Fatalf("首句应截断到 %d 字符，实得 %d", briefMaxRunes, len([]rune(got)))
	}
}

// TestNameMentioned 模糊提及判定。
func TestNameMentioned(t *testing.T) {
	if !nameMentioned("github", "create_issue", "帮我用 github 开个 issue") {
		t.Fatal("含 server 名应判为提及")
	}
	if !nameMentioned("gh", "create_issue", "create_issue 怎么用") {
		t.Fatal("含工具名应判为提及")
	}
	if nameMentioned("github", "create_issue", "今天天气不错") {
		t.Fatal("无关联文本不应判为提及")
	}
	// 过短名字不做子串匹配（避免 "ls" 命中一切）。
	if nameMentioned("ls", "ls", "规则一 ls 规则二") {
		t.Fatal("过短名字不应参与子串匹配")
	}
}

// TestBudgetToolsUnderBudget 未超预算：原样返回，不降级。
func TestBudgetToolsUnderBudget(t *testing.T) {
	a := mkBridged("srv", "t1", "short desc")
	b := mkBridged("srv", "t2", "another short desc")
	kept, infos := BudgetTools([]tools.Tool{a, b}, 100000, "")
	if len(kept) != 2 {
		t.Fatalf("未超预算应保留全部，实得 %d", len(kept))
	}
	for _, in := range infos {
		if in.Brief {
			t.Fatalf("未超预算不应降级: %+v", in)
		}
	}
	if a.brief || b.brief {
		t.Fatal("未超预算不应把工具置为 brief")
	}
}

// TestBudgetToolsOverBudgetPrunes 超预算：把未提及的工具降级为 brief 以进预算。
func TestBudgetToolsOverBudgetPrunes(t *testing.T) {
	big := strings.Repeat("very long description ", 30)
	a := mkBridged("srv", "aaa_tool", big)
	b := mkBridged("srv", "bbb_tool", big)
	c := mkBridged("srv", "ccc_tool", big)
	all := []tools.Tool{a, b, c}

	// 先算"三件完整"每件的估算 token（用极大预算保证不降级）。
	_, fullInfos := BudgetTools(all, 1<<30, "")
	one := fullInfos[0].Tokens
	totalFull := one * 3
	// 预算设定：装不下 3 件完整，但降级 1 件后能装下。
	// brief 后单件大致省掉一大截描述；给一个介于"3 完整"与"2 完整+1 精简"之间的预算。
	budget := totalFull - one/2 // 比 3 完整少半件 → 必须降级至少 1 件

	// 用户只提及 bbb_tool → 它应被保留完整，其余优先降级。
	kept, infos := BudgetTools(all, budget, "请用 bbb_tool 干点什么")
	if len(kept) != 3 {
		t.Fatalf("降级不删除工具，应仍有 3 个，实得 %d", len(kept))
	}
	briefByName := map[string]bool{}
	actual := 0
	for i, in := range infos {
		briefByName[in.Name] = in.Brief
		act := estimateTokens(kept[i].Name()) + estimateTokens(kept[i].Describe()) + estimateTokens(string(kept[i].Schema()))
		actual += act
	}
	if briefByName["bbb_tool"] {
		t.Fatal("被提及的 bbb_tool 不应被降级（预算足够保留它时）")
	}
	if !briefByName["aaa_tool"] && !briefByName["ccc_tool"] {
		t.Fatalf("至少一个未提及的工具应被降级: %v", briefByName)
	}
	if actual > budget {
		t.Fatalf("剪枝后实际总量 %d 应 ≤ 预算 %d，实得: %v", actual, budget, briefByName)
	}
}

// TestBudgetToolsAllBriefIfStillOver 即使全部降级仍超预算：全部 brief，不 panic、不删除。
func TestBudgetToolsAllBriefIfStillOver(t *testing.T) {
	big := strings.Repeat("x", 5000)
	a := mkBridged("srv", "t1", big)
	b := mkBridged("srv", "t2", big)
	kept, infos := BudgetTools([]tools.Tool{a, b}, 10, "")
	if len(kept) != 2 {
		t.Fatalf("应保留全部工具，实得 %d", len(kept))
	}
	for _, in := range infos {
		if !in.Brief {
			t.Fatalf("预算过小时应全部降级: %+v", in)
		}
	}
	// 降级后的描述应明显短于原长。
	if len(a.Describe()) >= len(big) {
		t.Fatal("降级后描述应显著变短")
	}
	if !strings.Contains(a.Describe(), "·精简]") {
		t.Fatalf("降级描述应带精简标记: %q", a.Describe())
	}
}

// TestBudgetToolsMentionedFirstThenBrief 被提及工具在"只够保留一个"时应最后才被降级。
func TestBudgetToolsMentionedFirstThenBrief(t *testing.T) {
	big := strings.Repeat("y", 5000)
	a := mkBridged("srv", "alpha", big)
	b := mkBridged("srv", "beta", big)
	// 极小预算：连被提及的都保不住 → 也要降级，但顺序上先降未提及。
	kept, infos := BudgetTools([]tools.Tool{a, b}, 1, "alpha")
	if len(kept) != 2 {
		t.Fatalf("应保留 2 个，实得 %d", len(kept))
	}
	// 两个最终都会 brief（预算 1 token 不可能装下），这里只验证不 panic 且都降级。
	got := 0
	for _, in := range infos {
		if in.Brief {
			got++
		}
	}
	if got != 2 {
		t.Fatalf("极小预算下应全部降级，实得 %d", got)
	}
}
