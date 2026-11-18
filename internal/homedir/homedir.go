// Package homedir 是"数据根目录"的单一事实源。
//
// 背景（2026-11-18）：早期用 HAPPY_HOME 环境变量传递数据根，并被 config/session/
// pojia/cmd 多处直接读取。但它带来两个问题：
//  1. 数据目录跟着"启动位置"漂移（曾在 build/ 里启动就把 .happy 建到 build/）；
//  2. 回退链的每一个候选都可能不可写，环境一坏程序就起不来。
//
// 现在改为：**数据根恒定 = <用户主目录>/.happy**（Windows: C:\Users\<u>\.happy，
// Linux/macOS: /home|Users/<u>/.happy），三平台语义统一。
//   - 不再读取任何 HAPPY_HOME 环境变量；
//   - 需要用其它目录（测试隔离 / 极少数高级场景）时，通过 Set() 显式设定；
//   - 各包统一调 Get()，不再各自 getenv。
//
// 这是一个进程内全局。main 启动早期可 Set；测试用 Set(t.TempDir()) 隔离，
// 避免写到真实的 ~/.happy。
package homedir

import (
	"os"
	"path/filepath"
	"sync"
)

var (
	mu       sync.RWMutex
	override string // 非空时优先（仅供进程内 Set 使用，不来自环境变量）
)

// Get 返回数据根目录。
//
// 优先级：
//  1. Set() 设定的进程内覆盖；
//  2. 环境变量 HAPPY_TEST_HOME（**仅测试专用**：e2e 子进程用它在临时目录隔离，
//     正常用户永远不会设这个变量——它不是面向用户的 HAPPY_HOME，那个已彻底移除）；
//  3. <用户主目录>/.happy（三平台统一）；
//  4. 相对 ".happy"（UserHomeDir 失败的极端兜底）。
func Get() string {
	mu.RLock()
	if override != "" {
		d := override
		mu.RUnlock()
		return d
	}
	mu.RUnlock()
	// 测试专用隔离钩子：只影响 e2e 子进程，不影响真实用户。
	if h := os.Getenv("HAPPY_TEST_HOME"); h != "" {
		return h
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".happy")
	}
	// UserHomeDir 失败几乎不可能；退相对路径只会让程序"能起来但数据乱"，可接受兜底。
	return ".happy"
}

// Set 覆盖数据根（进程内）。传空串恢复默认（~/.happy）。
//
// 用途：main 在需要时固定数据根；测试隔离真实用户目录。**不是**环境变量入口。
func Set(dir string) {
	mu.Lock()
	override = dir
	mu.Unlock()
}
