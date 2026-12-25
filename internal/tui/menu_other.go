//go:build !windows

package tui

// selectMenu 非 Windows 平台不支持逐键菜单，返回 ok=false 让调用方退回数字输入。
// canceled 恒为 false：这里没有"用户按了 Esc"这回事，只有"菜单不可用"。
func (r *REPL) selectMenu(title string, options []string, def int) (int, bool, bool) {
	return 0, false, false
}
