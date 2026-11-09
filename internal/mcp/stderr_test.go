package mcp

import (
	"strings"
	"testing"
)

// server 启动失败时，必须把它的 stderr 回显给用户。
// 否则用户只看到"server 已断开"，无从排查（里程碑 78）。
func TestConnectFailureIncludesStderr(t *testing.T) {
	// 用一个立即失败并往 stderr 写东西的命令
	c, err := Connect(t.Context(), Server{
		Name:    "badserver",
		Command: "cmd",
		Args:    []string{"/c", "echo 这是错误原因 1>&2 & exit /b 1"},
	})
	if err == nil {
		if c != nil {
			c.Close()
		}
		t.Skip("该命令未失败，无法验证")
	}

	msg := err.Error()
	if !strings.Contains(msg, "错误原因") && !strings.Contains(msg, "server 输出") {
		t.Errorf("错误信息里应包含 server 的 stderr，实得: %s", msg)
	} else {
		t.Logf("错误信息:\n%s", msg)
	}
}

// ringBuffer 只保留最近 N 行。
func TestRingBufferLimits(t *testing.T) {
	r := &ringBuffer{maxLines: 3}
	for i := 0; i < 10; i++ {
		r.Write([]byte("line" + string(rune('0'+i)) + "\n"))
	}
	got := r.String()
	lines := strings.Split(got, "\n")
	if len(lines) != 3 {
		t.Fatalf("应只保留 3 行，实得 %d 行:\n%s", len(lines), got)
	}
	if !strings.Contains(got, "line9") {
		t.Errorf("应保留最新的行，实得:\n%s", got)
	}
}

// 不完整行（无换行结尾）不应被当成完整行。
func TestRingBufferPartialLine(t *testing.T) {
	r := &ringBuffer{maxLines: 5}
	r.Write([]byte("complete\npartial"))
	got := r.String()
	if strings.Contains(got, "partial") {
		t.Errorf("未以换行结尾的内容不应算作一行: %q", got)
	}
}
