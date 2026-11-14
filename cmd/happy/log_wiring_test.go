package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/logx"
)

func discardWriter() *bufio.Writer { return bufio.NewWriter(io.Discard) }

// TestLogEventWritesToFile 验证 renderEvent 路径确实把事件写进了文件日志。
//
// 这是"接线测试"：logx 自身有单测证明能写，但若 logEvent 没被 renderEvent 调用，
// 日志功能等于不存在。项目历史上多次栽在"函数写好了但没接线"（里程碑 178/183）。
func TestLogEventWritesToFile(t *testing.T) {
	dir := t.TempDir()
	lg, err := logx.Setup(logx.Options{Dir: dir, Level: "info"})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	logx.SetDefault(lg)
	defer func() { logx.SetDefault(nil); lg.Close() }()

	// 通过 renderEvent（单次任务的真实入口）喂一个工具结束事件。
	renderEvent(discardWriter(), core.Event{
		Kind:    core.EvToolEnd,
		ToolEnd: &core.ToolEndInfo{Name: "Read", Summary: "读到 3 行"},
	})

	data, err := os.ReadFile(filepath.Join(dir, "happy.log"))
	if err != nil {
		t.Fatalf("读日志失败（说明 renderEvent 未接线到 logEvent）: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "工具调用结束") {
		t.Errorf("日志应包含工具结束记录，实际:\n%s", s)
	}
	if !strings.Contains(s, "Read") {
		t.Errorf("日志应包含工具名 Read，实际:\n%s", s)
	}
}

// TestLogEventSkipsTextDelta 验证 token 流不刷日志。
func TestLogEventSkipsTextDelta(t *testing.T) {
	dir := t.TempDir()
	lg, _ := logx.Setup(logx.Options{Dir: dir, Level: "debug"})
	logx.SetDefault(lg)
	defer func() { logx.SetDefault(nil); lg.Close() }()

	logEvent(core.Event{Kind: core.EvTextDelta, Text: &core.TextDelta{Delta: "啪啦啪啦一大堆 token"}})
	data, _ := os.ReadFile(filepath.Join(dir, "happy.log"))
	if strings.Contains(string(data), "啪啦啪啦") {
		t.Errorf("EvTextDelta 不应写入日志（会刷爆），实际:\n%s", data)
	}
}

// TestCompactionLogged 验证压缩事件被记录（docs/08 §5 关键事件表要求）。
func TestCompactionLogged(t *testing.T) {
	dir := t.TempDir()
	lg, _ := logx.Setup(logx.Options{Dir: dir, Level: "info"})
	logx.SetDefault(lg)
	defer func() { logx.SetDefault(nil); lg.Close() }()

	renderEvent(discardWriter(), core.Event{Kind: core.EvCompacted, Text: &core.TextDelta{Delta: "这是一段摘要内容"}})
	data, _ := os.ReadFile(filepath.Join(dir, "happy.log"))
	if !strings.Contains(string(data), "上下文压缩") {
		t.Errorf("压缩事件应写入日志，实际:\n%s", data)
	}
}
