package main

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"happy-agent/internal/core"
)

// TestP101_IncompleteAndFilterReasonConsistentAcrossCLIAndWeb 验证
// content-filter 与 incomplete-stop 在 CLI 与 Web 渲染链路都有一致的非空告警说明，
// 不会被静默当作正常完成处理（TUI 侧见 internal/tui/sinkcov_test.go）。
func TestP101_IncompleteAndFilterReasonConsistentAcrossCLIAndWeb(t *testing.T) {
	reasons := []struct {
		reason  string
		wantSub string
	}{
		{"content-filter", "内容过滤"},
		{"incomplete-stop", "结束原因"},
	}

	for _, tc := range reasons {
		res := &core.TurnResult{Reason: tc.reason, Final: "部分文本"}

		// 1. CLI & Web 共享 reasonText
		txt := reasonText(res)
		if !strings.Contains(txt, tc.wantSub) {
			t.Errorf("CLI/Web reasonText(%q) = %q，期望包含 %q", tc.reason, txt, tc.wantSub)
		}

		// 2. CLI 单次渲染输出
		var cliOut bytes.Buffer
		w := bufio.NewWriter(&cliOut)
		renderEvent(w, core.Event{Kind: core.EvTurnFinished, Finished: res})
		w.Flush()
		if !strings.Contains(cliOut.String(), tc.wantSub) {
			t.Errorf("CLI renderEvent(%q) = %q，期望包含 %q", tc.reason, cliOut.String(), tc.wantSub)
		}
	}
}
