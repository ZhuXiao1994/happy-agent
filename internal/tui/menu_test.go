//go:build windows

package tui

import (
	"bytes"
	"strings"
	"testing"
)

// 从 REPL 的输出缓冲里取出本轮内容（先 Flush）。
func takeOut(t *testing.T, r *REPL, buf *bytes.Buffer) string {
	t.Helper()
	r.out.Flush()
	s := buf.String()
	buf.Reset()
	return s
}

// 菜单重画必须先上移 prev 行再清屏，否则会累加（用户实测 bug）。
func TestDrawMenuClearsPreviousLines(t *testing.T) {
	fs := &fakeSession{}
	r, buf := newTestREPL(fs, "")

	n := r.drawMenu("标题:", []string{"a", "b"}, 0, 0)
	got := takeOut(t, r, buf)
	if strings.Count(got, "\x1b[A") != 0 {
		t.Errorf("prev=0 不应上移，实得:\n%q", got)
	}
	if n != 4 {
		t.Errorf("应返回 4 行（标题+2项+提示），实得 %d", n)
	}

	r.drawMenu("标题:", []string{"a", "b"}, 1, 4)
	got2 := takeOut(t, r, buf)
	if strings.Count(got2, "\x1b[A") != 4 {
		t.Errorf("prev=4 应上移 4 行，实得 %d:\n%q", strings.Count(got2, "\x1b[A"), got2)
	}
	if !strings.Contains(got2, "\x1b[J") {
		t.Errorf("应清到屏幕底，实得:\n%q", got2)
	}
}

// 高亮项应带 ▶ 标记，未选中不带。
func TestDrawMenuHighlightsSelection(t *testing.T) {
	fs := &fakeSession{}
	r, buf := newTestREPL(fs, "")
	r.drawMenu("t", []string{"first", "second"}, 1, 0)
	got := takeOut(t, r, buf)

	var firstLine, secondLine string
	for _, ln := range strings.Split(got, "\r\n") {
		if strings.Contains(ln, "first") {
			firstLine = ln
		}
		if strings.Contains(ln, "second") {
			secondLine = ln
		}
	}
	if strings.Contains(firstLine, "▶") {
		t.Errorf("未选中项不应有 ▶: %q", firstLine)
	}
	if !strings.Contains(secondLine, "▶") {
		t.Errorf("选中项应有 ▶: %q", secondLine)
	}
}
