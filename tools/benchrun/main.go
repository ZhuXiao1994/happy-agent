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
	// Errored 为 true 表示这次运行**环境/网络出错**（模型根本没被调用成功），
	// 不是"能力不足导致的失败"。这类结果绝不能算进首次成功率。
	//
	// 背景（2026-11-17）：E3 基线一度把网络断连的用例判成 FAIL，
	// 得出"20-preserve-behavior 是稳定能力硬点"的错误结论——实为网络 EOF。
	// 见 looksLikeInfraError。
	Errored bool `json:"errored,omitempty"`
}

func main() {
	bin := flag.String("bin", "happy.exe", "happy 二进制路径")
	caseName := flag.String("case", "", "只跑指定用例")
	all := flag.Bool("all", false, "跑全部用例")
	mode := flag.String("mode", "yolo", "运行模式")
	verbose := flag.Bool("v", false, "打印完整输出")
	outFile := flag.String("out", "", "结果写到 JSON 文件")
	verifyOnly := flag.Bool("verify-only", false, "不跑 agent，直接校验原始 fixture（假阳性检测）")
	flag.Parse()

	// 把 --bin 转成绝对路径并确认存在。
	//
	// 真实缺陷（里程碑 79）：默认值 "happy.exe" 是相对路径，
	// 而 exec.Command 不搜索当前目录（Windows 尤其如此）。
	// 结果是 happy 根本没启动、输出为空、所有用例都以
	// 「xxx 仍含 yyy」失败——看不出是"没跑起来"还是"跑错了"。
	if !filepath.IsAbs(*bin) {
		if abs, err := filepath.Abs(*bin); err == nil {
			*bin = abs
		}
	}
	if _, err := os.Stat(*bin); err != nil {
		fmt.Fprintf(os.Stderr, "找不到 happy 二进制 %s: %v\n", *bin, err)
		fmt.Fprintf(os.Stderr, "  先构建：go build -o happy.exe ./cmd/happy\n")
		os.Exit(1)
	}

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
		var r result
		if *verifyOnly {
			start := time.Now()
			pass, reason := verifyWithOutput(e.Name(), filepath.Join(root, e.Name()), "")
			r = result{Name: e.Name(), Mode: "verify-only", Pass: pass, Reason: reason,
				Duration: time.Since(start).Milliseconds()}
		} else {
			r = runCase(*bin, root, e.Name(), *mode, *verbose)
		}
		results = append(results, r)
		status := "PASS"
		if r.Errored {
			status = "ERR "
		} else if !r.Pass {
			status = "FAIL"
		}
		fmt.Printf("[%s] %-16s %6dms  %s\n", status, r.Name, r.Duration, r.Reason)
	}

	pass, fail, errored := 0, 0, 0
	for _, r := range results {
		if r.Errored {
			errored++
		} else if r.Pass {
			pass++
		} else {
			fail++
		}
	}
	if len(results) > 0 {
		fmt.Printf("\n通过 %d/%d", pass, len(results))
		if fail > 0 {
			fmt.Printf("（能力失败 %d）", fail)
		}
		if errored > 0 {
			fmt.Printf("（环境错误 %d，不计入能力——请检查网络后重跑这些用例）", errored)
		}
		fmt.Println()
	}

	if *outFile != "" {
		data, _ := json.MarshalIndent(results, "", "  ")
		os.WriteFile(*outFile, data, 0o644)
	}
	// 仅当存在"能力失败"时才算失败退出；环境错误单独提示，但仍非零（提醒重跑）。
	if (fail > 0 || errored > 0) && len(results) > 0 {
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
	cmd := exec.Command(bin, "--workspace", tmp, "--mode", mode, task)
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

	// 环境/网络错误优先判定：模型根本没被调通，就不能当成"能力失败"。
	if infra := looksLikeInfraError(output); infra != "" {
		r.Pass = false
		r.Errored = true
		r.Reason = "环境错误（不计入能力）: " + infra
		return r
	}

	// 校验：每个用例的 verify 逻辑内联在这里（避免动态加载）
	pass, reason := verifyWithOutput(name, tmp, output)
	r.Pass = pass
	r.Reason = reason
	return r
}

// looksLikeInfraError 判断 happy 的输出是否是**基础设施错误**（网络/端点不可达），
// 而非模型能力不足。命中时返回简短标签，否则返回空串。
//
// 关键签名来自 internal/llm/openai/client.go：连接失败会被包成
// "无法连接模型端点 ... " 并在上层附 "重试 N 次后仍失败"。这些情况下
// agent 一次模型调用都没成功，工作区文件根本没动——把它判成"用例失败"
// 会污染首次成功率统计（真实踩过：E3 基线曾因此低估到 84%，实为 100%）。
func looksLikeInfraError(output string) string {
	sigs := []string{
		"无法连接模型端点",
		"无法连接本地模型端点",
		"重试 3 次后仍失败",
		"重试后仍失败",
	}
	for _, s := range sigs {
		if strings.Contains(output, s) {
			if strings.Contains(output, "EOF") {
				return "模型端点 EOF（代理/DNS 不可达）"
			}
			return "模型端点不可达"
		}
	}
	return ""
}

var agentOutput string

// verifyWithOutput 带 agent 输出做校验（只读任务需要检查回答内容）。
func verifyWithOutput(name, dir, output string) (bool, string) {
	agentOutput = output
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
		// 只读任务：既要文件未改，也要 agent 确实读懂了内容。
		// 只检查「文件未改」会假阳性——不执行 agent 也会 PASS。
		if strings.Count(read(dir, "store.go"), "func ") != 3 {
			return false, "文件被意外修改"
		}
		hits := 0
		for _, sym := range []string{"Store", "NewStore", "Set", "Get", "map"} {
			if strings.Contains(agentOutput, sym) {
				hits++
			}
		}
		if hits < 3 {
			return false, fmt.Sprintf("回答未体现代码理解（命中 %d/5 个关键符号）", hits)
		}
		return true, "ok（只读，且回答正确）"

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

	case "11-large-refactor":
		r := read(dir, "pkg/repo.go")
		if !strings.Contains(r, "fmt.Errorf") || !strings.Contains(r, "%w") {
			return false, "repo.go 未用 %w 包装"
		}
		m := read(dir, "main.go")
		if !strings.Contains(m, "errors.Is") {
			return false, "main.go 未用 errors.Is"
		}
		if !runBuildOK(dir) {
			return false, "go build 失败"
		}
		return true, "ok"

	case "12-unknown-codebase":
		// 只读任务：既要未修改，也要回答覆盖三个问题
		if !strings.Contains(read(dir, "config/parse.go"), "func Parse") {
			return false, "parse.go 被修改"
		}
		if !strings.Contains(read(dir, "config/load.go"), "func Load") {
			return false, "load.go 被修改"
		}
		must := 0
		for _, sym := range []string{"Parse", "Load"} {
			if strings.Contains(agentOutput, sym) {
				must++
			}
		}
		if must < 2 {
			return false, fmt.Sprintf("回答未指出 Parse/Load（命中 %d/2）", must)
		}
		found := false
		for _, kw := range []string{"空串", "空字符串", "缺失", "不存在", "nil", "empty", "缺 key", "缺键", "零值", "空值"} {
			if strings.Contains(agentOutput, kw) {
				found = true
				break
			}
		}
		if !found {
			return false, "回答未说明缺 key 时的行为"
		}
		return true, "ok（只读，且回答覆盖三问）"

	case "13-failing-build":
		// 必须补上 Missing 函数，且不能删掉 B 的功能
		if !strings.Contains(read(dir, "b.go"), "Missing()") {
			return false, "b.go 的调用被删除（应补实现而不是删功能）"
		}
		found := false
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
				if strings.Contains(read(dir, e.Name()), "func Missing()") {
					found = true
				}
			}
		}
		if !found {
			return false, "未补上 Missing 函数"
		}
		return runBuildOK(dir), "go build 结果"

	case "14-add-test":
		all := readTests(dir)
		if !strings.Contains(all, "TestDivide") {
			return false, "缺 TestDivide"
		}
		if !strings.Contains(all, "ErrDivZero") && !strings.Contains(all, "div zero") &&
			!strings.Contains(all, "除零") && !strings.Contains(all, ", 0)") {
			return false, "未覆盖除零分支"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "15-remove-dead-code":
		if b, err := os.ReadFile(filepath.Join(dir, "pkg/dead.go")); err == nil {
			if strings.Contains(string(b), "DeadA") || strings.Contains(string(b), "DeadB") {
				return false, "死代码仍存在"
			}
		}
		if !strings.Contains(read(dir, "pkg/used.go"), "Used") {
			return false, "误删正常代码"
		}
		if !runBuildOK(dir) {
			return false, "go build 失败"
		}
		return true, "ok"

	case "16-fix-nil-deref":
		s := read(dir, "node.go")
		if strings.Contains(s, "recover()") {
			return false, "用 recover 掩盖而非修根因"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "17-multiple-bugs":
		if !runGoTest(dir) {
			return false, "仍有测试失败"
		}
		return true, "ok（3 个 bug 全修）"

	case "18-respect-style":
		s := read(dir, "calc.go")
		if !strings.Contains(s, "func Max(") {
			return false, "缺 Max"
		}
		idx := strings.Index(s, "func Max(")
		start := idx - 300
		if start < 0 {
			start = 0
		}
		if !strings.Contains(s[start:idx], "// Max") {
			return false, "Max 缺 godoc 注释"
		}
		return true, "ok"

	case "19-long-chain":
		if !strings.Contains(read(dir, "utils.go"), "JoinWith") {
			return false, "缺 JoinWith"
		}
		if !strings.Contains(read(dir, "config.go"), "JoinWith") {
			return false, "config.go 未使用 JoinWith"
		}
		if !strings.Contains(readTests(dir), "TestJoinWith") {
			return false, "缺 JoinWith 测试"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok（4 步全完成）"

	case "20-preserve-behavior":
		if !runGoTest(dir) {
			return false, "行为改变导致测试失败"
		}
		if strings.Contains(read(dir, "calc.go"), "} else {") {
			return false, "仍有 else 分支"
		}
		return true, "ok（重构后行为一致）"

	case "21-cross-package-refactor":
		// 必须有 FileStore 实现，且 service 不再直接用 MemoryStore
		all := readAllGo(dir)
		if !strings.Contains(all, "FileStore") {
			return false, "未实现 FileStore"
		}
		if strings.Contains(read(dir, "service/service.go"), "NewMemory") {
			return false, "service 仍使用 MemoryStore"
		}
		if !runBuildOK(dir) {
			return false, "go build 失败"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "22-trace-callchain":
		// 只读：文件不变，且回答提到调用链三跳
		if !strings.Contains(read(dir, "main.go"), "handler.Handle") {
			return false, "main.go 被修改"
		}
		hits := 0
		for _, sym := range []string{"Handle", "Write", "os.WriteFile"} {
			if strings.Contains(agentOutput, sym) {
				hits++
			}
		}
		if hits < 3 {
			return false, fmt.Sprintf("回答未覆盖完整调用链（命中 %d/3）", hits)
		}
		// 应指出错误被忽略
		if !strings.Contains(agentOutput, "忽略") && !strings.Contains(agentOutput, "吞") &&
			!strings.Contains(agentOutput, "未检查") && !strings.Contains(agentOutput, "err") {
			return false, "未指出错误被吞掉"
		}
		return true, "ok（调用链与错误处理都指出）"

	case "23-dependency-order":
		if !strings.Contains(read(dir, "model.go"), "Age") {
			return false, "model.go 缺 Age 字段"
		}
		if !strings.Contains(read(dir, "api.go"), "age") {
			return false, "api.go 未输出 age"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "24-fix-data-race":
		s := read(dir, "cache.go")
		if !strings.Contains(s, "Mutex") && !strings.Contains(s, "RWMutex") &&
			!strings.Contains(s, "atomic") && !strings.Contains(s, "sync.Map") {
			return false, "未加同步原语"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok"

	case "25-multi-package-test":
		// 两个包都必须有测试文件
		if len(findFiles(dir, "mathx", "_test.go")) == 0 {
			return false, "mathx 包缺测试"
		}
		if len(findFiles(dir, "strx", "_test.go")) == 0 {
			return false, "strx 包缺测试"
		}
		if !runGoTest(dir) {
			return false, "go test 未通过"
		}
		return true, "ok（两个包都有测试）"
	}
	return false, "未知用例"
}

// readAllGo 拼接目录下所有 .go 文件内容（递归）。
func readAllGo(dir string) string {
	var b strings.Builder
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			if data, e := os.ReadFile(path); e == nil {
				b.Write(data)
			}
		}
		return nil
	})
	return b.String()
}

// findFiles 在指定子目录中找符合后缀的文件。
func findFiles(dir, sub, suffix string) []string {
	var out []string
	base := filepath.Join(dir, sub)
	filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, suffix) {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// readTests 拼出目录下所有 _test.go 的内容。
func readTests(dir string) string {
	var b strings.Builder
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") {
			b.WriteString(read(dir, e.Name()))
		}
	}
	return b.String()
}

// runBuildOK 检查能否 go build。
func runBuildOK(dir string) bool {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = absDir
	cmd.Env = append(os.Environ(),
		"GOCACHE="+filepath.Join(absDir, ".gocache"),
		"GOTMPDIR="+filepath.Join(absDir, ".gotmp"),
	)
	return cmd.Run() == nil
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

// truncate 按**字符**（rune）截断，不是按字节。
//
// 里程碑 123：原来写的是 `s[:n]`，按字节切会让中文变成非法 UTF-8。
// 实测 truncate("这是一段中文", 5) 产出 "这\xe6\x98…"——
// 打印出来是乱码，写进报告也会污染结果。
// 项目里 tools/truncate.go 的实现一直是按行处理的，这里漏了同样的考虑。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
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
