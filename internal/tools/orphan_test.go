package tools

import (
	"context"
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// countPing 用 tasklist 数当前存活的 PING.EXE 进程数。
//
// 用 tasklist 而不是查 Go 进程表：孙进程已是 OS 层进程，Go runtime 看不到。
// 注意：
//   - 必须用绝对路径 C:\Windows\System32\tasklist.exe。经 cmd.exe 起
//     `tasklist /FI "IMAGENAME eq ..."` 会因引号解析把 eq 当非法参数（exit 1）。
//   - 参数以数组形式传，不拼字符串，避免同样的引号问题。
func countPing(t *testing.T) int {
	t.Helper()
	tk := `C:\Windows\System32\tasklist.exe`
	if _, err := exec.LookPath(tk); err != nil {
		t.Skipf("tasklist 不可用，跳过孤儿进程检查: %v", err)
	}
	out, err := exec.Command(tk, "/FI", "IMAGENAME eq PING.EXE", "/NH").Output()
	if err != nil {
		t.Skipf("tasklist 不可用，跳过孤儿进程检查: %v", err)
	}
	return strings.Count(string(out), "PING.EXE")
}

// TestBash_TimeoutKillsGrandchildren 验证超时后孙进程被清理，不留孤儿。
//
// 里程碑 177：这是与 TestBashNoGoroutineLeak 互补的一条——后者只查 goroutine
// 增长（拷贝 goroutine 泄漏），本测试查**孤儿进程**（孙进程残留）。
// 二者是两条独立的失败路径：
//   - 用 io.Writer 接 Stdout → goroutine 泄漏（前一个测试抓）
//   - 用 exec.CommandContext → 只杀主进程、孙进程变孤儿（本测试抓）
//
// 变异验证：把 exec.Command 改回 exec.CommandContext(cctx,...)，本测试必须变红。
func TestBash_TimeoutKillsGrandchildren(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 有 PING.EXE 进程名语义")
	}
	// 先清掉可能已有的 PING.EXE（其它测试/上一轮遗留），保证基线干净。
	//
	// 里程碑 187 修：原实现只对残留打警告、却仍用"绝对是否 >0"断言，导致
	// 别的测试留下 ping 时本测试误判为"孙进程未清理"（flaky）。这里改为
	// 测前真清理 + 确认基线为 0；清不掉就 skip（环境不允许，不是代码问题）。
	exec.Command("cmd.exe", "/c", "taskkill /F /IM PING.EXE").Run()
	time.Sleep(500 * time.Millisecond)
	if base := countPing(t); base > 0 {
		t.Skipf("测前清理后仍有 %d 个 PING.EXE，无法建立干净基线，跳过", base)
	}

	dir := t.TempDir()
	b := &Bash{Root: dir, Timeout: 500 * time.Millisecond}
	for i := 0; i < 4; i++ {
		b.Exec(context.Background(), json.RawMessage(`{"command":"ping -n 200 127.0.0.1"}`))
	}
	// 给 taskkill 的清理一点时间落定（killTree 是同步的，但 OS 回收进程需瞬时）。
	time.Sleep(2 * time.Second)

	if n := countPing(t); n > 0 {
		// 兜底清理，避免污染后续测试/CI。
		exec.Command("cmd.exe", "/c", "taskkill /F /IM PING.EXE").Run()
		t.Errorf("超时后残留 %d 个孤儿 PING 进程，孙进程未被清理（怀疑退回了 exec.CommandContext，只杀主进程）", n)
	}
}
