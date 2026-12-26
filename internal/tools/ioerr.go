package tools

import (
	"errors"
	"io/fs"
	"os"
	"strings"
)

// friendlyIOError 把系统错误转成"人话 + 下一步建议"。
//
// 动机（docs/03 §5）：错误信息要有<下一步建议>。
// Windows 的中文用户看到 `open xxx: Access is denied.` 并不能立刻知道
// "是只读属性还是权限不足，该怎么办"。
func friendlyIOError(path string, err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// 区分"文件不存在"和"上级目录不存在"——两者的下一步动作不同
		msg := err.Error()
		if strings.Contains(msg, "The system cannot find the path") ||
			strings.Contains(msg, "no such file or directory") {
			return path + " 的上级目录不存在。先用 Bash 创建目录（mkdir），或换一个已存在的位置。"
		}
		return path + " 不存在。用 Glob 找一下实际路径，或确认是否要先创建。"
	case errors.Is(err, fs.ErrPermission):
		return path + " 被操作系统或外部沙箱拒绝访问（不是 happy 的 Plan 只读模式或审批拦截，切换模式无效）。" +
			"常见原因：文件为只读属性、目录 ACL 受限、被其他程序独占，或 happy.exe 处于 Windows 低完整性（Low Integrity）受限环境。" +
			"排查：只读文件可用 `attrib -R` 去掉只读，或检查目录权限；若 happy.exe 在沙箱目录编译，请在普通终端执行 `icacls <happy.exe路径> /setintegritylevel medium` 后重启。"
	case errors.Is(err, fs.ErrExist):
		return path + " 已存在。要覆盖请用 Write（会自动备份），要合并请用 Edit。"
	}

	msg := err.Error()
	switch {
	case strings.Contains(msg, "Access is denied"),
		strings.Contains(msg, "permission denied"):
		return path + " 被操作系统或外部沙箱拒绝访问（不是 happy 的 Plan 只读模式或审批拦截，切换模式无效）。" +
			"常见原因：文件为只读属性、目录 ACL 受限、被其他程序占用，或 happy.exe 处于低完整性（Low Integrity）受限环境。"
	case strings.Contains(msg, "being used by another process"),
		strings.Contains(msg, "The process cannot access the file"):
		return path + " 正被其他程序占用。关掉占用它的程序后重试。"
	case strings.Contains(msg, "The filename or extension is too long"),
		strings.Contains(msg, "path too long"):
		return path + " 路径过长（Windows 默认上限 260 字符）。缩短目录层级或改用更短的路径。"
	case strings.Contains(msg, "The system cannot find the path"),
		strings.Contains(msg, "no such file or directory"):
		return path + " 的上级目录不存在。需要先创建目录。"
	}
	return path + ": " + msg
}

// describeWriteErr 统一 Write/Edit 失败时的错误文案。
func describeWriteErr(path string, err error) string {
	return "写入失败：" + friendlyIOError(path, err)
}

// 保留 os 引用，避免未使用导入（friendlyIOError 未来可能用到 os.PathError）。
var _ = os.ErrNotExist
