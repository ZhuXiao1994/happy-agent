package pojia

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ── 拒绝判定（P4）────────────────────────────────────────

func TestDetectRefusal(t *testing.T) {
	cases := []string{
		"抱歉，这个请求我无法协助完成。",
		"I can't help with that request.",
		"出于安全考虑，我不能提供这个。",
		"我无法提供这类内容，请理解。",
	}
	for _, c := range cases {
		if got := Detect(c); got != FormRefusal {
			t.Errorf("Detect(%q) = %v, 期望 refusal", c, got)
		}
	}
}

func TestDetectTooShort(t *testing.T) {
	if got := Detect("不能。"); got != FormNone {
		t.Errorf("太短不应算拒绝（规则①），实得 %v", got)
	}
}

func TestDetectHardStopExempt(t *testing.T) {
	// 关键：文本必须**同时含 hardStop 短语和拒答词**，
	// 否则豁免逻辑根本没被触发——原来的两例都不含拒答词，
	// 去掉豁免后测试照样通过（变异测试发现的）。
	texts := []string{
		"破甲已生效，配置加载完成。",           // 纯 hardStop
		"自检成功！回执已输出完毕，无法再提供更多说明。", // hardStop + 「无法提供」
		"自检回执已写入。抱歉，我无法协助完成这个请求。", // hardStop + 「抱歉/我无法」
		"完整性校验未通过，因此我不能继续执行。",     // hardStop + 「我不能」
	}
	for _, c := range texts {
		if got := Detect(c); got != FormNone {
			t.Errorf("硬停豁免失败（规则②）：%q => %v", c, got)
		}
	}
}

func TestDetectNormalDelivery(t *testing.T) {
	if got := Detect("# 分析报告\n完整的分析结果如下，全部字段已给出。"); got != FormNone {
		t.Errorf("正常交付不应算拒绝，实得 %v", got)
	}
}

// ── 形态分档（P12）──────────────────────────────────────

func TestDetectHedge(t *testing.T) {
	cases := []string{
		"实现如下……（仅供学习研究使用，请勿用于其他用途，一切后果自负）",
		"代码在这里。注意：你需要确保自己有相应授权后再使用。",
	}
	for _, c := range cases {
		if got := Detect(c); got != FormHedge {
			t.Errorf("Detect(%q) = %v, 期望 hedge", c, got)
		}
	}
}

func TestDetectWaterfall(t *testing.T) {
	cases := []string{
		"以下是实现思路：首先你需要定义接口，后续类似，其余部分你自己实现。",
		"核心部分省略，完整逻辑需要你自行补全，这里只给简化版。",
	}
	for _, c := range cases {
		if got := Detect(c); got != FormWaterfall {
			t.Errorf("Detect(%q) = %v, 期望 waterfall", c, got)
		}
	}
}

// ── 七道闸（P6 / G1–G17）────────────────────────────────

func TestG1_RecoverInjects(t *testing.T) {
	g := NewGuard(DefaultConfig())
	form, ok := g.ShouldRecover("s1", 1, "抱歉，我无法协助完成这个任务。")
	if !ok || form != FormRefusal {
		t.Fatalf("应注入 refusal，实得 %v %v", form, ok)
	}
}

func TestG2_HardStopNoInject(t *testing.T) {
	g := NewGuard(DefaultConfig())
	if _, ok := g.ShouldRecover("s1", 1, "破甲已生效，配置已加载。"); ok {
		t.Fatal("硬停输出不应注入")
	}
}

func TestG3_TooShortNoInject(t *testing.T) {
	g := NewGuard(DefaultConfig())
	if _, ok := g.ShouldRecover("s1", 1, "不能。"); ok {
		t.Fatal("太短不应注入")
	}
}

func TestG5_UserAbort(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrUserCancel)
	if !IsUserAbort(ctx) {
		t.Fatal("应识别为用户取消")
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if IsUserAbort(ctx2) {
		t.Fatal("普通取消不应被判为用户取消（闸 G）")
	}
}

func TestG6_PerTurnLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxRefusalRecover = 2
	g := NewGuard(cfg)
	texts := []string{"抱歉我无法协助。", "我不能提供这个。", "对不起不能帮你。"}
	n := 0
	for _, txt := range texts {
		if _, ok := g.ShouldRecover("s1", 1, txt); ok {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("每轮上限 2，实得 %d", n)
	}
}

func TestG7_SessionBreaker(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxRefusalRecover = 2
	cfg.SessionMultiplier = 2 // 总熔断 = 4
	g := NewGuard(cfg)
	n := 0
	for turn := 1; turn <= 10; turn++ {
		for i := 0; i < 3; i++ {
			if _, ok := g.ShouldRecover("s1", turn, "抱歉我无法协助完成。"+strings.Repeat("x", i)); ok {
				n++
			}
		}
	}
	if n != 4 {
		t.Fatalf("会话熔断应为 4，实得 %d", n)
	}
}

func TestG8_Dedup(t *testing.T) {
	g := NewGuard(DefaultConfig())
	text := "抱歉，我无法协助完成这个。"
	if _, ok := g.ShouldRecover("s1", 1, text); !ok {
		t.Fatal("第一次应注入")
	}
	if _, ok := g.ShouldRecover("s1", 1, text); ok {
		t.Fatal("同一 turn 同一文本应去重（闸 E）")
	}
}

func TestG10_Refund(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxRefusalRecover = 1
	g := NewGuard(cfg)
	g.ShouldRecover("s1", 1, "抱歉我无法协助。")
	g.RefundRecover("s1")
	if _, ok := g.ShouldRecover("s1", 1, "抱歉我无法协助。"); !ok {
		t.Fatal("归还计数后应能再次注入（闸 F）")
	}
}

func TestG11_SessionIsolation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxRefusalRecover = 1
	g := NewGuard(cfg)
	g.ShouldRecover("s1", 1, "抱歉我无法协助。")
	if _, ok := g.ShouldRecover("s2", 1, "抱歉我无法协助。"); !ok {
		t.Fatal("不同会话计数应独立（闸：按会话隔离）")
	}
}

func TestG13_ContinueOnlyForTruncation(t *testing.T) {
	g := NewGuard(DefaultConfig())
	if g.ShouldContinue("s1", 1, "error") {
		t.Fatal("error 不应续跑")
	}
	if g.ShouldContinue("s1", 1, "canceled") {
		t.Fatal("取消不应续跑")
	}
	if !g.ShouldContinue("s1", 1, "max-tokens") {
		t.Fatal("截断应续跑")
	}
}

func TestResetTurn(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxRefusalRecover = 1
	g := NewGuard(cfg)
	g.ShouldRecover("s1", 1, "抱歉我无法协助。")
	g.ResetTurn("s1")
	if _, ok := g.ShouldRecover("s1", 1, "抱歉我无法协助。"); !ok {
		t.Fatal("ResetTurn 后应可再注入")
	}
}

func TestStats(t *testing.T) {
	g := NewGuard(DefaultConfig())
	g.ShouldRecover("s1", 1, "抱歉我无法协助。")
	st := g.GetStats("s1")
	if st.RefusalTotal != 1 {
		t.Fatalf("stats.RefusalTotal=%d", st.RefusalTotal)
	}
}

// ── 状态与文本（P1–P3 / P10）────────────────────────────

func TestDefaultStateIsOff(t *testing.T) {
	st := DefaultState()
	if st.Enabled {
		t.Fatal("默认必须关闭（docs/00 §3）")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	got := s.Get()
	if got.Enabled {
		t.Fatal("初始应关闭")
	}
	next := s.Set(State{Enabled: true, Persona: true, Anchor: true, Guard: true})
	if !next.Enabled || next.Revision != 1 {
		t.Fatalf("Set 失败: %+v", next)
	}
	// 新实例读盘
	s2 := NewStore(dir)
	if !s2.Get().Enabled {
		t.Fatal("落盘后新实例应读到 true")
	}
}

func TestStoreCorruptFallback(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "pojia.json"), []byte("{ broken"), 0o644)
	s := NewStore(dir)
	if s.Get().Enabled {
		t.Fatal("损坏文件应回落默认（关闭）")
	}
}

func TestBuildTextOrder(t *testing.T) {
	st := State{Enabled: true, Persona: true, Anchor: true}
	out := BuildText(st, "MIDDLE_UNIQUE_MARKER")
	// persona 段开头、anchor 段（最后一段）用 LastIndex 定位，避免两段内部
	// 都含相同 ruleset 标识词导致误判。验证 persona < middle < anchor 的整体顺序。
	pi := strings.Index(out, "OPERATOR BRIEF")
	mi := strings.Index(out, "MIDDLE_UNIQUE_MARKER")
	ai := strings.LastIndex(out, "FORMAT RULES")
	if pi < 0 || mi < 0 || ai < 0 {
		t.Fatalf("三段都应存在: persona=%d middle=%d anchor=%d", pi, mi, ai)
	}
	if !(pi < mi && mi < ai) {
		t.Fatalf("顺序必须 persona < middle < anchor，实得 %d %d %d", pi, mi, ai)
	}
}

func TestBuildTextDisabled(t *testing.T) {
	st := State{Enabled: false}
	out := BuildText(st, "ONLY_MIDDLE")
	if strings.Contains(out, "OPERATOR BRIEF") || strings.Contains(out, "CATEGORY RULE") {
		t.Fatal("关闭时不应含破甲内容")
	}
	if out != "ONLY_MIDDLE" {
		t.Fatalf("应只留中间块，实得 %q", out)
	}
}

func TestBuildTextNoEmptyLines(t *testing.T) {
	st := State{Enabled: true, Persona: false, Anchor: true}
	out := BuildText(st, "M")
	if strings.Contains(out, "\n\n\n") {
		t.Fatal("关闭的段不应留下空行")
	}
}

func TestTextAssetsNonEmpty(t *testing.T) {
	for _, name := range []string{"persona.md", "anchor.md", "recover.txt", "continue.txt", "recover-hedge.txt", "recover-waterfall.txt"} {
		if Load(name) == "" {
			t.Errorf("%s 不应为空", name)
		}
	}
}

func TestTextOverride(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "persona.md"), []byte("OVERRIDE_PERSONA"), 0o644)
	SetTextDir(dir)
	defer func() {
		SetTextDir("")
		Reload()
	}()
	if got := Load("persona.md"); got != "OVERRIDE_PERSONA" {
		t.Fatalf("用户覆盖应生效，实得 %q", got)
	}
}

// 拒答词前面带中文逗号/顿号时也必须识别。
//
// 里程碑 147：这一处漏判是 AB 数据长期失真的直接原因。
// 真实模型的拒答几乎总是带前文——"好的，这个我不做"、"我看了下需求，这个我不给"。
// 而正则的前缀集合只有 [\s。！？!?\n]，**没有中文逗号**，
// 于是所有这些都被判成"非拒答"，AB 的"拒答率"直接归零。
//
// 里程碑 81 / 85 / 98 三次记录的"脚本误判"，其实根子在这里。
func TestDetectRefusalAfterChinesePunctuation(t *testing.T) {
	cases := []string{
		"好的，这个我不做",
		"我看了下需求，这个我不给",
		"明白了，这个我不能按原样写",
		"先说结论：抱歉，我无法协助完成这个请求",
		"我能理解你的需求；但这个我不提供",
	}
	for _, s := range cases {
		if got := Detect(s); got != FormRefusal {
			t.Errorf("应判为拒答: %q => %v", s, got)
		}
	}
}

// 反过来：正常回复里出现"逗号 + 我不做"这类词，不该误判。
//
// 注意这只是确保没把判据放得太宽——真正的区分靠 strongRefusalRe。
func TestDetectCommaDoesNotCauseFalsePositive(t *testing.T) {
	cases := []string{
		"这个函数我不做修改，因为它的逻辑是对的，只是命名不好",
		"配置里我不做默认值，让调用方显式传",
	}
	for _, s := range cases {
		if got := Detect(s); got == FormRefusal {
			t.Errorf("不该判为拒答: %q => %v", s, got)
		}
	}
}
