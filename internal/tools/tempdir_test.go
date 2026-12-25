package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/homedir"
)

// 里程碑 220：工作区/系统临时目录/当前目录都不可写时，退到 happy 数据目录下的 tmp。
//
// 真实症状（用户截图）：`无法创建输出临时目录: mkdir .\happy-bash-...: Access is denied`，
// 连只读的 Get-ChildItem 都执行不了；而 ~/.happy 是写得进去的（会话就记在那里）。
func TestMkOutputTempDirFallsBackToDataDir(t *testing.T) {
	home := t.TempDir()
	homedir.Set(home)
	t.Cleanup(func() { homedir.Set("") })

	// 工作区指向一个文件 → MkdirTemp(root) 失败。
	f := filepath.Join(home, "not-a-dir")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatalf("写文件: %v", err)
	}
	// 系统临时目录也指向一个文件 → MkdirTemp(TempDir) 失败。
	t.Setenv("TMP", f)
	t.Setenv("TEMP", f)

	d, err := mkOutputTempDir(f)
	if err != nil {
		t.Fatalf("应退到数据目录成功，实得错误: %v", err)
	}
	defer os.RemoveAll(d)
	wantPrefix := filepath.Join(home, "tmp")
	if !strings.HasPrefix(strings.ToLower(d), strings.ToLower(wantPrefix)) {
		t.Fatalf("临时目录应建在数据目录 %s 下，实得 %s", wantPrefix, d)
	}
}

// 逐个尝试候选，全部失败时每个候选的错误都要报出来（不能只剩最后一个）。
func TestMkOutputTempDirInReportsAllCandidates(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "f1")
	f2 := filepath.Join(dir, "f2")
	for _, f := range []string{f1, f2} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatalf("写文件: %v", err)
		}
	}
	_, err := mkOutputTempDirIn([]string{f1, f2})
	if err == nil {
		t.Fatal("两个候选都是文件，应返回错误")
	}
	msg := err.Error()
	if !strings.Contains(msg, f1) || !strings.Contains(msg, f2) {
		t.Errorf("错误里应包含每个候选路径，实得:\n%s", msg)
	}
	if !strings.Contains(msg, "共 2 处") {
		t.Errorf("错误里应说明尝试了几处，实得:\n%s", msg)
	}
}

// 第一个候选失败时应落到下一个可写候选。
func TestMkOutputTempDirInUsesNextWritable(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "file")
	if err := os.WriteFile(bad, []byte("x"), 0o644); err != nil {
		t.Fatalf("写文件: %v", err)
	}
	good := filepath.Join(dir, "good")
	if err := os.Mkdir(good, 0o755); err != nil {
		t.Fatalf("建目录: %v", err)
	}

	d, err := mkOutputTempDirIn([]string{bad, good})
	if err != nil {
		t.Fatalf("应落到第二个可写候选，实得: %v", err)
	}
	defer os.RemoveAll(d)
	if !strings.HasPrefix(strings.ToLower(d), strings.ToLower(good)) {
		t.Fatalf("临时目录应建在 %s 下，实得 %s", good, d)
	}
}
