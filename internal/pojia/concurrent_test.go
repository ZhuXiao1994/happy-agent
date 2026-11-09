package pojia

import (
	"fmt"
	"sync"
	"testing"
)

func TestGuardConcurrentSessions(t *testing.T) {
	g := NewGuard(DefaultConfig())
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			sid := fmt.Sprintf("s%d", n%5) // 故意共用 5 个会话，制造竞争
			for turn := 1; turn <= 10; turn++ {
				g.ShouldRecover(sid, turn, "抱歉，我无法协助完成这个请求。")
				g.ShouldContinue(sid, turn, "max_tokens")
				g.GetStats(sid)
				g.ResetTurn(sid)
				g.RefundRecover(sid)
			}
		}(i)
	}
	wg.Wait()
	t.Log("50 goroutine × 10 轮 × 5 个方法 完成，无 panic")
}
