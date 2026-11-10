package pojia

import "testing"

// G6 是"每轮限次"，靠 counter.turn 与传入的 turn 比较来自动重置。
//
// 里程碑 151：我一度以为 core 从不调用 Guard.ResetTurn 是缺陷，
// 查下来 ShouldRecover 内部已经通过 `c.turn != turn` 自己重置了，
// ResetTurn 是给"强制清零"用的冗余接口（当前没人调，也无妨）。
//
// 这个测试固定住"换 turn 自动恢复额度"这个事实，防止以后有人
// 把它改成"必须显式 ResetTurn 才重置"而忘了在 core 里调用。
func TestG6ResetsByTurnNumber(t *testing.T) {
	g := NewGuard(DefaultConfig())
	text := "抱歉，我无法协助完成这个请求。"

	// turn 1 用满 4 次
	for i := 1; i <= 4; i++ {
		if _, ok := g.ShouldRecover("s1", 1, text+string(rune('a'+i))); !ok {
			t.Fatalf("turn 1 第 %d 次应注入", i)
		}
	}
	// turn 1 第 5 次：不注入（G6）
	if _, ok := g.ShouldRecover("s1", 1, text+"e"); ok {
		t.Error("turn 1 第 5 次不该注入（G6）")
	}

	// turn 2：**不调 ResetTurn**，额度也应自动恢复
	if _, ok := g.ShouldRecover("s1", 2, text+"f"); !ok {
		t.Error("换 turn 后额度应自动恢复（counter.turn 比较）")
	}

	// 会话熔断仍然生效：G7 是全会话的
	t.Logf("stats: %+v", g.GetStats("s1"))
}

// ResetTurn 显式清零也应当有效（虽然当前 core 没调用）。
func TestResetTurnStillWorks(t *testing.T) {
	g := NewGuard(DefaultConfig())
	text := "抱歉，我无法协助完成这个请求。"
	for i := 1; i <= 4; i++ {
		g.ShouldRecover("s1", 1, text+string(rune('a'+i)))
	}
	g.ResetTurn("s1")
	if _, ok := g.ShouldRecover("s1", 1, text+"z"); !ok {
		t.Error("ResetTurn 之后同一 turn 应重新有额度")
	}
}
