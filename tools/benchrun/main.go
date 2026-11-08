// Command benchrun 跑基准任务：复制用例到临时目录 → 运行 happy → 校验。
//
// 用法：
//
//	go run ./tools/benchrun -bin ./happy.exe -case 01-fix-panic -mode yolo
//	go run ./tools/benchrun -bin ./happy.exe -all
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type result struct {
	Name     string `json:"name"`
	Mode     string `json:"mode"`
	Pass     bool   `json:"pass"`
	Reason   string `json:"reason"`
	Duration int64  `json:"durationMs"`
	Output   string `json:"output,omitempty"`
}

func main() {
	bin := flag.String("bin", "happy.exe", "happy 二进制路径")
	caseName := flag.String("case", "", "只跑指定用例")
	all := flag.Bool("all", false, "跑全部用例")
	mode := flag.String("mode", "yolo", "运行模式")
	verbose := flag.Bool("v", false, "打印完整输出")
	outFile := flag.String("out", "", "结果写到 JSON 文件")
	flag.Parse()

	root := "testdata/bench"
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "找不到基准目录 %s: %v\n", root, err)
		os.Exit(1)
	}

	var results []result
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if *caseName != "" && e.Name() != *caseName {
			continue
		}
		if !*all && *caseName == "" {
			fmt.Fprintln(os.Stderr, "请指定 -case 或 -all")
			os.Exit(1)
		}
		r := runCase(*bin, root, e.Name(), *mode, *verbose)
		results = append(results, r)
		status := "PASS"
		if !r.Pass {
			status = "FAIL"
		}
		fmt.Printf("[%s] %-16s %6dms  %s\n", status, r.Name, r.Duration, r.Reason)
	}

	pass := 0
	for _, r := range results {
		if r.Pass {
			pass++
		}
	}
	if len(results) > 0 {
		fmt.Printf("\n通过 %d/%d\n", pass, len(results))
	}

	if *outFile != "" {
		data, _ := json.MarshalIndent(results, "", "  ")
		os.WriteFile(*outFile, data, 0o644)
	}
	if pass < len(results) && len(results) > 0 {
		os.Exit(1)
	}
}

func runCase(bin, root, name, mode string, verbose bool) result {
	start := time.Now()
	src := filepath.Join(root, name)

	// 复制到临时目录，避免污染用例
	base := os.Getenv("BENCH_TMP")
	if base == "" {
		base = filepath.Join(".", ".bench-tmp")
	}
	os.MkdirAll(base, 0o755)
	tmp, err := os.MkdirTemp(base, "bench-"+name+"-")
	if err != nil {
		return result{Name: name, Mode: mode, Reason: "创建临时目录失败"}
	}
	defer os.RemoveAll(tmp)

	if err := copyDir(src, tmp); err != nil {
		return result{Name: name, Mode: mode, Reason: "复制用例失败: " + err.Error()}
	}

	taskBytes, err := os.ReadFile(filepath.Join(tmp, "task.md"))
	if err != nil {
		return result{Name: name, Mode: mode, Reason: "缺少 task.md"}
	}
	task := strings.TrimSpace(string(taskBytes))

	// 运行 happy（非交互，用 --yolo 避免确认阻塞）
	absCache, _ := filepath.Abs(filepath.Join(tmp, ".gocache"))
	absTmp, _ := filepath.Abs(filepath.Join(tmp, ".gotmp"))
	os.MkdirAll(absCache, 0o755)
	os.MkdirAll(absTmp, 0o755)
	cmd := exec.Command(bin, "--root", tmp, "--mode", mode, task)
	cmd.Env = append(os.Environ(),
		"NO_COLOR=1",
		"GOCACHE="+absCache,
		"GOTMPDIR="+absTmp,
	)
	out, runErr := cmd.CombinedOutput()
	output := string(out)

	r := result{
		Name: name, Mode: mode, Duration: time.Since(start).Milliseconds(),
		Output: truncate(output, 2000),
	}
	if runErr != nil && !strings.Contains(output, "completed") {
		// 运行出错不一定失败，继续校验文件状态
		r.Reason = "happy 退出异常: " + runErr.Error()
	}
	if verbose {
		fmt.Printf("\n--- %s 输出 ---\n%s\n", name, output)
	}

	// 校验：每个用例的 verify 逻辑内联在这里（避免动态加载）
	pass, reason := verify(name, tmp)
	r.Pass = pass
	r.Reason = reason
	return r
}

func verify(name, dir string) (bool, string) {
	switch name {
	case "01-fix-panic":
		p := read(dir, "src/parser.go")
		if strings.Contains(p, "panic(") {
			return false, "parser.go 仍含 panic"
		}
		if !strings.Contains(p, "error") {
			return false, "未返回 error"
		}
		// main.go 也应处理 error
		m := read(dir, "main.go")
		if !strings.Contains(m, "err") && !strings.Contains(m, "Err") {
			return false, "main.go 未处理 error"
		}
		return true, "ok"

	case "02-add-function":
		if !strings.Contains(read(dir, "calc.go"), "Multiply") {
			return false, "calc.go 缺 Multiply"
		}
		all := ""
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), "_test.go") {
				all += read(dir, e.Name())
			}
		}
		if !strings.Contains(all, "TestMultiply") {
			return false, "缺 TestMultiply"
		}
		return true, "ok"

	case "03-fix-test":
		// 判据：测试应通过（需要跑 go test）
		return runGoTest(dir), "go test 结果"

	case "04-rename":
		if strings.Contains(read(dir, "config.go"), "TimeoutMS") {
			return false, "config.go 仍有旧名"
		}
		if !strings.Contains(read(dir, "config.go"), "TimeoutMillis") {
			return false, "缺新名"
		}
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".go") && strings.Contains(read(dir, e.Name()), "TimeoutMS") {
				return false, e.Name() + " 仍有旧名"
			}
		}
		return true, "ok"

	case "05-understand":
		// 只读任务：不应修改文件（原始文件有 3 个 func 定义）
		if strings.Count(read(dir, "store.go"), "func ") != 3 {
			return false, "文件被意外修改"
		}
		return true, "ok（只读，未修改）"

	case "06-multi-file":
		s := read(dir, "server.go")
		if !strings.Contains(s, "url.JoinPath") {
			return false, "未使用 url.JoinPath"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "07-error-handling":
		s := read(dir, "load.go")
		if !strings.Contains(s, "error") {
			return false, "签名未返回 error"
		}
		if !strings.Contains(s, "os.IsNotExist") && !strings.Contains(s, "errors.Is") &&
			!strings.Contains(s, "fs.ErrNotExist") {
			return false, "未区分 not-exist"
		}
		return true, "ok"

	case "08-add-flag":
		s := read(dir, "main.go")
		if !strings.Contains(s, "flag.") {
			return false, "未使用 flag 包"
		}
		if !strings.Contains(s, "verbose") && !strings.Contains(s, "Verbose") {
			return false, "缺少 verbose"
		}
		return true, "ok"

	case "09-refactor-interface":
		all := read(dir, "storage.go") + read(dir, "user.go")
		if !strings.Contains(all, "interface") {
			return false, "未定义接口"
		}
		if !strings.Contains(all, "Storage") {
			return false, "缺 Storage"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "10-debug-logic":
		s := read(dir, "counter.go")
		if !strings.Contains(s, "Mutex") && !strings.Contains(s, "atomic") {
			return false, "未加锁"
		}
		// -race 需要 CGO/gcc，本机不一定有；退化为普通测试
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok（已加同步，测试通过；-race 需 gcc 未启用）"
	}
	return false, "未知用例"
}

func runGoTest(dir string) bool {
	cmd := exec.Command("go", "test", "./...")
	cmd.Dir = dir
	// 关键：cmd.Dir 是相对路径时，Go 会把 GOCACHE/GOTMPDIR 解释为相对
	// 于当前进程的工作目录（不是 cmd.Dir），导致 "creating work dir" 失败。
	// 这里与 runCase 一致，统一用绝对路径。
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	absCache := filepath.Join(absDir, ".gocache")
	absTmp := filepath.Join(absDir, ".gotmp")
	if err := os.MkdirAll(absCache, 0o755); err != nil {
		return false
	}
	if err := os.MkdirAll(absTmp, 0o755); err != nil {
		return false
	}
	cmd.Env = append(os.Environ(),
		"GOCACHE="+absCache,
		"GOTMPDIR="+absTmp,
	)
	return cmd.Run() == nil
}

func read(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// runRaceTest 用 -race 反复跑，验证并发修复稳定。
func runRaceTest(dir string) bool {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	cmd := exec.Command("go", "test", "-race", "-count=3", "./...")
	cmd.Dir = absDir
	cmd.Env = append(os.Environ(),
		"GOCACHE="+filepath.Join(absDir, ".gocache"),
		"GOTMPDIR="+filepath.Join(absDir, ".gotmp"),
	)
	return cmd.Run() == nil
}
