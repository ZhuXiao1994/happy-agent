package tui

import (
	"bufio"
	"os"
	"testing"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/tui/style"
)

// 测真实 REPL sink 的每事件耗时（决定反压是否成为实际问题）。
func TestREPLSinkSpeed(t *testing.T) {
	style.Init(true)
	f, err := os.CreateTemp(t.TempDir(), "sink-*.txt")
	if err != nil {
		t.Skipf("无法创建临时文件: %v", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()

	r := &REPL{out: bufio.NewWriter(f)}

	sink := r.EventSink()
	start := time.Now()
	for i := 0; i < 1000; i++ {
		sink(core.Event{Kind: core.EvTextDelta, Text: &core.TextDelta{Delta: "x"}})
	}
	elapsed := time.Since(start)
	per := elapsed / 1000
	r.out.Flush()

	t.Logf("1000 个文本增量耗时 %v（平均 %v/事件）", elapsed, per)
	if per > 200*time.Microsecond {
		t.Errorf("sink 过慢：%v/事件，会明显反压循环", per)
	}
}
