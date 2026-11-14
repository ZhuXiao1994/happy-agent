package logx

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLevel(t *testing.T) {
	cases := map[string]slog.Level{
		"":         slog.LevelInfo,
		"info":     slog.LevelInfo,
		"INFO":     slog.LevelInfo,
		"debug":    slog.LevelDebug,
		" Debug ":  slog.LevelDebug,
		"warn":     slog.LevelWarn,
		"warning":  slog.LevelWarn,
		"error":    slog.LevelError,
		"nonsense": slog.LevelInfo, // 未知值降级为 INFO，不报错
	}
	for in, want := range cases {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestSetupWritesJSONToFile(t *testing.T) {
	dir := t.TempDir()
	lg, err := Setup(Options{Dir: dir, Level: "debug"})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	lg.Info("hello", "k", "v")
	lg.Debug("dbg", "n", 42)
	if err := lg.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, logName))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, `"msg":"hello"`) || !strings.Contains(s, `"k":"v"`) {
		t.Errorf("日志缺少 INFO 内容:\n%s", s)
	}
	if !strings.Contains(s, `"msg":"dbg"`) {
		t.Errorf("debug 级别未写入（Level=debug 时应写）:\n%s", s)
	}
	// JSON 行应以 { 开头。
	if !strings.HasPrefix(strings.TrimSpace(s), "{") {
		t.Errorf("不是 JSON 行: %q", s)
	}
}

func TestDebugLevelSuppressedAtInfo(t *testing.T) {
	dir := t.TempDir()
	lg, err := Setup(Options{Dir: dir, Level: "info"})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	lg.Debug("should-not-appear")
	lg.Info("should-appear")
	lg.Close()
	data, _ := os.ReadFile(filepath.Join(dir, logName))
	s := string(data)
	if strings.Contains(s, "should-not-appear") {
		t.Errorf("INFO 级别不应写 debug 日志: %s", s)
	}
	if !strings.Contains(s, "should-appear") {
		t.Errorf("INFO 日志应写入: %s", s)
	}
}

func TestRotationKeepsAtMostN(t *testing.T) {
	dir := t.TempDir()
	// 很小的上限，强制频繁滚动。keep=3。
	lg, err := Setup(Options{Dir: dir, Level: "info", MaxBytes: 200, Keep: 3})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for i := 0; i < 100; i++ {
		lg.Info("line", "i", i, "pad", strings.Repeat("x", 50))
	}
	lg.Close()

	base := filepath.Join(dir, logName)
	// 主文件必须存在。
	if _, err := os.Stat(base); err != nil {
		t.Fatalf("主日志文件不存在: %v", err)
	}
	// 滚动文件最多 keep 个：happy.log.1 .. happy.log.3；.4 不应存在。
	for i := 1; i <= 3; i++ {
		p := base + "." + itoa(i)
		if _, err := os.Stat(p); err != nil {
			t.Errorf("应有滚动文件 %s: %v", p, err)
		}
	}
	if _, err := os.Stat(base + ".4"); err == nil {
		t.Errorf("keep=3 时不应存在 %s.4", base)
	}
	// 主文件不应无限增长（大约 maxBytes 量级）。
	info, _ := os.Stat(base)
	if info.Size() > 2*200 {
		t.Errorf("主文件过大，滚动未生效: %d bytes", info.Size())
	}
}

func TestSetupEmptyDirDegrades(t *testing.T) {
	lg, _ := Setup(Options{Dir: ""}) // 空目录会返回提示性 error，但 logger 必须可用
	if lg == nil {
		t.Fatalf("空目录应返回可用（丢弃）logger")
	}
	if lg.Path() != "" {
		t.Errorf("空目录时 Path 应为空, got %q", lg.Path())
	}
	// 不应 panic。
	lg.Info("discarded")
	lg.Close()
}

func TestSetupUnwritableDirDegrades(t *testing.T) {
	// 用一个文件当目录，MkdirAll 必失败，但不能 panic，应返回可用 logger。
	f := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	lg, err := Setup(Options{Dir: filepath.Join(f, "sub")})
	if err == nil {
		t.Fatalf("把文件当目录应返回 error")
	}
	if lg == nil {
		t.Fatalf("失败降级时应返回非 nil logger")
	}
	lg.Info("still usable") // 不应 panic
}

func TestItoa(t *testing.T) {
	cases := map[int]string{0: "0", 1: "1", 9: "9", 10: "10", 123: "123", -5: "-5"}
	for in, want := range cases {
		if got := itoa(in); got != want {
			t.Errorf("itoa(%d) = %q, want %q", in, got, want)
		}
	}
}
