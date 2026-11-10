package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 默认目录不可写时，应回退到 <workspace>/.happy 并固定 HAPPY_HOME。
//
// 里程碑 178：原实现在数据目录不可写时直接 return 1，程序起不来。
// 这里用"默认目录指向一个文件"来模拟不可写（对文件做 MkdirAll 必失败）。
func TestResolveDataDirFallsBackWhenDefaultUnwritable(t *testing.T) {
	tmp := t.TempDir()

	// 造一个"假家目录"：把 HAPPY_HOME 指向的文件当成默认位置不可写。
	// 但 resolveDataDir 只在 HAPPY_HOME 未设置时才回退，所以要清空它。
	t.Setenv("HAPPY_HOME", "")
	// 让 happyHome 的默认路径不可写：通过 HOME/USERPROFILE 指向临时，
	// 并在其下预置一个同名文件阻止建目录。
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	// ~/.happy 位置放一个普通文件，让 MkdirAll 失败。
	block := filepath.Join(home, ".happy")
	if err := os.WriteFile(block, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := resolveDataDir(ws); err != nil {
		t.Fatalf("默认目录不可写时应回退成功，而非报错: %v", err)
	}
	got := os.Getenv("HAPPY_HOME")
	want := filepath.Join(ws, ".happy")
	if filepath.Clean(got) != filepath.Clean(want) {
		t.Fatalf("应回退到 %s，实得 HAPPY_HOME=%s", want, got)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("回退目录应被创建为目录: %v", err)
	}
}

// 显式设置了 HAPPY_HOME 却不可写，必须报错（不静默换目录）。
func TestResolveDataDirExplicitUnwritableFails(t *testing.T) {
	tmp := t.TempDir()
	bad := filepath.Join(tmp, "as-file")
	if err := os.WriteFile(bad, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HAPPY_HOME", bad)

	if err := resolveDataDir(tmp); err == nil {
		t.Fatal("显式 HAPPY_HOME 不可写时应报错，不能静默回退")
	}
}

// HAPPY_HOME 可写时直接用它，不回退。
func TestResolveDataDirUsesExplicitWhenWritable(t *testing.T) {
	tmp := t.TempDir()
	good := filepath.Join(tmp, "data")
	t.Setenv("HAPPY_HOME", good)

	if err := resolveDataDir(tmp); err != nil {
		t.Fatalf("显式可写目录不应报错: %v", err)
	}
	if os.Getenv("HAPPY_HOME") != good {
		t.Fatalf("不应改动显式 HAPPY_HOME")
	}
	if info, err := os.Stat(good); err != nil || !info.IsDir() {
		t.Fatalf("应创建该目录: %v", err)
	}
}
