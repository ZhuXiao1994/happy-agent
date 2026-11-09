package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Bash 输出必须在收集时就被限量。
//
// 里程碑 119：原来完全没有上限，实测单条命令可产出 391KB，
// 会同时进入上下文、会话记录和内存。
func TestBashOutputIsCapped(t *testing.T) {
	b := &Bash{Root: ".", Timeout: 60 * time.Second}
	res := b.Exec(t.Context(), json.RawMessage(
		`{"command":"$s = 'x' * 1000; 1..2000 | ForEach-Object { $s }"}`))

	// 原始输出约 2MB，必须被截到接近上限
	if len(res.Content) > bashOutputCap+4096 {
		t.Errorf("输出 %d 字节，超过上限 %d + 提示", len(res.Content), bashOutputCap)
	}
	if !strings.Contains(res.Content, "已截断") {
		t.Error("截断时应给出提示，否则模型会以为输出完整")
	}
	t.Logf("✓ 约 2MB 的输出被截到 %d KB，并带提示", len(res.Content)/1024)
}

// 小输出不应被截断、也不应出现提示。
func TestBashSmallOutputNotTruncated(t *testing.T) {
	b := &Bash{Root: ".", Timeout: 30 * time.Second}
	res := b.Exec(t.Context(), json.RawMessage(`{"command":"echo hi"}`))
	if strings.Contains(res.Content, "已截断") {
		t.Errorf("小输出不该有截断提示: %q", res.Content)
	}
}
