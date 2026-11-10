package main

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"happy-agent/internal/core"
)

// 压缩发生时必须给用户一行提示。
//
// 里程碑 133：renderEvent 处理了 7 种事件，唯独漏了 EvCompacted，
// 用户完全不知道上下文被压缩过，会困惑"为什么模型忘了前面的话"。
func TestRenderEventShowsCompacted(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	renderEvent(w, core.Event{
		Kind: core.EvCompacted,
		Text: &core.TextDelta{Delta: "这是一段两百字左右的摘要文本……"},
	})
	w.Flush()

	out := buf.String()
	if !strings.Contains(out, "上下文已压缩") {
		t.Errorf("压缩时应提示用户，实际输出: %q", out)
	}
	if !strings.Contains(out, "摘要") {
		t.Errorf("应说明摘要长度，实际输出: %q", out)
	}
	t.Logf("输出: %s", strings.TrimSpace(out))
}
