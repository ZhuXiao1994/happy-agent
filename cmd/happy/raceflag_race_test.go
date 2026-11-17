//go:build race

package main

// raceEnabled 为 true 表示当前以 `go test -race` 编译。用于让"刻意制造数据竞争"
// 的自证测试（raceprobe_test.go 的 DetectsUnlockedTear）在 race 模式下自动跳过，
// 避免它污染官方 race 检测器的输出。见 docs/15 §6.4。
const raceEnabled = true
