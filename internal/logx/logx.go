// Package logx 提供结构化文件日志（docs/08 §5）。
//
// 设计要点：
//   - 只写文件，绝不写 stdout/stderr —— stdout 属于 TUI，日志混进去会花屏。
//   - 结构化 JSON（标准库 log/slog），默认 INFO，HAPPY_LOG=debug 打开 DEBUG。
//   - 按大小滚动（默认 10MB，保留 5 个），Windows 上 rename 被占用时重试。
//   - 零外部依赖：仅用标准库。
//
// 架构红线：本包不 import 任何 internal/* 包，可被任意层安全依赖。
package logx

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// DefaultMaxBytes 单个日志文件上限（docs/08 §5：默认 10MB）。
	DefaultMaxBytes int64 = 10 * 1024 * 1024
	// DefaultKeep 滚动保留个数（docs/08 §5：保留 5 个）。
	DefaultKeep = 5
	// logName 主日志文件名（docs/08 §5 数据目录树：logs/happy.log）。
	logName = "happy.log"
)

// Options 是日志初始化参数。
type Options struct {
	// Dir 是日志所在目录（通常是 <HAPPY_HOME>/logs）。为空则退化为不启用文件日志。
	Dir string
	// Level 是字符串级别："" / "info" / "debug" / "warn" / "error"。
	Level string
	// MaxBytes / Keep 为 0 时用默认值。
	MaxBytes int64
	Keep     int
}

// Logger 是对 slog.Logger 的薄封装，额外持有滚动文件的引用以便关闭。
type Logger struct {
	*slog.Logger
	f    *rotatingFile
	mu   sync.Mutex
	path string
}

// ParseLevel 把环境变量/配置里的级别字符串解析成 slog.Level。
//
// 未知值按 INFO 处理（不因为写错一个级别就让程序起不来）。
func ParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	case "", "info":
		return slog.LevelInfo
	default:
		return slog.LevelInfo
	}
}

// Setup 初始化文件日志并返回 Logger。失败时返回一个写入 io.Discard 的
// Logger 和 error：调用方可以让程序继续跑（日志不是核心功能，不能因它起不来），
// 但在有 stderr 的场景应把 error 提示出来。
func Setup(opts Options) (*Logger, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	if opts.Keep <= 0 {
		opts.Keep = DefaultKeep
	}
	if opts.Dir == "" {
		// 没有目录就不能落文件：给一个丢弃日志的 logger。
		return &Logger{Logger: slog.New(slog.NewJSONHandler(discard{}, &slog.HandlerOptions{Level: ParseLevel(opts.Level)}))}, fmt.Errorf("日志目录为空")
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return &Logger{Logger: slog.New(slog.NewJSONHandler(discard{}, &slog.HandlerOptions{Level: ParseLevel(opts.Level)}))}, fmt.Errorf("创建日志目录 %s: %w", opts.Dir, err)
	}
	path := filepath.Join(opts.Dir, logName)
	rf, err := openRotating(path, opts.MaxBytes, opts.Keep)
	if err != nil {
		return &Logger{Logger: slog.New(slog.NewJSONHandler(discard{}, &slog.HandlerOptions{Level: ParseLevel(opts.Level)}))}, err
	}
	h := slog.NewJSONHandler(rf, &slog.HandlerOptions{Level: ParseLevel(opts.Level)})
	return &Logger{Logger: slog.New(h), f: rf, path: path}, nil
}

// Path 返回主日志文件路径（便于 --doctor / --verbose 提示用户）。
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Close 关闭底层文件。
func (l *Logger) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}

// Package-level default logger.
//
// 为什么需要全局单例：事件日志（模型请求 / 工具调用 / 权限决策 / 压缩 / 破甲）
// 分散在 cmd（单次任务 sink）与 internal/tui（REPL sink）两处，
// 若各自持一份 logger 传递链会很长，且容易像历史缺陷那样"漏掉一条渲染路径"。
// 全局默认 logger 让任意包用 Log() 拿到同一实例，写入同一个滚动文件。
var (
	defaultMu sync.RWMutex
	defaultLg *Logger
)

// SetDefault 设置全局默认 logger（run() 初始化后调用）。传 nil 表示不记录。
func SetDefault(l *Logger) {
	defaultMu.Lock()
	defaultLg = l
	defaultMu.Unlock()
}

// Log 返回全局默认 logger；未初始化时返回一个丢弃日志的 logger（永不 nil）。
func Log() *Logger {
	defaultMu.RLock()
	l := defaultLg
	defaultMu.RUnlock()
	if l != nil {
		return l
	}
	return discardLogger
}

var discardLogger = &Logger{
	Logger: slog.New(slog.NewJSONHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelInfo})),
}

// 便捷函数：调用方无需判空，直接 logx.Info/ Debug/ Warn/ Error。
func Info(msg string, args ...any)  { Log().Info(msg, args...) }
func Debug(msg string, args ...any) { Log().Debug(msg, args...) }
func Warn(msg string, args ...any)  { Log().Warn(msg, args...) }
func Error(msg string, args ...any) { Log().Error(msg, args...) }

// Path 返回全局默认日志文件路径（未初始化时为空）。
func Path() string { return Log().Path() }

// Close 关闭全局默认 logger（测试/收尾用）。
func Close() error { return Log().Close() }

// discard 是 io.Writer 的空实现，用于日志初始化失败的降级路径。
type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// rotatingFile 是一个按大小滚动的 io.Writer。
//
// 为什么不用第三方库：项目硬要求零外部依赖（单二进制、可审计）。
// 滚动逻辑很小，自己写 60 行即可完全掌控 Windows 上的 rename 语义。
type rotatingFile struct {
	mu       sync.Mutex
	path     string
	f        *os.File
	maxBytes int64
	keep     int
	size     int64
}

func openRotating(path string, maxBytes int64, keep int) (*rotatingFile, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开日志文件 %s: %w", path, err)
	}
	var size int64
	if info, err := f.Stat(); err == nil {
		size = info.Size()
	}
	return &rotatingFile{path: path, f: f, maxBytes: maxBytes, keep: keep, size: size}, nil
}

// Close 关闭底层文件句柄。
func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.size+int64(len(p)) > r.maxBytes {
		if err := r.rotateLocked(); err != nil {
			// 滚动失败不应吞掉本次写入：继续追加到当前文件（可能略超上限）。
			// 宁可日志大一点，也不能丢日志或让程序因日志失败出问题。
			_ = err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// rotateLocked 执行一次滚动：happy.log → happy.log.1 → ... → happy.log.N（丢弃最旧）。
// 调用方必须已持锁，且 f 已打开。
func (r *rotatingFile) rotateLocked() error {
	// 关闭当前文件句柄，否则 Windows 上 rename 会因占用失败。
	r.f.Close()

	// 从最旧往新挪：先删 .keep，再把 .keep-1 → .keep，...，最后 happy.log → .1。
	// 编号约定：happy.log.1 是最近一次滚动的旧文件。
	oldest := r.path + "." + itoa(r.keep)
	removeWithRetry(oldest)
	for i := r.keep - 1; i >= 1; i-- {
		src := r.path + "." + itoa(i)
		dst := r.path + "." + itoa(i+1)
		renameWithRetry(src, dst)
	}
	renameWithRetry(r.path, r.path+".1")

	// 重新打开主文件（截断）。
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		// 连重开都失败：保留旧句柄状态，返回错误让上层记一笔。
		// 尝试用追加模式重新打开，至少不丢后续写入。
		if f2, err2 := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err2 == nil {
			r.f = f2
			r.size = 0
			return err
		}
		return err
	}
	r.f = f
	r.size = 0
	return nil
}

// renameWithRetry 应对 Windows 上目标/源文件被短暂占用导致 rename 失败。
//
// docs/08 §5 明确要求 retry。这里做固定次数短退避（不引入 time.Sleep 的长等待，
// 因为日志写入在关键路径上，不能卡太久）。
func renameWithRetry(src, dst string) error {
	if src == "" {
		return nil
	}
	if _, err := os.Stat(src); err != nil {
		return nil // 源不存在，无需滚动这一步
	}
	var lastErr error
	for i := 0; i < 5; i++ {
		if err := os.Rename(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
		}
		shortSleep(i)
	}
	return lastErr
}

func removeWithRetry(path string) error {
	var lastErr error
	for i := 0; i < 5; i++ {
		if err := os.Remove(path); err == nil || os.IsNotExist(err) {
			return nil
		} else {
			lastErr = err
		}
		shortSleep(i)
	}
	return lastErr
}

// itoa 避免引入 strconv（保持实现自足，也让滚动编号路径稳定）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// 分级的短退避，避免依赖 time 包的重型用法；用于 rename/remove 重试。
func shortSleep(attempt int) {
	// attempt 0..4 → 0ms,1ms,2ms,4ms,8ms 的近似退避。
	ms := 1 << uint(attempt)
	if ms > 16 {
		ms = 16
	}
	sleepMillis(ms)
}

// Compile-time 断言：rotatingFile 满足 io.Writer。
var _ ioWriter = (*rotatingFile)(nil)

type ioWriter interface {
	Write([]byte) (int, error)
}
