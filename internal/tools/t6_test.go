package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// T6：超时必须真正生效，即使命令会启动持有管道的原生子进程。
//
// 真实缺陷：`ping -n 200` 设 timeout=2 时实际跑了 3 分 20 秒。
// 原因：CommandContext 只杀 PowerShell；ping 是原生程序，继承了 stdout 管道，
// 它继续写，cmd.Wait() 就一直等 IO 结束。
func TestT6_TimeoutEffective(t *testing.T) {
	// 用 os.TempDir 而不是 t.TempDir()：
	// 被杀的 ping 进程可能还持有工作目录，t.TempDir 的清理会撞上占用。
	dir, _ := os.MkdirTemp("", "t6-")
	defer func() {
		time.Sleep(4 * time.Second)
		os.RemoveAll(dir)
	}()
	b := &Bash{Root: dir}
	cases := []string{
		`Start-Sleep -Seconds 30`,
		`ping -n 200 127.0.0.1`,
	}
	for _, c := range cases {
		args, _ := json.Marshal(map[string]any{"command": c, "timeout": 2})
		start := time.Now()
		res := b.Exec(context.Background(), args)
		el := time.Since(start)
		if el > 12*time.Second {
			t.Errorf("%q 超时未生效：耗时 %v（timeout 设为 2s）", c, el)
		}
		if !res.IsError || !strings.Contains(res.Content, "超时") {
			t.Errorf("%q 应报超时，实得 %q", c, res.Content)
		}
		t.Logf("%-30q 耗时 %v", c, el.Round(time.Millisecond))
	}
}

// 正常完成的命令不受影响。
func TestT6_NormalCommandUnaffected(t *testing.T) {
	b := &Bash{Root: t.TempDir()}
	args, _ := json.Marshal(map[string]any{"command": `Write-Output "hello"`, "timeout": 10})
	res := b.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("正常命令不应失败: %s", res.Content)
	}
	if !strings.Contains(res.Content, "hello") {
		t.Fatalf("应包含输出，实得 %q", res.Content)
	}
}
