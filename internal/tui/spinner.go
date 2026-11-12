package tui

import (
	"fmt"
	"sync"
	"time"
)

// spinnerFrames 是 loading 动画的帧序列（单列宽，避免终端错位）。
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// spinnerMinVisible 是最短可见时长。模型秒回时 spinner 若不足这个时长就擦掉，
// 肉眼会完全看不到——满足它能让"在请求"这件事至少可感知一次。
var spinnerMinVisible = 350 * time.Millisecond

// startSpinner 在当前行原地播放"正在请求模型…"动画，返回一个幂等的停止函数。
//
// 设计要点：
//   - 只在真终端（interactive）里跑动画；否则只打一行静态提示，避免管道里刷屏。
//   - 停止函数幂等：事件 sink 首事件、Run 返回、panic 恢复都会调用，多次调用只生效一次。
//   - 停止时用 "\r\x1b[K" 擦掉整行，让后续输出（模型文本/工具行）从行首干净开始。
//   - done 通道让动画 goroutine 及时退出，不留后台协程（里程碑 177 的教训）。
//   - spinnerMinVisible：若首事件来得太快，擦行前补足最短可见时长（≤350ms），
//     保证用户能看见"正在请求模型"而不是一闪而过。
func (r *REPL) startSpinner() func() {
	if r.scr != nil {
		// 备用屏模式：spinner 的逐帧擦写会和整屏重绘打架，且重绘本身已即时反映
		// "等待中"。这里直接返回空停止函数，loading 由状态栏体现。
		return func() {}
	}
	if r.loadingStop != nil {
		return r.loadingStop // 已有 loading 在跑，复用
	}

	var once sync.Once
	var mu sync.Mutex // 保护 r.out 的并发写（ticker 帧 vs 停止擦行）
	done := make(chan struct{})
	label := "正在请求模型…"
	started := time.Now()

	if !r.interactive {
		// 非交互（管道/测试）：静态一行提示即可。
		fmt.Fprintf(r.out, "%s\n", label)
		r.out.Flush()
		stop := func() { once.Do(func() { r.loadingStop = nil }) }
		r.loadingStop = stop
		return stop
	}

	fmt.Fprintf(r.out, "\r\x1b[K%s %s", spinnerFrames[0], label)
	r.out.Flush()

	go func() {
		ticker := time.NewTicker(90 * time.Millisecond)
		defer ticker.Stop()
		i := 0
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				i = (i + 1) % len(spinnerFrames)
				mu.Lock()
				fmt.Fprintf(r.out, "\r\x1b[K%s %s", spinnerFrames[i], label)
				r.out.Flush()
				mu.Unlock()
			}
		}
	}()

	stop := func() {
		once.Do(func() {
			// 补足最短可见时长：模型秒回时也让 loading 至少露一次脸。
			if elapsed := time.Since(started); elapsed < spinnerMinVisible {
				time.Sleep(spinnerMinVisible - elapsed)
			}
			close(done)
			mu.Lock()
			fmt.Fprint(r.out, "\r\x1b[K") // 擦掉 loading 行
			r.out.Flush()
			mu.Unlock()
			r.loadingStop = nil
		})
	}
	r.loadingStop = stop
	return stop
}
