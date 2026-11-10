package tui

import (
	"os"
)

// isInteractiveInput 报告 stdin 是否是交互式终端（非管道/文件）。
//
// 逐键联想只在真终端里启用；管道/重定向时退回整行读取，
// 这样自动化测试与 CI 仍可运行（拿不到逐键事件也不会卡住）。
func isInteractiveInput() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
