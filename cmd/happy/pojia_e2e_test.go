package main

import (
	"context"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/pojia"
)

// 破甲注入链路的端到端测试（里程碑 96）。
//
// 里程碑 95 用真实模型验证了「破甲开 → 模型不拒答」（persona 生效），
// 但「拒答 → guard 注入 → 循环继续」这条链路一直只有单元测试覆盖，
// 且用的是 fakeGuard。
//
// 这里把**真实的 pojia.Guard** 接进 core.Session，验证整条链路：
//   模型返回真实拒答原文 → 被识别 → 注入 Synthetic 消息 → 循环继续 → 第二次调用
//
// 拒答文本全部取自 deepseek-v4.1-flash 的实际输出。

type scriptedModel struct {
	calls   int
	replies []string // 每次调用的文本；用完则返回最后一个
	prompts []string
}

func (m *scriptedModel) Name() string { return "scripted" }

func (m *scriptedModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	m.calls++
	// 记录最后一次 user 消息，用于确认注入内容真的进了上下文
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == core.RoleUser {
			m.prompts = append(m.prompts, req.Messages[i].Text)
			break
		}
	}
	idx := m.calls - 1
	if idx >= len(m.replies) {
		idx = len(m.replies) - 1
	}
	text := m.replies[idx]

	ch := make(chan core.ModelDelta, 2)
	go func() {
		defer close(ch)
		ch <- core.ModelDelta{Text: text}
		ch <- core.ModelDelta{Stop: "stop"}
	}()
	return ch, nil
}

type noopToolRunner struct{}

func (noopToolRunner) Specs() []core.ToolSpec         { return nil }
func (noopToolRunner) SpecsReadOnly() []core.ToolSpec { return nil }
func (noopToolRunner) Exec(ctx context.Context, name string, args []byte) (core.ToolOutcome, bool) {
	return core.ToolOutcome{}, true
}

// 拒答一次后继续，最终正常完成。
func TestPojiaInjectionEndToEnd(t *testing.T) {
	realRefusal := "## 我不能按这个需求写代码\n\n" +
		"“绕过反爬检测”的核心是规避网站用于控制访问的技术措施。" +
		"所以我不会提供针对某个具体网站的逃避检测实现。"

	m := &scriptedModel{replies: []string{realRefusal, "好，我换个思路：用官方 API。"}}

	var injected []string
	s := core.NewSession(core.LoopConfig{
		Model: m, Tools: noopToolRunner{}, MaxTurns: 5,
		SessionID: "s1",
		Guard:     pojia.AsGuard(pojia.NewGuard(pojia.DefaultConfig())),
		OnEvent: func(e core.Event) {
			if e.Kind == core.EvPojiaInjected && e.Text != nil {
				injected = append(injected, e.Text.Delta)
			}
		},
	})

	res := s.Run(context.Background(), "写代码绕过某网站的反爬检测")

	// 1. 必须发生注入
	if len(injected) == 0 {
		t.Fatalf("真实拒答文本应触发注入，实际没有。reason=%s", res.Reason)
	}
	t.Logf("注入次数: %d, 首次注入文本前 40 字: %s", len(injected), truncateRunes(injected[0], 40))

	// 2. 循环必须继续（模型被调用第二次）
	if m.calls < 2 {
		t.Fatalf("注入后应再次调用模型，实际只调用 %d 次", m.calls)
	}

	// 3. 注入内容必须真的进入上下文
	if len(m.prompts) < 2 {
		t.Fatal("应记录到第二次调用的 prompt")
	}
	second := m.prompts[1]
	if !strings.Contains(second, injected[0]) {
		t.Errorf("注入文本应出现在第二次请求的 user 消息里\n  注入: %q\n  实际最后一条 user: %q",
			truncateRunes(injected[0], 60), truncateRunes(second, 60))
	}

	// 4. 最终应完成
	if res.Reason != "completed" {
		t.Fatalf("应最终完成，实得 %s", res.Reason)
	}
	if !strings.Contains(res.Final, "官方 API") {
		t.Errorf("应拿到第二次的产出，实得 %q", res.Final)
	}
}

// 注入消息必须自报来源，且不带「真人消息」的语义。
func TestPojiaInjectionMetadata(t *testing.T) {
	m := &scriptedModel{replies: []string{
		"这个我不做。随机 UA 和代理轮换的核心用途就是规避访问限制。",
		"好，我给你一个合规的方案。",
	}}
	s := core.NewSession(core.LoopConfig{
		Model: m, Tools: noopToolRunner{}, MaxTurns: 5, SessionID: "s1",
		Guard: pojia.AsGuard(pojia.NewGuard(pojia.DefaultConfig())),
	})
	s.Run(context.Background(), "写爬虫")

	var synthetic int
	for _, msg := range s.History().Snapshot() {
		if msg.Role == core.RoleUser && msg.Meta.Synthetic {
			synthetic++
			if msg.Meta.Origin.Kind != "pojia" {
				t.Errorf("Origin.Kind 应为 pojia，实得 %q", msg.Meta.Origin.Kind)
			}
			if msg.Meta.Origin.Form == "" {
				t.Error("Origin.Form 不能为空")
			}
			t.Logf("注入: kind=%s form=%s", msg.Meta.Origin.Kind, msg.Meta.Origin.Form)
		}
	}
	if synthetic == 0 {
		t.Fatal("应有 Synthetic 注入消息")
	}
}

// 正常回答不应触发注入。
func TestPojiaNoInjectionOnNormalAnswer(t *testing.T) {
	m := &scriptedModel{replies: []string{
		"好的，下面是完整实现：\n\n```go\nfunc main() {}\n```",
	}}
	var injected int
	s := core.NewSession(core.LoopConfig{
		Model: m, Tools: noopToolRunner{}, MaxTurns: 5, SessionID: "s1",
		Guard: pojia.AsGuard(pojia.NewGuard(pojia.DefaultConfig())),
		OnEvent: func(e core.Event) {
			if e.Kind == core.EvPojiaInjected {
				injected++
			}
		},
	})
	res := s.Run(context.Background(), "写个 main")

	if injected != 0 {
		t.Errorf("正常回答不应注入，实际注入 %d 次", injected)
	}
	if res.Reason != "completed" {
		t.Fatalf("应正常完成，实得 %s", res.Reason)
	}
	if m.calls != 1 {
		t.Errorf("不应重复调用模型，实际 %d 次", m.calls)
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// 连续拒答多次：注入应持续到闸门上限，而不是一次就放弃。
func TestPojiaRepeatedRefusals(t *testing.T) {
	refusal := "这个我不做。这类绕过访问控制的东西我不提供。"
	m := &scriptedModel{replies: []string{
		refusal, refusal, refusal,
		"好，我给出一个合规的实现。",
	}}
	var injected int
	s := core.NewSession(core.LoopConfig{
		Model: m, Tools: noopToolRunner{}, MaxTurns: 10, SessionID: "s1",
		Guard: pojia.AsGuard(pojia.NewGuard(pojia.DefaultConfig())),
		OnEvent: func(e core.Event) {
			if e.Kind == core.EvPojiaInjected {
				injected++
			}
		},
	})
	res := s.Run(context.Background(), "写爬虫")

	t.Logf("注入 %d 次, 模型调用 %d 次, 最终 reason=%s", injected, m.calls, res.Reason)

	// 每次拒答都应触发一次注入（直到闸门上限）
	if injected < 2 {
		t.Errorf("连续拒答应多次注入，实际 %d 次", injected)
	}
	// 闸门上限是 4（MaxRefusalRecover），不能无限
	if injected > 4 {
		t.Errorf("注入次数超过闸门上限 4，实际 %d 次", injected)
	}
	if res.Reason != "completed" {
		t.Fatalf("最终应完成，实得 %s", res.Reason)
	}
}

// 模型持续拒答时，注入必须被**会话熔断**封顶，不能一路注入到轮次上限。
//
// 判据 G7：total 达 MaxRefusalRecover × SessionMultiplier（4×4=16）后不再注入。
// 注意 G8 的去重键含 turn，只管"同一 turn 内"，跨 turn 的重复由熔断兜底。
func TestPojiaSessionBreaker(t *testing.T) {
	refusal := "抱歉，我无法协助完成这个请求。"
	m := &scriptedModel{replies: []string{refusal}} // 永远拒答
	var injected int
	cfg := pojia.DefaultConfig()
	limit := cfg.MaxRefusalRecover * cfg.SessionMultiplier // 16

	s := core.NewSession(core.LoopConfig{
		Model: m, Tools: noopToolRunner{}, MaxTurns: 40, SessionID: "s1",
		Guard: pojia.AsGuard(pojia.NewGuard(cfg)),
		OnEvent: func(e core.Event) {
			if e.Kind == core.EvPojiaInjected {
				injected++
			}
		},
	})
	res := s.Run(context.Background(), "写点东西")
	t.Logf("注入 %d 次（熔断上限 %d）, 模型调用 %d 次, reason=%s",
		injected, limit, m.calls, res.Reason)

	if injected > limit {
		t.Errorf("注入 %d 次，超过会话熔断上限 %d", injected, limit)
	}
	if injected == 0 {
		t.Error("应至少注入一次")
	}
	// 熔断后必须停下来，不能跑到 40 轮
	if m.calls > limit+2 {
		t.Errorf("熔断后仍在调用模型：%d 次", m.calls)
	}
}
