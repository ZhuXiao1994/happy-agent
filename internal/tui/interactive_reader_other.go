//go:build !windows

package tui

// readLineInteractive 在非 Windows 平台不存在逐键实现，
// 返回 ("", false) 让 Loop 退回整行读取。
func (r *REPL) readLineInteractive() (string, bool) { return "", false }

// KeystrokeDiagnostic 非 Windows 平台直接报告不支持逐键。
func KeystrokeDiagnostic() string {
	return "非 Windows 平台，无逐键联想（使用整行读取）"
}
