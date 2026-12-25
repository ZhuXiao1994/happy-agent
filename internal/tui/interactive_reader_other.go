//go:build !windows

package tui

import (
	"context"
	"io"
)

// readLineInteractive 在非 Windows 平台不存在逐键实现，
// 返回 ("", false) 让 Loop 退回整行读取。
func (r *REPL) readLineInteractive() (string, bool) { return "", false }

// readLineRaw 非 Windows 平台无逐键实现；readAnswer 会因 !interactive 走 bufio。
func (r *REPL) readLineRaw() (string, bool) { return "", false }

// readLineKeys 非 Windows 平台无逐键实现，返回 ok=false 让调用方回退 bufio。
func readLineKeys(w io.Writer) (string, bool) { return "", false }

// readLineKeysCtx 非 Windows 平台无逐键实现。
func readLineKeysCtx(ctx context.Context, w io.Writer) (string, bool) { return "", false }

// readLineAlt 非 Windows 平台无逐键实现（备用屏也仅在 Windows 真终端启用）。
func (r *REPL) readLineAlt(ctx context.Context) (string, bool) { return "", false }

// readPrompt 非 Windows 平台无弹窗输入实现。
func (r *REPL) readPrompt(title, label, def string, mask bool) (string, bool) {
	return "", false
}

// readPromptBox 非 Windows 平台无弹窗输入实现。
func (r *REPL) readPromptBox(ctx context.Context, box *promptBox) (string, bool) {
	return "", false
}

// KeystrokeDiagnostic 非 Windows 平台直接报告不支持逐键。
func KeystrokeDiagnostic() string {
	return "非 Windows 平台，无逐键联想（使用整行读取）"
}
