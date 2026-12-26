package main

import (
	"fmt"
	"os"
	"strings"
)

// EnvWriteStatus 描述进程自身的操作系统写能力（与 happy 的 Plan/Build/Loop 模式正交）。
type EnvWriteStatus struct {
	LowIntegrity      bool   `json:"lowIntegrity,omitempty"`
	IntegrityLevel    string `json:"integrityLevel,omitempty"`
	ExecutablePath    string `json:"executablePath,omitempty"`
	WorkspaceWritable bool   `json:"workspaceWritable"`
	WorkspaceProbed   bool   `json:"workspaceProbed,omitempty"`
	Reason            string `json:"reason,omitempty"`
	FixHint           string `json:"fixHint,omitempty"`
}

var (
	detectProcessIntegrityFn = detectProcessIntegrity
	probeWorkspaceWritableFn = probeWorkspaceWritable
	executablePathFn         = os.Executable
)

// probeWorkspaceWritable 在目录中创建并立即删除一个探针文件，验证 OS 级实际写权限。
func probeWorkspaceWritable(root string) (bool, string) {
	dir := strings.TrimSpace(root)
	if dir == "" {
		return true, ""
	}
	info, err := os.Stat(dir)
	if err != nil {
		return false, err.Error()
	}
	if !info.IsDir() {
		return false, "路径不是目录"
	}
	f, err := os.CreateTemp(dir, ".happy-write-probe-*")
	if err != nil {
		return false, err.Error()
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true, ""
}

// inspectEnvWriteStatus 检查当前进程完整性级别及（在允许碰盘时）工作区实际可写性。
// Plan 模式下应传 allowProbe=false，保证零磁盘写入，但仍可通过只读令牌查询发现低完整性受限。
func inspectEnvWriteStatus(root string, allowProbe bool) EnvWriteStatus {
	low, level := detectProcessIntegrityFn()
	exePath, _ := executablePathFn()
	st := EnvWriteStatus{
		LowIntegrity:      low,
		IntegrityLevel:    level,
		ExecutablePath:    exePath,
		WorkspaceWritable: !low,
	}
	if allowProbe && strings.TrimSpace(root) != "" {
		ok, errMsg := probeWorkspaceWritableFn(root)
		st.WorkspaceProbed = true
		st.WorkspaceWritable = ok
		if !ok && !low {
			st.Reason = fmt.Sprintf("工作区目录无操作系统写权限（%s）", errMsg)
			st.FixHint = "请检查目录只读属性、ACL 权限，或在有写权限的目录中打开项目。"
		}
	}
	if low {
		if level == "" {
			level = "Low"
		}
		st.Reason = fmt.Sprintf("当前进程处于 Windows 低完整性受限环境（%s Integrity），系统会拒绝写入普通目录，与 Plan/Build 模式无关。", level)
		if exePath != "" {
			st.FixHint = fmt.Sprintf(`icacls "%s" /setintegritylevel medium`, exePath)
		} else {
			st.FixHint = `icacls "<happy.exe路径>" /setintegritylevel medium`
		}
	}
	return st
}
