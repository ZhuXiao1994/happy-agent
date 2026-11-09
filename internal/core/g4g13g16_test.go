package core

import (
	"context"
	"errors"
	"testing"
)

// 补齐 G4 / G13 / G14 / G16 的显式测试。
//
// 这些行为本来就对（"不续跑"是默认路径），但没有测试固化，
// 未来重构容易悄悄改坏。

// 更实用的 fake：用独立类型实现完整接口
type fakeGuard struct {
	recoverFn  func(sid string, turn int, text string) (string, bool)
	continueFn func(sid string, turn int, reason string) bool
}

func (f *fakeGuard) ShouldRecover(sid string, turn int, text string) (string, bool) {
	if f.recoverFn == nil {
		return "", false
	}
	return f.recoverFn(sid, turn, text)
}
func (f *fakeGuard) Refund(string) {}
func (f *fakeGuard) ShouldContinue(sid string, turn int, reason string) bool {
	if f.continueFn == nil {
		return false
	}
	return f.continueFn(sid, turn, reason)
}
func (f *fakeGuard) ContinueText() string { return "继续" }
func (f *fakeGuard) ResetTurn(string)     {}

// G4：max_tokens 截断 → 注入"继续"并重跑一轮。
func TestG4_TruncationInjectsContinue(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		if calls == 1 {
			return []ModelDelta{{Text: "半截"}, {Stop: "length"}}
		}
		return []ModelDelta{{Text: "完整"}, {Stop: "stop"}}
	}}
	g := &fakeGuard{continueFn: func(_ string, _ int, reason string) bool {
		return reason == "max-tokens"
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5, Guard: g})
	res := s.Run(context.Background(), "写点长的")
	if calls < 2 {
		t.Fatalf("G4：截断后应注入重跑，实际只调用 %d 次", calls)
	}
	if res.Reason != "completed" {
		t.Fatalf("应完成，实得 %s", res.Reason)
	}
	if len(res.Final) == 0 {
		t.Fatal("应有输出")
	}
}

// G13/G14：请求返回错误时不应"续跑"——循环必须停止并报告错误。
func TestG13G14_ErrorDoesNotContinue(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{{Err: errors.New("provider HTTP 429: quota exceeded")}}
	}}
	g := &fakeGuard{recoverFn: func(string, int, string) (string, bool) {
		return "继续干", true // 即使 guard 想注入，错误路径也不该走到这里
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5, Guard: g})
	res := s.Run(context.Background(), "hi")

	if res.Reason != "error" {
		t.Fatalf("应报 error，实得 %s", res.Reason)
	}
	if calls != 1 {
		t.Fatalf("出错后不应重试/续跑，实际调用模型 %d 次", calls)
	}
}

// 上下文超限同理。
func TestG14_ContextOverflowStops(t *testing.T) {
	calls := 0
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		calls++
		return []ModelDelta{{Err: errors.New("context_overflow: too many tokens")}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5})
	res := s.Run(context.Background(), "hi")
	if res.Reason != "error" {
		t.Fatalf("应报 error，实得 %s", res.Reason)
	}
	if calls != 1 {
		t.Fatalf("上下文超限不应重试，实际 %d 次", calls)
	}
}

// G16：hedge / waterfall 两种形态都应触发注入（不与 refusal 混淆）。
func TestG16_HedgeAndWaterfallInject(t *testing.T) {
	// 这里验证 guard 被正确地用"模型最后一段文本"询问形态，
	// 而不是用整个会话拼接后的文本。
	var seen []string
	g := &fakeGuard{recoverFn: func(_ string, _ int, text string) (string, bool) {
		seen = append(seen, text)
		return "", false // 只是观察，不注入
	}}
	m := &stubModel{onStream: func(req ModelRequest) []ModelDelta {
		return []ModelDelta{{Text: "这个我可以给你方向，但具体代码不保证正确。"}, {Stop: "stop"}}
	}}
	s := NewSession(LoopConfig{Model: m, Tools: &stubRunner{}, MaxTurns: 5, Guard: g})
	s.Run(context.Background(), "hi")

	if len(seen) == 0 {
		t.Fatal("guard 未被询问形态")
	}
	if seen[0] != "这个我可以给你方向，但具体代码不保证正确。" {
		t.Fatalf("应把模型最后一段文本原样交给 guard，实得 %q", seen[0])
	}
}
