//go:build !windows

package tui

// selectMenu 非 Windows 平台不支持逐键菜单，返回 ok=false 让调用方退回数字输入。
func (r *REPL) selectMenu(title string, options []string, def int) (int, bool) {
	return 0, false
}
