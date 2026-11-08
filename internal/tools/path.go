package tools

import "path/filepath"

// isAbsPath 是 filepath.IsAbs 的小封装（便于测试替换）。
func isAbsPath(p string) bool { return filepath.IsAbs(p) }

// joinPath 拼接路径。
func joinPath(root, p string) string { return filepath.Join(root, p) }
