package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// cappedBuffer 必须继续"吃掉"超限的写入，否则子进程写管道会阻塞。
// 这里用一条会产生 20MB 输出的命令验证：它必须正常结束，不能卡到超时。
func TestBashLargeOutputDoesNotHang(t *testing.T) {
	b := &Bash{Root: ".", Timeout: 45 * time.Second}
	sw := time.Now()
	res := b.Exec(t.Context(), json.RawMessage(
		`{"command":"$s = 'x' * 1000; 1..20000 | ForEach-Object { $s }"}`))
	elapsed := time.Since(sw)

	t.Logf("约 20MB 输出：耗时 %v，返回 %d KB", elapsed.Round(time.Millisecond), len(res.Content)/1024)
	t.Logf("是否超时: %v", strings.Contains(res.Content, "命令超时"))

	if strings.Contains(res.Content, "命令超时") {
		t.Errorf("大输出导致子进程阻塞、命令超时——cappedBuffer 没有继续读取")
	}
	if elapsed > 40*time.Second {
		t.Errorf("耗时 %v，接近超时上限，可能部分阻塞", elapsed)
	}
	if !strings.Contains(res.Content, "已截断") {
		t.Errorf("应立即截断并提示")
	}
}
