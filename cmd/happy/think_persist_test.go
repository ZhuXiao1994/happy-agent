package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestThinkingPersistence 验证 /think 的取值能跨"进程"存活。
//
// 背景：/think 此前只写 liveSession.thinking 内存字段，重启即恢复到默认，
// 用户设的 high 静默失效。这里模拟"设置 → 落盘 → 新进程读取"。
func TestThinkingPersistence(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	if got := loadThinking(); got != "" {
		t.Fatalf("初始应为空（默认），实际 %q", got)
	}

	// 模拟 /think high：SetThinking 应写盘。
	l := &liveSession{}
	l.SetThinking("high")

	// 新"进程"读取。
	if got := loadThinking(); got != "high" {
		t.Fatalf("重启后应读到 high，实际 %q", got)
	}

	// 文件内容确认。
	b, err := os.ReadFile(filepath.Join(home, "think"))
	if err != nil {
		t.Fatalf("think 文件应存在: %v", err)
	}
	if string(b) != "high\n" {
		t.Errorf("文件内容应为 %q，实际 %q", "high\n", string(b))
	}
}

// TestLoadThinkingRejectsInvalid 验证历史脏值不污染请求。
func TestLoadThinkingRejectsInvalid(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	cases := []struct {
		content string
		want    string
	}{
		{"ultra", ""},     // 非法值
		{"garbage\n", ""}, // 非法值
		{"high", "high"},
		{"  low  \n", "low"}, // 前后空白应被 trim
		{"off\n", "off"},
	}
	for _, c := range cases {
		os.WriteFile(filepath.Join(home, "think"), []byte(c.content), 0o644)
		if got := loadThinking(); got != c.want {
			t.Errorf("content=%q: 期望 loadThinking=%q，实际 %q", c.content, c.want, got)
		}
	}
}

// TestReviewFixtureMaxThinkingAcceptsPersistence 复现并回归验证 P2-01：
// max 思考档必须在配置校验、持久化写入、重启加载（loadThinking）与 Web/TUI 间保持一致。
func TestReviewFixtureMaxThinkingAcceptsPersistence(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	if !validThinkingLevels["max"] {
		t.Fatalf("P2-01 缺陷：validThinkingLevels 未接受 max 思考档")
	}

	l := &liveSession{}
	l.SetThinking("max")
	if got := loadThinking(); got != "max" {
		t.Fatalf("P2-01 缺陷：重启后 loadThinking() = %q，期望 max", got)
	}
}
