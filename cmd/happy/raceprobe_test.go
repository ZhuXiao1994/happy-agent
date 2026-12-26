package main

import (
	"sync"
	"sync/atomic"
	"testing"
)

// 里程碑 A5：struct 字段竞态探针（docs/15 §6.4）。
//
// 本机没有 gcc，`go test -race` 不可用；map 竞态有运行时 fatal 兜底，
// 但 **struct 字段的撕裂读（torn read）没有任何运行时检测**。
// 这里用"成对写 + 一致性检查"的探针手法补上这一块：
//
//   - 写方维护不变量 b == a+1（成对写两个字段）；
//   - 读方反复读 a、b，检查 b == a+1 是否成立；
//   - 若两个字段的写入不是原子的（缺锁），读方必然抓到 b != a+1 的撕裂瞬间。
//
// 关键：探针必须先自证"能抓到竞态"，否则"没抓到"不能说明任何事。

// tornPair 是一对必须原子更新的字段（不变量：b == a+1）。
type tornPair struct {
	a, b int64
}

// probeUnlocked 用无锁方式成对写，验证探针能检出撕裂。
// 返回观测到的撕裂次数（应 > 0，证明探针有效）。
func probeUnlocked(iterations int) int64 {
	var p tornPair
	var torn int64
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			p.a = int64(i)     // 故意不加锁、成对写
			p.b = int64(i) + 1 // 撕裂窗口就在这两行之间
		}
	}()

	// 多个读方放大撕裂概率。
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				a := p.a
				b := p.b
				if b != a+1 && a != 0 { // a==0 是初始态，b 可能尚未写
					atomic.AddInt64(&torn, 1)
				}
			}
		}()
	}
	wg.Wait()
	return torn
}

// pairedStruct 是加了锁的正确实现（不变量：b == a+1）。
type pairedStruct struct {
	mu   sync.Mutex
	a, b int64
}

func (p *pairedStruct) set(v int64) {
	p.mu.Lock()
	p.a = v
	p.b = v + 1
	p.mu.Unlock()
}

func (p *pairedStruct) get() (int64, int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.a, p.b
}

// TestRaceProbe_DetectsUnlockedTear 自证：探针在无锁实现上必须抓到撕裂。
//
// 如果这条测试抓不到任何撕裂，说明探针本身失效——那么下面用它检测
// liveSession"没抓到"就毫无意义。这是"检测器的检测器"。
func TestRaceProbe_DetectsUnlockedTear(t *testing.T) {
	// 在 `go test -race` 下跳过：本测试**故意制造数据竞争**（无锁成对写）来证明
	// 自制探针有效。但 `-race` 的官方检测器看到这段必然报 DATA RACE 并判 FAIL——
	// 那会污染"产品代码零竞态"的结论。race 模式下官方检测器已接管，不需要这个
	// 自制探针自证，故 skip。非 race 模式（普通 `go test`）仍完整运行本测试。
	if raceEnabled {
		t.Skip("在 -race 模式下跳过：本测试刻意制造 race 以自证探针，会干扰官方检测器")
	}
	torn := probeUnlocked(2_000_000)
	if torn == 0 {
		t.Fatal("探针未能检出无锁成对写的撕裂——探针失效，后续 A5 结论不可信")
	}
	t.Logf("无锁实现下检出 %d 次撕裂（探针有效）", torn)
}

// TestRaceProbe_LockedStructNoTear 用同一探针压正确实现，应 0 撕裂。
func TestRaceProbe_LockedStructNoTear(t *testing.T) {
	var p pairedStruct
	var wg sync.WaitGroup
	var torn int64

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1_000_000; i++ {
			p.set(int64(i))
		}
	}()
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1_000_000; i++ {
				a, b := p.get()
				if a != 0 && b != a+1 {
					atomic.AddInt64(&torn, 1)
				}
			}
		}()
	}
	wg.Wait()
	if torn != 0 {
		t.Fatalf("加锁实现不应出现撕裂，实得 %d 次", torn)
	}
}

// TestRaceProbe_LiveSessionConcurrentModeBoundary 对真实并发结构 liveSession
// 施加读写压力：并发 SetMode/SetBoundary 与读 Mode/Boundary。
//
// liveSession 的这两个字段由 mu 保护（见 live.go）。这里不断言"成对一致"
// （两个独立字段本就无成对不变量），而是断言：高并发读写期间，
// 读到的 mode/boundary 永远落在已知取值集合内——一旦出现撕裂/数据竞争，
// 读到的是脏字符串或触发运行时 map/内存错误（无 -race 时表现为 panic 或非法值）。
func TestRaceProbe_LiveSessionConcurrentModeBoundary(t *testing.T) {
	live := &liveSession{mode: "default", boundary: "workspace"}
	modes := []string{"plan", "default", "yolo", "goal", "loop"}
	boundaries := []string{"workspace", "global"}
	validMode := map[string]bool{"plan": true, "build": true, "default": true, "yolo": true, "goal": true, "loop": true}
	validBoundary := map[string]bool{"workspace": true, "global": true}

	var wg sync.WaitGroup
	var bad int64
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 200000; i++ {
				live.SetMode(modes[(i+w)%len(modes)])
				live.SetBoundary(boundaries[(i+w)%len(boundaries)])
			}
		}(w)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200000; i++ {
				if m := live.Mode(); !validMode[m] {
					atomic.AddInt64(&bad, 1)
				}
				if b := live.Boundary(); !validBoundary[b] {
					atomic.AddInt64(&bad, 1)
				}
			}
		}()
	}
	wg.Wait()
	if bad != 0 {
		t.Fatalf("并发读到非法 mode/boundary %d 次（疑似数据竞争/撕裂）", bad)
	}
}
