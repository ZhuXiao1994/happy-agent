//go:build !windows

package tui

import "io"

// readLineInteractive 在非 Windows 平台不存在逐键实现，
// 返回 ("", false) 让 Loop 退回整行读取。
func (r *REPL) readLineInteractive() (string, bool) { return "", false }

// readLineRaw 非 Windows 平台无逐键实现；readAnswer 会因 !interactive 走 bufio。
func (r *REPL) readLineRaw() (string, bool) { return "", false }

// readLineKeys 非 Windows 平台无逐键实现，返回 ok=false 让调用方回退 bufio。
func readLineKeys(w io.Writer) (string, bool) { return "", false }

// KeystrokeDiagnostic 非 Windows 平台直接报告不支持逐键。
func KeystrokeDiagnostic() string {
	return "非 Windows 平台，无逐键联想（使用整行读取）"
}
