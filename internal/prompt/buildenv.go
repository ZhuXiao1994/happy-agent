package prompt

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// DetectBuildEnv 探测构建环境，生成给 agent 的提示（避免它每轮自己摸索）。
//
// 动机：真实演练中发现 agent 反复在 GOCACHE/GOTMPDIR 权限上试错，
// 一次 1-2 轮。在 prompt 里直接告知可用位置能省掉这些轮次。
func DetectBuildEnv(workspace string) string {
	var lines []string

	// Go 项目
	if hasGoMod(workspace) {
		cache := goEnv("GOCACHE")
		tmp := goEnv("GOTMPDIR")
		writable := cache != "" && isWritableDir(cache)
		if !writable {
			// 默认缓存不可写：给出项目内可用的替代位置
			lines = append(lines,
				"Go 已安装，但默认 GOCACHE 不可写。运行 go 命令前先设：",
				`  $env:GOCACHE="<workspace>\.gocache"; $env:GOTMPDIR="<workspace>\.gotmp"`,
				"（或在命令前加前缀覆盖，不要修改项目源码）")
		} else if tmp != "" && !isWritableDir(tmp) {
			lines = append(lines, "Go 已安装；GOTMPDIR 不可写，必要时改用项目内目录。")
		}
	}

	// ripgrep（影响 Grep 工具表现）
	if _, err := exec.LookPath("rg"); err != nil {
		lines = append(lines, "未安装 ripgrep，Grep 会退回内置实现（较慢但可用）。")
	}

	return strings.Join(lines, "\n")
}

func hasGoMod(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil
}

func goEnv(key string) string {
	out, err := exec.Command("go", "env", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// isWritableDir 检查目录是否可写（不存在时检查最近存在的祖先）。
func isWritableDir(dir string) bool {
	if dir == "" {
		return false
	}
	probe := filepath.Join(dir, ".write-probe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	f, err := os.Create(probe)
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(probe)
	return true
}

var _ = fmt.Sprintf
var _ = runtime.GOOS
