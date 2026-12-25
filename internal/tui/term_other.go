//go:build !windows

package tui

// terminalSupportsANSI 在非 Windows 平台上认为终端支持 ANSI。
//
// Unix 终端（xterm 系）普遍支持 ANSI 转义序列；是否禁用颜色由 NO_COLOR /
// TERM=dumb 单独控制（见 noColorEnv）。这里只补 Windows 控制台的探测。
func terminalSupportsANSI() bool { return true }

// consoleWindowHeight 在非 Windows 平台上不提供（返回 0，调用方回退到
// "不启用滚动区、底栏随输出滚动"的稳模式）。
func consoleWindowHeight() int { return 0 }

// consoleWindowWidth 在非 Windows 平台上不提供（返回 0）。
func consoleWindowWidth() int { return 0 }

// ConsoleSizeDiag 非 Windows 平台无控制台尺寸信息。
func ConsoleSizeDiag() (int, int, bool) { return 0, 0, false }

// restoreConsoleForExit 非 Windows 平台无需恢复控制台模式（终端驱动退出时
// 会自己复位）。保留这个空实现给 REPL.CleanupTerminal 统一调用。
func restoreConsoleForExit() {}
