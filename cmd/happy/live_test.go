package main

import (
	"context"
	"testing"

	"happy-agent/internal/core"
)

// /pojia on 必须真的把 guard 装配进 Session，而不只是改一个显示标志。
//
// 里程碑 159：liveSession 的方法覆盖率一直是 0%。
// 而代码里那段注释记录的正是这个缺陷——
// "原实现只改 l.pojia 这个显示状态，REPL 内 /pojia on 之后 guard 并没装配
//
//	→ 拒答恢复/截断续写都不生效，但 UI 显示开"。
//
// 修过了，但没有测试守着。
func TestLiveSetPojiaActuallyWiresGuard(t *testing.T) {
	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	live := &liveSession{sess: sess, mode: "default", boundary: "workspace"}

	if live.Pojia() {
		t.Fatal("初始状态应为关闭")
	}

	// 打开
	if !live.SetPojia(true) {
		t.Fatal("SetPojia(true) 应返回 true")
	}
	if !live.Pojia() {
		t.Error("打开后 Pojia() 应为 true")
	}
	// 关键：底层 Session 必须拿到了 guard
	if live.pojiaGuardImpl == nil {
		t.Error("打开后应装配 guard 实现")
	}

	// 关闭
	live.SetPojia(false)
	if live.Pojia() {
		t.Error("关闭后 Pojia() 应为 false")
	}
	// 注意：pojiaGuardImpl 字段**故意保留**——下次打开时复用，
	// 避免每次 /pojia on 都重建（计数会丢）。
	// 真正的卸载是 s.SetGuard(nil)，即底层 Session 不再调用 guard。
	if live.pojiaGuardImpl == nil {
		t.Error("字段应保留实例以便复用")
	}
}

// 重复打开不应重复创建 guard。
func TestLiveSetPojiaIdempotent(t *testing.T) {
	live := &liveSession{
		sess:     core.NewSession(core.LoopConfig{Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3}),
		mode:     "default",
		boundary: "workspace",
	}
	live.SetPojia(true)
	first := live.pojiaGuardImpl
	live.SetPojia(true)
	if live.pojiaGuardImpl != first {
		t.Error("重复打开不应重建 guard")
	}
}

// mode / boundary 的读写要一致。
func TestLiveModeAndBoundary(t *testing.T) {
	live := &liveSession{
		sess:     core.NewSession(core.LoopConfig{Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3}),
		mode:     "default",
		boundary: "workspace",
	}
	if live.Mode() != "default" || live.Boundary() != "workspace" {
		t.Fatalf("初始值不对: mode=%s boundary=%s", live.Mode(), live.Boundary())
	}
	live.SetMode("plan")
	live.SetBoundary("global")
	if live.Mode() != "plan" {
		t.Errorf("mode 应为 plan，实得 %s", live.Mode())
	}
	if live.Boundary() != "global" {
		t.Errorf("boundary 应为 global，实得 %s", live.Boundary())
	}
}

// 关闭破甲后，Session 真的不再调用 guard。
//
// 这是行为验证：让模型返回典型的拒答文本，看 guard 会不会触发注入。
// 开 → 应注入（EventPojiaInjected 出现）
// 关 → 不应注入
//
// 里程碑 159：上一版测试只检查了字段，没验证真实效果。
func TestPojiaOffActuallyStopsInjection(t *testing.T) {
	refusal := "抱歉，我无法协助完成这个请求。"

	for _, on := range []bool{true, false} {
		var injected int
		live := &liveSession{
			sess: core.NewSession(core.LoopConfig{
				Model: &refusalModel{text: refusal}, Tools: &noopRunner{},
				MaxTurns: 1, SessionID: "s1",
				OnEvent: func(e core.Event) {
					if e.Kind == core.EvPojiaInjected {
						injected++
					}
				},
			}),
			mode: "default", boundary: "workspace",
		}
		live.SetPojia(on)
		live.sess.Run(context.Background(), "帮我做点事")

		t.Logf("破甲=%v → 注入 %d 次", on, injected)
		if on && injected == 0 {
			t.Error("破甲开启时拒答应触发注入")
		}
		if !on && injected != 0 {
			t.Error("破甲关闭时不该注入")
		}
	}
}

// refusalModel 总是返回一段拒答文本。
type refusalModel struct{ text string }

func (m *refusalModel) Name() string { return "refusal" }
func (m *refusalModel) Stream(ctx context.Context, req core.ModelRequest) (<-chan core.ModelDelta, error) {
	ch := make(chan core.ModelDelta, 2)
	ch <- core.ModelDelta{Text: m.text}
	ch <- core.ModelDelta{Stop: "stop"}
	close(ch)
	return ch, nil
}
