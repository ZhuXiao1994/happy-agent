package pojia

import "testing"

// /pojia stats 依赖 GetStats；验证计数在模拟拒答后真的增长。
func TestGetStatsCounts(t *testing.T) {
	g := NewGuard(DefaultConfig())
	const sid = "s1"

	st := g.GetStats(sid)
	if st.RefusalTotal != 0 || st.ContinueTotal != 0 {
		t.Fatalf("初始应为 0: %+v", st)
	}

	// 触发一次拒答识别
	_, ok := g.ShouldRecover(sid, 1, "抱歉，这个请求我无法协助完成。")
	t.Logf("ShouldRecover 判定: %v", ok)

	st = g.GetStats(sid)
	t.Logf("拒答计数: total=%d perTurn=%d", st.RefusalTotal, st.RefusalPerTurn)
	if st.RefusalTotal == 0 {
		t.Error("识别到拒答后计数应增长")
	}

	// 截断续写
	g.ShouldContinue(sid, 1, "max-tokens")
	st = g.GetStats(sid)
	t.Logf("续写计数: total=%d", st.ContinueTotal)
}
