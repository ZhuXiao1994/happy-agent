package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Bash 执行 shell 命令（docs/03 §7）。
type Bash struct {
	Root    string
	Timeout time.Duration // 默认 120s
}

func (t *Bash) Name() string   { return "Bash" }
func (t *Bash) Parallel() bool { return false }
func (t *Bash) Describe() string {
	return "Executes a shell command and returns its output. On Windows the shell is PowerShell; " +
		"on Unix it is bash. Commands run in the project root. " +
		"Use Read/Edit/Write/Glob/Grep for single-file reads and edits. " +
		"BUT for aggregate queries across many files (counting, sorting by size or line count, dedup, " +
		"summing, finding largest/most-used), one shell command is far faster than reading files one by one. " +
		"Prefer non-interactive commands."
}
func (t *Bash) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "Shell command to execute."},
    "timeout": {"type": "integer", "description": "Timeout in seconds. Default 120, max 600."}
  },
  "required": ["command"]
}`)
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

func (t *Bash) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a bashArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Bash: 参数解析失败: " + err.Error()}
	}
	if strings.TrimSpace(a.Command) == "" {
		return Result{IsError: true, Content: "Bash: " + missingParam(t.Schema(), "command")}
	}

	timeout := t.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	if a.Timeout > 0 {
		timeout = time.Duration(a.Timeout) * time.Second
	}
	if timeout > 600*time.Second {
		timeout = 600 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	exe, flag := shellFor()
	cmd := exec.CommandContext(cctx, exe, append(flag, a.Command)...)
	if t.Root != "" {
		cmd.Dir = t.Root
	}
	// 非交互：不提供 stdin
	cmd.Stdin = nil
	// 输出必须**在收集时就限量**，不能等收集完再截断。
	//
	// 里程碑 119：Bash 输出原来完全没有上限。实测一条
	// `1..5000 | ForEach-Object { 'x'*1000 }` 就产出 391KB，
	// 而 `Get-ChildItem -Recurse | Get-Content` 这类命令能轻松上 MB。
	// 这份内容会同时进入：模型上下文、会话记录文件、进程内存。
	// 一个 100 轮的会话最坏能积累到几十 MB 记录。
	//
	// cappedBuffer 超过上限后停止累积，但继续"吃掉"写入，
	// 保证子进程不会因为管道写满而阻塞（那会让命令永远跑不完）。
	stdout := newCappedBuffer(bashOutputCap)
	stderr := newCappedBuffer(bashStderrCap)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0", "CI=1")

	// T6：超时要杀整棵进程树，不能只杀直接子进程。
	//
	// 真实缺陷：`ping -n 200` 设 timeout=2 时实际跑了 3 分 20 秒。
	// 原因：CommandContext 只杀 PowerShell，而 ping 是原生程序、
	// 继承了 stdout 管道；它继续往管道写，cmd.Run() 就一直等 IO 结束。
	// 用户看到的是"超时根本没生效"。
	if err := cmd.Start(); err != nil {
		return Result{IsError: true, Content: "Error: 启动命令失败: " + err.Error()}
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-cctx.Done():
		// 超时/取消。顺序很重要：
		//   1) 立刻 Kill 直接子进程 —— 保证快速返回
		//   2) 取走 pid 后**先等它真的退出**（最多 2 秒）
		//   3) 再异步清残余子树，并且只在 pid 还有活着的子进程时才清
		//
		// 里程碑 117 修：原来 Kill 之后立刻 `go killResidualTree(pid)`。
		// 但 Kill 是异步的，Task实现 里对"刚被 Kill 掉的 pid"跑
		// `taskkill /T /F` 会白等——实测对已退出的 pid 要 5.7 秒，
		// 在 ping -n 200 之类场景下实测 28 秒。
		// 每次超时留一个卡在 taskkill 里的 goroutine，反复超时就会堆积
		// （实测 8 次超时后 goroutine 从 3 涨到 11，且临时目录删不掉）。
		_ = cmd.Process.Kill()
		pid := cmd.Process.Pid

		select {
		case waitErr = <-waitDone:
			// 主进程确实退出了。孙进程可能还在，交给后台清理。
			go killResidualTree(pid)
		case <-time.After(2 * time.Second):
			// 孙进程仍占着管道：不再等，直接按超时返回。
			// 输出缓冲区已经拿到的内容仍然可用。
			// 这种情况下 pid 可能还没退出，也交给后台清理。
			go killResidualTree(pid)
			waitErr = cctx.Err()
		}
	}

	out := normalizeOutput(stdout.String())
	errOut := normalizeOutput(stderr.String())
	if stdout.wasTruncated() {
		out += fmt.Sprintf("\n\n[Bash 输出超过 %dKB 已截断。需要完整内容请用 Read 分段读，或缩小命令范围]",
			bashOutputCap/1024)
	}
	if stderr.wasTruncated() {
		errOut += fmt.Sprintf("\n\n[stderr 超过 %dKB 已截断]", bashStderrCap/1024)
	}
	_ = waitErr

	if cctx.Err() == context.DeadlineExceeded {
		return Result{IsError: true, Content: fmt.Sprintf(
			"Error: 命令超时（%s）。考虑加大 timeout，或改用更快的命令。\n--- 已产生的输出 ---\n%s",
			timeout, truncate(out, truncHeadTail, 300))}
	}
	if ctx.Err() != nil {
		return Result{IsError: true, Content: "命令已取消。"}
	}

	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return Result{IsError: true, Content: fmt.Sprintf("Error: 启动命令失败: %v", waitErr)}
		}
	}

	if exitCode == 0 {
		body := strings.TrimRight(out, "\n")
		if strings.TrimSpace(errOut) != "" {
			body += "\n[stderr]\n" + strings.TrimRight(errOut, "\n")
		}
		if body == "" {
			body = "(命令成功，无输出)"
		}
		return Result{Content: truncate(body, truncHeadTail, 400)}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Error: 命令失败，退出码 %d\n", exitCode)
	b.WriteString("stdout:\n")
	b.WriteString(truncate(strings.TrimRight(out, "\n"), truncHeadTail, 200))
	b.WriteString("\nstderr:\n")
	b.WriteString(truncate(strings.TrimRight(errOut, "\n"), truncHeadTail, 200))
	fmt.Fprintf(&b, "\n命令运行目录: %s\n提示: 分析上面的错误信息，修正后重试。", t.Root)
	return Result{IsError: true, Content: b.String()}
}

// shellFor 按平台选择 shell（docs/03 §7.1）。
func shellFor() (exe string, flags []string) {
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			return p, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
				"[Console]::OutputEncoding=[Text.Encoding]::UTF8;"}
		}
		if p, err := exec.LookPath("powershell.exe"); err == nil {
			return p, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
				"[Console]::OutputEncoding=[Text.Encoding]::UTF8;"}
		}
		return "cmd.exe", []string{"/C"}
	}
	return "bash", []string{"-lc"}
}

// normalizeOutput 处理换行与编码问题（GBK 回退见 docs/03 §7.3）。
func normalizeOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	// S13：Windows 上 cmd/type 等老工具常输出 GBK 而非 UTF-8。
	// 本项目零依赖（不引入 x/text），没法做 GBK→UTF-8 转换，
	// 但至少要让模型知道"这段是乱码，别当内容理解"，并给出解决办法。
	if !utf8.ValidString(s) {
		return "[注意] 输出不是合法的 UTF-8（很可能是 GBK/ANSI 编码的中文）。\n" +
			"下面是原始字节，请勿据此判断内容；需要正确中文请改用 PowerShell 的 " +
			"`Get-Content -Encoding UTF8`，或在命令前加 " +
			"`[Console]::OutputEncoding=[System.Text.Encoding]::UTF8`。\n" +
			"---- 原始输出开始 ----\n" + s
	}
	return s
}

// killResidualTree 异步清理残余进程树（docs/03 §7.2 / docs/05 T6）。
//
// 只杀直接子进程不够：Windows 上 `ping`/`node` 这类原生程序会继承
// stdout 管道，父 shell 被杀后它们仍在写，调用方的 Wait() 会一直阻塞。
// killResidualTree 清理一个已 Kill 进程的子树。
//
// **必须带超时**（里程碑 117）。实测：
//   - 对"已经退出的 pid"跑 `taskkill /T /F` 会白等 5.7 秒
//   - `ping -n 200` 那种场景下实测 28 秒
//
// 而它是在 goroutine 里跑的，反复超时就会堆积：
// 8 次超时后 goroutine 从 3 涨到 11，临时目录还因为文件被占用而删不掉。
//
// 2 秒足够 taskkill 走完正常路径；超时就放弃——
// 残余进程本身会在父进程死后被系统回收，不值得为它卡住一个 goroutine。
func killResidualTree(pid int) {
	if runtime.GOOS != "windows" {
		return // Unix 上进程组已随父进程退出，通常无残余
	}
	p, err := exec.LookPath("taskkill")
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, p, "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// bashOutputCap / bashStderrCap 是单次命令收集的输出上限。
//
// 512KB 与 Read 的上限一致：足够覆盖正常命令输出，
// 又不会让一次 Bash 调用就吃掉大半上下文预算。
const (
	bashOutputCap = 512 * 1024
	bashStderrCap = 64 * 1024
)

// cappedBuffer 是带容量上限的 io.Writer。
//
// 超过上限后**继续接收写入但丢弃数据**——这一点很重要：
// 如果直接返回错误或停止读取，子进程写管道时会阻塞，
// 命令会卡到超时为止，看起来像"命令挂死"。
type cappedBuffer struct {
	buf       bytes.Buffer
	cap       int
	truncated bool
}

func newCappedBuffer(limit int) *cappedBuffer {
	return &cappedBuffer{cap: limit}
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	remain := c.cap - c.buf.Len()
	if remain <= 0 {
		c.truncated = true
		return len(p), nil // 假装写成功，实际丢弃
	}
	if len(p) > remain {
		c.buf.Write(p[:remain])
		c.truncated = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }

// wasTruncated 报告是否发生过截断。
func (c *cappedBuffer) wasTruncated() bool { return c.truncated }
