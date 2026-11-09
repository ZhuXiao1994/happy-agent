package pojia

import (
	"fmt"
	"sync"
	"testing"
)

// 高强度压力测试：Go 运行时会检测未加锁的 map 并发写并 fatal error。
// 这个测试能跑通 = guard 的 ref/con 两个 map 确实是安全的。
func TestGuardMapSafetyStress(t *testing.T) {
	g := NewGuard(DefaultConfig())
	var wg sync.WaitGroup
	// 100 goroutine × 30 轮 × 20 个不同会话，全部同时打
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for turn := 1; turn <= 30; turn++ {
				for sid := 0; sid < 20; sid++ {
					id := fmt.Sprintf("s%d", sid)
					g.ShouldRecover(id, turn, "抱歉，我无法协助完成这个请求。")
					g.ShouldContinue(id, turn, "max_tokens")
					g.GetStats(id)
				}
			}
		}(i)
	}
	wg.Wait()
	t.Log("100 × 30 × 20 = 60000 次调用，无 concurrent map writes")
}
