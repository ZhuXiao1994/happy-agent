package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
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
		return Result{IsError: true, Content: "Bash: 缺少 command。"}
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
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0", "CI=1")

	err := cmd.Run()

	out := normalizeOutput(stdout.String())
	errOut := normalizeOutput(stderr.String())

	if cctx.Err() == context.DeadlineExceeded {
		return Result{IsError: true, Content: fmt.Sprintf(
			"Error: 命令超时（%s）。考虑加大 timeout，或改用更快的命令。\n--- 已产生的输出 ---\n%s",
			timeout, truncate(out, truncHeadTail, 300))}
	}
	if ctx.Err() != nil {
		return Result{IsError: true, Content: "命令已取消。"}
	}

	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return Result{IsError: true, Content: fmt.Sprintf("Error: 启动命令失败: %v", err)}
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
