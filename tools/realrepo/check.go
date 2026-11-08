package main

// 跨仓库通用的定位校验：不依赖任何具体库的符号名。

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// locRe 匹配形如 `foo.go:123` 或 `foo.go 第 123 行` 的定位。
var locRe = regexp.MustCompile(`([A-Za-z0-9_./\\-]+\.go)` +
	`(?:\s*[:：]\s*|\s*第\s*)(\d+)`)

// findFileLinePattern 从回答里提取第一个「文件 + 行号」定位。
// 返回 "相对路径:行号"；找不到返回空串。
func findFileLinePattern(out string) string {
	m := locRe.FindStringSubmatch(out)
	if len(m) < 3 {
		return ""
	}
	return filepath.ToSlash(m[1]) + ":" + m[2]
}

// fileExistsIn 判断定位里的文件是否真的存在于仓库中。
// 只验证文件存在（行号不验证，避免因版本差异误判）。
func fileExistsIn(dir, loc string) bool {
	file := loc
	if i := strings.LastIndex(loc, ":"); i > 0 {
		file = loc[:i]
	}
	file = filepath.FromSlash(file)

	// 允许回答给出不完整的相对路径（如只写 uuid.go 而实际在 pkg/uuid.go）
	if _, err := os.Stat(filepath.Join(dir, file)); err == nil {
		return true
	}
	// 按 basename 在仓库里搜索
	base := filepath.Base(file)
	found := false
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || found {
			return nil
		}
		if info.Name() == base {
			found = true
		}
		return nil
	})
	return found
}
