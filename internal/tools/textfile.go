package tools

import (
	"bytes"
	"io"
	"os"
)

// utf8BOM 是 UTF-8 的字节序标记。
//
// 为什么要专门处理：Windows 上记事本、PowerShell 的 Set-Content 默认会写 BOM。
// 不去掉的话，BOM 会变成文件内容的第一个字符（`\ufeff`）——
// 模型把它当成正文，Edit 的 old_string 匹配也会失败（docs/10 R3）。
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// openText 打开文件并跳过开头的 UTF-8 BOM（返回 *os.File 以便调用方 Stat/Seek）。
// 所有工具读文本都应走这里，保证行为一致。
func openText(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	head := make([]byte, len(utf8BOM))
	n, _ := io.ReadFull(f, head)
	if n == len(utf8BOM) && bytes.Equal(head, utf8BOM) {
		return f, nil // 已跳过 BOM
	}
	// 不是 BOM：回到开头
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// readTextFile 读取整个文本文件并剥离 BOM。
//
// 注意：Write 工具落盘时的内容**不做** BOM 处理（保持用户原始输入）。
func readTextFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return stripBOM(b), nil
}

// stripBOM 从已读入的内容里去掉 BOM 前缀。
func stripBOM(b []byte) []byte {
	return bytes.TrimPrefix(b, utf8BOM)
}
