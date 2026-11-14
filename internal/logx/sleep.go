package logx

import "time"

// sleepMillis 是 shortSleep 的底层实现，独立成小文件以让主逻辑保持可读。
func sleepMillis(ms int) {
	if ms <= 0 {
		return
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}
