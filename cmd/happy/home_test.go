package main

import (
	"testing"

	"happy-agent/internal/homedir"
)

// setTestHome 在测试里把数据根指向 dir（替代原先的 t.Setenv("HAPPY_HOME", dir)），
// 用例结束恢复默认。避免写到真实的 ~/.happy。
func setTestHome(t *testing.T, dir string) {
	t.Helper()
	homedir.Set(dir)
	t.Cleanup(func() { homedir.Set("") })
}
