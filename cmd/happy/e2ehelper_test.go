//go:build e2e

package main

// 为 e2e 测试提供统一的、带超时的子进程执行helper。
//
// 动因：曾出现 `go test -tags e2e` 整体卡满 600s 而无法定位是哪个测试的问题。
// 根因是部分测试用 exec.Command 且无超时——子进程挂住时整个测试套挂住。
// 统一改为 CommandContext + 超时后，失败会指明具体测试。

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isModelsProbe 判断 mock 收到的请求是不是 /models 能力探测。
//
// 里程碑 222 起 happy 在启动 / 切模型 / 切 provider 时会探针网关的 /models
// 取上下文窗口。e2e 的 mock server 原本把所有请求都当模型调用；不排除这个探测，
// "模型只被调用 N 次"、请求体顺序与条数等断言会全部错位。
func isModelsProbe(r *http.Request) bool {
	return strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/models")
}

// e2eTimeout 是单个 e2e 子进程的默认超时。
const e2eTimeout = 90 * time.Second

// repoRootDir 返回仓库根目录（cmd/happy 上两级）。
func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(wd))
}

// happyBin 返回已构建的 happy 二进制路径；不存在则跳过测试。
func happyBin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(repoRootDir(t), "happy.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("先运行 go build -o happy.exe ./cmd/happy: %v", err)
	}
	return bin
}

// runHappyCmd 带超时地运行 happy，返回组合输出。
// 超时会明确报出「哪个测试的子进程挂住」。
func runHappyCmd(t *testing.T, args []string, env []string, stdin string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), e2eTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, happyBin(t), args...)
	cmd.Env = append(os.Environ(), env...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("happy 子进程超时（%v）— args=%v\n已产生输出:\n%s", e2eTimeout, args, out)
	}
	return string(out), err
}
