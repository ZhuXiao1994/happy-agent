// Command realrepo 在真实开源仓库上验收 agent 能力。
//
// 与 testdata/bench 的区别：bench 是我手工造的小 fixture，
// realrepo 用 GOMODCACHE 里的真实第三方库（真实结构、真实调用链、历史遗留格式问题）。
//
// 用法：
//
//	go run ./tools/realrepo -list                        # 列出可用仓库
//	go run ./tools/realrepo -repo github.com/google/uuid -task understand
//	go run ./tools/realrepo -repo github.com/google/uuid -all
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Task 是一个真实仓库任务。
type Task struct {
	Name  string
	Mode  string // plan / yolo
	Ask   string
	Check func(dir, output string) (bool, string)
}

func main() {
	repo := flag.String("repo", "", "仓库路径（相对 GOMODCACHE）")
	taskName := flag.String("task", "", "只跑指定任务")
	all := flag.Bool("all", false, "跑全部任务")
	list := flag.Bool("list", false, "列出可用仓库")
	bin := flag.String("bin", "happy.exe", "happy 二进制")
	flag.Parse()

	if *list {
		listRepos()
		return
	}
	if *repo == "" {
		fmt.Fprintln(os.Stderr, "需要 -repo 或 -list")
		os.Exit(2)
	}

	work, err := prepare(*repo)
	if err != nil {
		fmt.Fprintf(os.Stderr, "准备仓库失败: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(filepath.Dir(work))

	fmt.Printf("工作副本: %s\n\n", work)

	pass, total := 0, 0
	for _, tsk := range tasks() {
		if *taskName != "" && tsk.Name != *taskName {
			continue
		}
		if *taskName == "" && !*all {
			continue
		}
		total++
		start := time.Now()
		out, err := runTask(*bin, work, tsk)
		dur := time.Since(start)
		if err != nil {
			fmt.Printf("[FAIL] %-18s %6.1fs  运行失败: %v\n", tsk.Name, dur.Seconds(), err)
			continue
		}
		ok, why := tsk.Check(work, out)
		if ok {
			pass++
			fmt.Printf("[PASS] %-18s %6.1fs  %s\n", tsk.Name, dur.Seconds(), why)
		} else {
			fmt.Printf("[FAIL] %-18s %6.1fs  %s\n", tsk.Name, dur.Seconds(), why)
		}
	}
	if total > 0 {
		fmt.Printf("\n通过 %d/%d\n", pass, total)
		if pass < total {
			os.Exit(1)
		}
	}
}

// prepare 把 GOMODCACHE 里的仓库复制到工作区（模块缓存是只读的）。
func prepare(repoPath string) (string, error) {
	mod := goEnv("GOMODCACHE")
	if mod == "" {
		return "", fmt.Errorf("无法获取 GOMODCACHE")
	}
	src := filepath.Join(mod, filepath.FromSlash(repoPath))
	if _, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("仓库不存在于模块缓存: %s", src)
	}

	base := os.Getenv("REALREPO_TMP")
	if base == "" {
		base = filepath.Join(".", ".realrepo-tmp")
	}
	os.MkdirAll(base, 0o755)
	dst, err := os.MkdirTemp(base, "repo-")
	if err != nil {
		return "", err
	}
	work := filepath.Join(dst, filepath.Base(repoPath))
	if err := copyTree(src, work); err != nil {
		return "", err
	}
	return work, nil
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func runTask(bin, work string, t Task) (string, error) {
	args := []string{"--workspace", work, "--mode", t.Mode, t.Ask}
	cmd := exec.Command(bin, args...)
	// 让子进程的 go 命令能正常构建（沙箱下默认缓存可能不可写）
	absWork, _ := filepath.Abs(work)
	cache := filepath.Join(filepath.Dir(absWork), ".gocache")
	tmp := filepath.Join(filepath.Dir(absWork), ".gotmp")
	os.MkdirAll(cache, 0o755)
	os.MkdirAll(tmp, 0o755)
	cmd.Env = append(os.Environ(),
		"NO_COLOR=1",
		"GOCACHE="+cache,
		"GOTMPDIR="+tmp,
		"GOFLAGS=-mod=mod",
		"GOPROXY=off",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func goEnv(key string) string {
	out, err := exec.Command("go", "env", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func listRepos() {
	mod := goEnv("GOMODCACHE")
	if mod == "" {
		fmt.Fprintln(os.Stderr, "无法获取 GOMODCACHE")
		return
	}
	host := "github.com"
	root := filepath.Join(mod, host)
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取 %s 失败: %v\n", root, err)
		return
	}
	for _, org := range entries {
		if !org.IsDir() {
			continue
		}
		subs, _ := os.ReadDir(filepath.Join(root, org.Name()))
		for _, s := range subs {
			dir := filepath.Join(root, org.Name(), s.Name())
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
				continue
			}
			n := countFiles(dir, ".go")
			tn := countFiles(dir, "_test.go")
			if n >= 10 {
				fmt.Printf("%-55s %3d go 文件, %2d 测试文件\n",
					host+"/"+org.Name()+"/"+s.Name(), n, tn)
			}
		}
	}
}

func countFiles(dir, suffix string) int {
	n := 0
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, suffix) {
			n++
		}
		return nil
	})
	return n
}

// tasks 返回真实仓库上的验收任务。
//
// 注意：不同仓库形态差异很大（库/框架/断言工具/编解码），
// 用同一套"找解析入口"的任务会失配（例如断言库里没有"解析入口"）。
// 因此任务只依赖"可自验证"的判据：文件定位真实存在、构建不被破坏。
func tasks() []Task {
	return []Task{
		{
			Name: "understand", Mode: "plan",
			Ask: "这个库提供了哪些主要的导出类型和函数？按功能分组说明，列出文件位置。只回答，不要改文件。",
			Check: func(dir, out string) (bool, string) {
				if len([]rune(out)) < 500 {
					return false, fmt.Sprintf("回答过短（%d 字符）", len([]rune(out)))
				}
				if !strings.Contains(out, ".go") {
					return false, "未提到任何 .go 文件"
				}
				if n := countExportedIdents(out); n < 5 {
					return false, fmt.Sprintf("导出符号不足（%d 个）", n)
				}
				return true, "回答含文件定位与多个导出符号"
			},
		},
		{
			Name: "locate-real-file", Mode: "plan",
			// 关键：只要求"给出一个真实存在的文件+行号"，不假定具体语义。
			// 这样对库、框架、断言工具都成立，且可机械验证。
			Ask: "找这个仓库里行数最多的那个 .go 源文件，告诉我它的相对路径和总行数，" +
				"并引用其中任意一个函数的定义所在行号（格式：文件:行号）。只回答，不要改文件。",
			Check: func(dir, out string) (bool, string) {
				loc := findFileLinePattern(out)
				if loc == "" {
					return false, "未给出 文件:行号 形式的位置"
				}
				if !fileExistsIn(dir, loc) {
					return false, "给出的文件不存在: " + loc
				}
				// 额外校验：它报的"行数最多"是否属实
				if !isLargestFile(dir, loc) {
					return false, "报的文件不是行数最多的: " + loc
				}
				return true, "正确定位最大文件 " + loc
			},
		},
		{
			Name: "build-clean", Mode: "plan",
			Ask: "运行 go build ./... 和 go vet ./...，报告结果。不要修改任何文件。",
			Check: func(dir, out string) (bool, string) {
				if !buildOK(dir) {
					return false, "构建被破坏"
				}
				return true, "构建正常"
			},
		},
	}
}

// isLargestFile 校验 loc 指向的文件是否真的是仓库里 .go 行数最多的。
func isLargestFile(dir, loc string) bool {
	file := loc
	if i := strings.LastIndex(loc, ":"); i > 0 {
		file = loc[:i]
	}
	// 允许只写 basename：拼出实际路径
	abs := filepath.Join(dir, filepath.FromSlash(file))
	if _, err := os.Stat(abs); err != nil {
		base := filepath.Base(filepath.FromSlash(file))
		filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && info.Name() == base {
				abs = p
			}
			return nil
		})
	}

	maxLines, maxFile := 0, ""
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") {
			return nil
		}
		data, e := os.ReadFile(p)
		if e != nil {
			return nil
		}
		n := strings.Count(string(data), "\n") + 1
		if n > maxLines {
			maxLines, maxFile = n, p
		}
		return nil
	})
	a, _ := filepath.Abs(abs)
	b, _ := filepath.Abs(maxFile)
	return a == b
}

func buildOK(dir string) bool {
	absDir, _ := filepath.Abs(dir)
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = absDir
	// 关键：用离线模式。真实仓库常有未预热的依赖，
	// 联网解析在沙箱子进程里会被拒绝，导致误判"构建被破坏"。
	cmd.Env = append(os.Environ(),
		"GOCACHE="+filepath.Join(filepath.Dir(absDir), ".gocache"),
		"GOTMPDIR="+filepath.Join(filepath.Dir(absDir), ".gotmp"),
		"GOFLAGS=-mod=mod",
		"GOPROXY=off",
	)
	return cmd.Run() == nil
}

// countExportedIdents 统计文本中形如 Go 导出标识符的独立词数（去重）。
// 用于通用地判断"回答是否真的提到了具体符号"，不依赖某个具体库的名字。
func countExportedIdents(s string) int {
	seen := map[string]bool{}
	word := strings.Builder{}
	flush := func() {
		w := word.String()
		word.Reset()
		if len(w) < 2 || len(w) > 40 {
			return
		}
		c := w[0]
		if !(c >= 'A' && c <= 'Z') {
			return
		}
		// 排除常见英文句首词
		switch w {
		case "The", "This", "That", "These", "There", "Then", "And", "But", "For",
			"If", "In", "Is", "It", "Or", "So", "To", "We", "You", "No", "Not",
			"File", "Func", "Type", "Interface", "Struct", "Package":
			return
		}
		seen[w] = true
	}
	for _, r := range s {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			word.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return len(seen)
}
