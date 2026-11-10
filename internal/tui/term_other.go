//go:build !windows

package tui

// terminalSupportsANSI 在非 Windows 平台上认为终端支持 ANSI。
//
// Unix 终端（xterm 系）普遍支持 ANSI 转义序列；是否禁用颜色由 NO_COLOR /
// TERM=dumb 单独控制（见 noColorEnv）。这里只补 Windows 控制台的探测。
func terminalSupportsANSI() bool { return true }
