package mcp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// 测：一个"一收到消息就退出"的 server，Connect 要多久。
func TestConnectTimingOnCrash(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	os.WriteFile(src, []byte(`package main
import ("bufio";"os")
func main() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() { os.Exit(3) }
}
`), 0o644)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module s\n\ngo 1.21\n"), 0o644)
	exe := filepath.Join(dir, "s.exe")
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("build: %v %s", err, out)
	}

	sw := time.Now()
	_, err := Connect(context.Background(), Server{Name: "crash", Command: exe})
	elapsed := time.Since(sw)
	t.Logf("Connect 耗时 %v，err=%v", elapsed.Round(time.Millisecond), err)
	if elapsed > 20*time.Second {
		t.Errorf("Connect 花了 %v，太久了", elapsed)
	}
}
