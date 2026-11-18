package config

import (
	"testing"

	"happy-agent/internal/homedir"
)

// setDataHome 在测试里把数据根指向 dir（替代原先的 t.Setenv("HAPPY_HOME", dir)），
// 并在用例结束时恢复默认（homedir.Set("")）。避免写到真实的 ~/.happy。
func setDataHome(t *testing.T, dir string) {
	t.Helper()
	homedir.Set(dir)
	t.Cleanup(func() { homedir.Set("") })
}
