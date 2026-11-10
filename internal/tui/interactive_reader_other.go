//go:build !windows

package tui

// readLineInteractive 在非 Windows 平台不存在逐键实现，
// 返回 ("", false) 让 Loop 退回整行读取。
func (r *REPL) readLineInteractive() (string, bool) { return "", false }
