package attachments

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Store 把附件从 SourcePath 复制到 baseDir 下，返回落盘后的绝对路径。
//
// baseDir 由调用方给出（通常是 <HAPPY_HOME>/projects/<hash>/attachments/<sessionid>），
// 本函数只负责 mkdir + copy，不做基于 workspace 的路径计算（保持本包与 session 解耦）。
//
// 落盘文件名 = <sha256前8位>-<原名>，这样：
//   - 同名不同内容不会互相覆盖；
//   - 同内容重复上传可被识别（前缀相同）。
//
// 复制而非移动：绝不破坏用户原始文件——上传只是"引用"，不应把用户的文件搬走。
// 返回的 Info.StoredPath 会被填好，供写进会话引用。
func (in *Info) Store(baseDir string) error {
	if in == nil {
		return fmt.Errorf("nil 附件信息")
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return fmt.Errorf("创建附件目录失败: %w", err)
	}
	short := in.SHA256
	if len(short) > 8 {
		short = short[:8]
	}
	dst := filepath.Join(baseDir, short+"-"+sanitizeFileName(in.Name))
	if err := copyFile(in.AbsPath, dst); err != nil {
		return fmt.Errorf("复制附件到落盘目录失败: %w", err)
	}
	in.StoredPath = dst
	return nil
}

// sanitizeFileName 去掉文件名里的路径分隔符与 Windows 非法字符，防止落盘逃逸/失败。
func sanitizeFileName(name string) string {
	if name == "" {
		return "file"
	}
	out := make([]rune, 0, len(name))
	for _, r := range name {
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			out = append(out, '_')
		default:
			if r < 0x20 {
				out = append(out, '_')
			} else {
				out = append(out, r)
			}
		}
	}
	s := string(out)
	if s == "" || s == "." || s == ".." {
		return "file"
	}
	return s
}

// copyFile 复制文件（源→目标），目标已存在时覆盖。
func copyFile(src, dst string) error {
	sf, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sf.Close()
	df, err := os.Create(dst)
	if err != nil {
		return err
	}
	// 复制失败时清理半成品，避免留下残缺文件。
	if _, err := io.Copy(df, sf); err != nil {
		df.Close()
		os.Remove(dst)
		return err
	}
	if err := df.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return nil
}
