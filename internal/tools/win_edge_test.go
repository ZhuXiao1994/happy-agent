package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Windows 真实环境下的 IO 边界场景。
// 这些不是"理论上会发生"，而是在 Windows 上写代码天天遇到的情况。

func runRead(t *testing.T, root, path string) Result {
	t.Helper()
	r := &Read{Root: root}
	args, _ := json.Marshal(map[string]any{"path": path})
	return r.Exec(context.Background(), args)
}

func runWrite(t *testing.T, root, path, content string) Result {
	t.Helper()
	w := &Write{Root: root}
	args, _ := json.Marshal(map[string]any{"path": path, "content": content})
	return w.Exec(context.Background(), args)
}

// 1. 中文路径与中文文件名
func TestWin_ChinesePath(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "中文目录")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Skip("无法创建中文目录:", err)
	}
	p := filepath.Join(sub, "测试文件.txt")
	os.WriteFile(p, []byte("内容"), 0o644)

	res := runRead(t, dir, "中文目录/测试文件.txt")
	if res.IsError {
		t.Fatalf("中文路径读取失败: %s", res.Content)
	}
	if !strings.Contains(res.Content, "内容") {
		t.Fatalf("内容不对: %q", res.Content)
	}
}

// 中文内容写入后再读回
func TestWin_ChineseContentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	content := "第一行中文\n第二行 emoji 🎯\n第三行"
	if res := runWrite(t, dir, "cn.txt", content); res.IsError {
		t.Fatalf("写入失败: %s", res.Content)
	}
	res := runRead(t, dir, "cn.txt")
	if !strings.Contains(res.Content, "🎯") {
		t.Fatalf("emoji 丢失: %q", res.Content)
	}
}

// 5. CRLF 文件：读取后行号正确，内容不含 \r 残渣
func TestWin_CRLF(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "crlf.txt"),
		[]byte("line1\r\nline2\r\nline3\r\n"), 0o644)

	res := runRead(t, dir, "crlf.txt")
	if res.IsError {
		t.Fatalf("读取失败: %s", res.Content)
	}
	// 行号前缀应存在
	if !strings.Contains(res.Content, "1→") {
		t.Errorf("应带行号: %q", res.Content)
	}
	// 不应出现裸露的 \r（scanner 已处理）
	if strings.Contains(res.Content, "\r") {
		t.Errorf("不应含 \\r: %q", res.Content)
	}
	if !strings.Contains(res.Content, "line3") {
		t.Errorf("应包含第三行: %q", res.Content)
	}
}

// LF 文件行为一致
func TestWin_LFOnly(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lf.txt"), []byte("a\nb\nc\n"), 0o644)
	res := runRead(t, dir, "lf.txt")
	if res.IsError || !strings.Contains(res.Content, "c") {
		t.Fatalf("LF 文件读取异常: %s", res.Content)
	}
}

// 6. 空文件
func TestWin_EmptyFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "empty.txt"), nil, 0o644)
	res := runRead(t, dir, "empty.txt")
	if res.IsError {
		t.Fatalf("空文件不应当作错误: %s", res.Content)
	}
	t.Logf("空文件返回: %q", res.Content)
}

// 只有换行的文件
func TestWin_BlankLinesOnly(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "blank.txt"), []byte("\n\n\n"), 0o644)
	res := runRead(t, dir, "blank.txt")
	if res.IsError {
		t.Fatalf("空白文件不应报错: %s", res.Content)
	}
}

// 8. 大小写：Windows 上 README.md 与 readme.md 是同一文件
func TestWin_CaseInsensitivePath(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# hi"), 0o644)
	res := runRead(t, dir, "readme.md")
	if res.IsError {
		t.Logf("小写路径在 Windows 上读取失败（可能依赖文件系统）: %s", res.Content)
	} else {
		t.Logf("小写路径可读: %q", strings.TrimSpace(res.Content))
	}
}

// 路径带空格
func TestWin_PathWithSpaces(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "my docs")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "a b.txt"), []byte("spaced"), 0o644)

	res := runRead(t, dir, "my docs/a b.txt")
	if res.IsError {
		t.Fatalf("带空格的路径读取失败: %s", res.Content)
	}
	if !strings.Contains(res.Content, "spaced") {
		t.Fatalf("内容不对: %q", res.Content)
	}
}

// 相对路径中的 ./ 前缀
func TestWin_DotSlashPrefix(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "x.txt"), []byte("dot"), 0o644)
	res := runRead(t, dir, "./x.txt")
	if res.IsError {
		t.Fatalf("./ 前缀失败: %s", res.Content)
	}
}

// 反斜杠路径（Windows 原生写法）
func TestWin_BackslashPath(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "y.txt"), []byte("bs"), 0o644)

	r := &Read{Root: dir}
	args, _ := json.Marshal(map[string]any{"path": `sub\y.txt`})
	res := r.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("反斜杠路径失败: %s", res.Content)
	}
}

// 3. 文件被其他句柄占用时写入
func TestWin_FileLockedWrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "locked.txt")
	os.WriteFile(p, []byte("orig"), 0o644)

	f, err := os.Open(p) // 只读打开，不阻止写入（Windows 允许）
	if err != nil {
		t.Skip("无法打开")
	}
	defer f.Close()

	res := runWrite(t, dir, "locked.txt", "new")
	// 关键在于：无论成功还是失败，都不能静默——成功要给出确认，失败要给出原因。
	if res.Content == "" {
		t.Error("写入被占用文件时不应返回空结果")
	}
	if res.IsError && !strings.Contains(res.Content, "失败") {
		t.Errorf("失败时应说明原因，实得: %s", res.Content)
	}
	t.Logf("写入被占文件: isErr=%v content=%s", res.IsError, strings.TrimSpace(res.Content))
}

// 4. 只读文件写入应给出可理解的错误
func TestWin_ReadOnlyFileWrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ro.txt")
	os.WriteFile(p, []byte("orig"), 0o444)

	res := runWrite(t, dir, "ro.txt", "new")
	t.Logf("写只读文件: isErr=%v content=%s", res.IsError, strings.TrimSpace(res.Content))
	// 只读文件必须报错，且说明原因（不能假装写成功）
	if !res.IsError {
		t.Error("写只读文件应失败")
	}
	if !strings.Contains(res.Content, "权限") && !strings.Contains(res.Content, "只读") {
		t.Errorf("应说明是权限/只读问题，实得: %s", res.Content)
	}
	// 清理：Windows 上只读文件需要先改权限才能删
	os.Chmod(p, 0o644)
}
