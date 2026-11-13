package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	// 里程碑 177：**不能**用 exec.CommandContext。
	//
	// CommandContext 会在 cctx 到期时自动 Kill 主进程——而且只杀主进程、
	// 不杀进程树。结果：ping 孙进程被再孤儿化，我们超时分支里再想
	// `taskkill /T /PID <主进程>` 时主进程已不存在，taskkill 报
	// "not found"(exit 128)，孙进程永久残留（实测 8 次超时留 8 个孤儿 ping，
	// 还持有输出文件句柄导致临时目录删不掉）。
	//
	// 改为普通 exec.Command，超时完全由下方 select + killTree 控制：
	// 先 taskkill /T 杀整棵树（此时主进程还活着，父子关系完整），再 Kill 兜底。
	cmd := exec.Command(exe, append(flag, a.Command)...)
	if t.Root != "" {
		cmd.Dir = t.Root
	}
	// 非交互：不提供 stdin
	cmd.Stdin = nil

	// 输出重定向到临时文件，而不是 io.Writer 管道。
	//
	// 里程碑 177：原先用 cappedBuffer（io.Writer）接 Stdout/Stderr。
	// 这种写法下 os/exec 会自建管道并起 `writerDescriptor.func1 →
	// syscall.ReadFile` goroutine 从管道拷贝；`cmd.Wait()` 又在
	// `awaitGoroutines` 里等这些 goroutine 读到 EOF。
	//
	// 真实缺陷（runtime.Stack 现场确认）：`ping -n 200` 这类命令超时后，
	// 只 Kill 了 PowerShell，而 ping 孙进程仍活着并持有管道写端，
	// 拷贝 goroutine 永远等不到 EOF → Wait 永不返回 → 每次超时永久滞留
	// 3 个 goroutine。实测 8 次超时后 goroutine 从 2 涨到 26，25 秒仍不回落。
	//
	// 改用 `*os.File` 直接作为 Stdout/Stderr：os/exec 把文件句柄直接交给
	// 子进程，**不建管道、不起拷贝 goroutine**，Wait 只等主进程本身。
	// 实测同样 8 次超时，goroutine 零增长。
	//
	// 输出限额改在读回时处理（见下方 readCapped）。
	//
	// 临时文件放在**独立的隐藏子目录**里，而不是直接散落在 Root：
	// 命令若自己 `Get-ChildItem -Force` / `ls -a` 或 `Remove-Item *`，
	// 会看到并可能删掉自己的输出缓冲。子目录名带点前缀（`.happy-bash-*`），
	// 大多数 glob 不匹配；结束时整目录递归删除。
	tmpDir, err := mkOutputTempDir(t.Root)
	if err != nil {
		return Result{IsError: true, Content: "Error: 无法创建输出临时目录: " + err.Error()}
	}
	defer removeAllWithRetry(tmpDir)
	outPath := filepath.Join(tmpDir, "out")
	errPath := filepath.Join(tmpDir, "err")
	outFile, err := os.Create(outPath)
	if err != nil {
		return Result{IsError: true, Content: "Error: 无法创建输出临时文件: " + err.Error()}
	}
	errFile, err := os.Create(errPath)
	if err != nil {
		outFile.Close()
		return Result{IsError: true, Content: "Error: 无法创建错误输出临时文件: " + err.Error()}
	}

	cmd.Stdout = outFile
	cmd.Stderr = errFile
	cmd.Env = append(os.Environ(), "GIT_EDITOR=true", "GIT_TERMINAL_PROMPT=0", "CI=1")

	if err := cmd.Start(); err != nil {
		outFile.Close()
		errFile.Close()
		return Result{IsError: true, Content: "Error: 启动命令失败: " + err.Error()}
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-cctx.Done():
		// 超时/取消：输出走文件句柄（非管道），Go 侧不会有拷贝 goroutine
		// 卡在 EOF 上，所以只 Kill 直接子进程 + 杀整个进程树即可，无需
		// 等任何 IO。
		//
		// 里程碑 177：为什么仍需杀树——文件重定向解决了 goroutine 泄漏，
		// 但 ping 这类孙进程会**变成孤儿进程**继续存活（父 shell 死了它还跑），
		// 持有输出文件句柄导致临时目录删不掉（实测积累 30+ 个孤儿 ping），
		// 还在占用 CPU。必须连孙进程一起杀。
		pid := cmd.Process.Pid
		// 顺序很重要：**先 taskkill /T 再 Kill**。
		// taskkill /T 靠 parent-pid 关系找子进程；若先 Kill 掉主进程，
		// 孙进程会被再孤儿化，taskkill 就找不到它们了（实测残留 8 个 ping）。
		killTree(pid)
		_ = cmd.Process.Kill() // 兜底：某些系统上 taskkill 未能带走主进程
		select {
		case waitErr = <-waitDone:
		case <-time.After(3 * time.Second):
			waitErr = cctx.Err()
		}
	}
	// 关闭写端，确保数据落盘后再读回。
	_ = outFile.Close()
	_ = errFile.Close()

	out, outTrunc := readCapped(outPath, bashOutputCap)
	errOut, errTrunc := readCapped(errPath, bashStderrCap)
	out = normalizeOutput(out)
	errOut = normalizeOutput(errOut)
	if outTrunc {
		out += fmt.Sprintf("\n\n[Bash 输出超过 %dKB 已截断。需要完整内容请用 Read 分段读，或缩小命令范围]",
			bashOutputCap/1024)
	}
	if errTrunc {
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
//
// 里程碑：此前遇到非 UTF-8 只能打警告让模型别当真（内容等于废掉）。
// 现在先尝试用 Windows 自带 MultiByteToWideChar 把 GBK/ANSI 真实解码成
// UTF-8（见 decode_windows.go）；只有解码也失败时才回退到警告。
func normalizeOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if utf8.ValidString(s) {
		return s
	}
	// 不是合法 UTF-8：很可能是老工具输出的 GBK/ANSI 中文，尝试真实转码。
	if decoded, ok := decodeANSI([]byte(s)); ok {
		return strings.ReplaceAll(decoded, "\r\n", "\n")
	}
	// 转码也失败：保留旧警告，明确告诉模型“这段别当真”。
	return "[注意] 输出不是合法的 UTF-8，且无法自动转码（可能混合了二进制或其他编码）。\n" +
		"下面是原始字节，请勿据此判断内容；需要正确中文请改用 PowerShell 的 " +
		"`Get-Content -Encoding UTF8`，或在命令前加 " +
		"`[Console]::OutputEncoding=[System.Text.Encoding]::UTF8`。\n" +
		"---- 原始输出开始 ----\n" + s
}

// bashOutputCap / bashStderrCap 是单次命令收集的输出上限。
//
// 512KB 与 Read 的上限一致：足够覆盖正常命令输出，
// 又不会让一次 Bash 调用就吃掉大半上下文预算。
const (
	bashOutputCap = 512 * 1024
	bashStderrCap = 64 * 1024
)

// removeAllWithRetry 删除目录，失败时短暂重试。
//
// Windows 上子进程退出后文件句柄释放有延迟，紧接着的 RemoveAll 可能因
// "目录非空/文件被占用"失败，留下 .happy-bash-* 残留目录。重试几次即可
// 覆盖这种竞态（里程碑 177 实测超时后偶发残留）。
func removeAllWithRetry(dir string) {
	for i := 0; i < 5; i++ {
		if err := os.RemoveAll(dir); err == nil {
			return
		}
		time.Sleep(time.Duration(20*(i+1)) * time.Millisecond)
	}
	_ = os.RemoveAll(dir) // 最后一次尽力而为
}

// killTree 同步杀掉 pid 及其整棵子进程树（Windows）。
//
// 里程碑 177：为什么不能只 Kill 直接子进程——
// ping/node 这类原生程序继承了父 shell，父 shell 死后它们变孤儿继续跑，
// 持有输出文件句柄（导致临时目录删不掉）并占用 CPU。必须 `taskkill /T`
// 连孙进程一起杀。
//
// 为什么用绝对路径：`exec.LookPath("taskkill")` 拿到的路径在受限环境下
// 调用会返回 exit status 128；直接用 `C:\Windows\System32\taskkill.exe`
// 则成功。故优先绝对路径，找不到再退回 LookPath。
func killTree(pid int) {
	if runtime.GOOS != "windows" {
		return // Unix 上进程组已随父进程退出，通常无残余
	}
	tk := `C:\Windows\System32\taskkill.exe`
	if _, err := os.Stat(tk); err != nil {
		p, err := exec.LookPath("taskkill")
		if err != nil {
			return
		}
		tk = p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, tk, "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// mkOutputTempDir 在候选目录链上逐个尝试创建临时子目录，返回第一个成功的。
// 候选顺序：Root（若有）→ os.TempDir() → 当前目录。全部失败才返回错误。
func mkOutputTempDir(root string) (string, error) {
	var cands []string
	if root != "" {
		cands = append(cands, root)
	}
	if t := os.TempDir(); t != "" && (root == "" || !samePath(t, root)) {
		cands = append(cands, t)
	}
	cands = append(cands, ".")
	var lastErr error
	for _, c := range cands {
		d, err := os.MkdirTemp(c, ".happy-bash-*")
		if err == nil {
			return d, nil
		}
		lastErr = err
	}
	return "", lastErr
}

// samePath 粗判两个目录是否相同（避免重复尝试）。
func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return strings.EqualFold(aa, bb)
}

// readCapped 从文件读取至多 limit 字节，返回内容与是否被截断。
//
// 里程碑 177：输出限额从"写端 cappedBuffer 丢弃"改为"读端按上限截断"。
// 由于子进程现在直接写临时文件，我们需要在读回时控制进入上下文的大小。
// 只读 limit+1 字节即可判定是否超限，避免把超大文件整个读进内存。
func readCapped(path string, limit int) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf := make([]byte, limit+1)
	n, _ := io.ReadFull(f, buf)
	if n > limit {
		return string(buf[:limit]), true
	}
	return string(buf[:n]), false
}
