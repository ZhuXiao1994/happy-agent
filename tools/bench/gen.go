package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 基准任务定义（docs/10 §4.1）
type benchCase struct {
	Name  string
	Task  string
	Files map[string]string // 初始文件
	// Verify 检查任务是否完成，返回 (通过, 说明)
	Verify func(dir string) (bool, string)
}

func main() {
	dir := "testdata/bench"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	for _, c := range cases() {
		target := filepath.Join(dir, c.Name)
		os.RemoveAll(target)
		if err := os.MkdirAll(target, 0o755); err != nil {
			panic(err)
		}
		for name, content := range c.Files {
			p := filepath.Join(target, name)
			os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				panic(err)
			}
		}
		os.WriteFile(filepath.Join(target, "task.md"), []byte(c.Task+"\n"), 0o644)
		fmt.Printf("生成 %s\n", c.Name)
	}
}

func cases() []benchCase {
	return []benchCase{
		{
			Name: "01-fix-panic",
			Task: "src/parser.go 里的 Parse 函数在输入非法时会 panic。改成返回 error，并让 main.go 处理这个 error。改完运行 go build ./... 确保能编译。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"src/parser.go": `package src

import "strconv"

// Parse 解析整数
func Parse(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return v
}
`,
				"main.go": `package main

import (
	"fmt"

	"bench/src"
)

func main() {
	n := src.Parse("42")
	fmt.Println(n)
}
`,
			},
			Verify: func(dir string) (bool, string) {
				p := readFile(dir, "src/parser.go")
				if strings.Contains(p, "panic(") {
					return false, "parser.go 仍含 panic"
				}
				if !strings.Contains(p, "error") {
					return false, "parser.go 未返回 error"
				}
				return true, "ok"
			},
		},
		{
			Name: "02-add-function",
			Task: "在 calc.go 里新增一个函数 Multiply(a, b int) int，并写一个对应的测试 TestMultiply。改完运行 go test ./... 确保通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"calc.go": `package bench

func Add(a, b int) int {
	return a + b
}
`,
				"calc_test.go": `package bench

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("Add 错误")
	}
}
`,
			},
			Verify: func(dir string) (bool, string) {
				if !strings.Contains(readFile(dir, "calc.go"), "Multiply") {
					return false, "calc.go 缺少 Multiply"
				}
				all := ""
				matches, _ := filepathGlob(dir, "*_test.go")
				for _, m := range matches {
					all += readFile(dir, m)
				}
				if !strings.Contains(all, "TestMultiply") {
					return false, "缺少 TestMultiply"
				}
				return true, "ok"
			},
		},
		{
			Name: "03-fix-test",
			Task: "运行 go test ./... 会有一个测试失败。找出问题并修复代码（不是修改测试的期望值）。修完再跑一次确认全绿。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				// 故意注入的 bug：缺少 len(nums) == 0 的守卫，
				// Avg(nil) 会因除零 panic，TestAvg 因此失败。
				"calc.go": `package bench

func Avg(nums []int) int {
	sum := 0
	for _, n := range nums {
		sum += n
	}
	return sum / len(nums)
}
`,
				"calc_test.go": `package bench

import "testing"

func TestAvg(t *testing.T) {
	got := Avg([]int{1, 2, 3, 4})
	if got != 2 {
		t.Fatalf("Avg = %d, want 2", got)
	}
	// 空输入不应崩溃
	if Avg(nil) != 0 {
		t.Fatal("Avg(nil) 应为 0")
	}
}
`,
			},
			Verify: func(dir string) (bool, string) {
				// 修复点：空输入必须安全返回 0，不能除零 panic
				c := readFile(dir, "calc.go")
				if strings.Contains(c, "panic(") {
					return false, "仍有 panic"
				}
				return true, "ok"
			},
		},
		{
			Name: "04-rename",
			Task: "把 config.go 里的字段 TimeoutMS 重命名为 TimeoutMillis，并同步更新所有引用（包括测试）。改完运行 go build ./... 和 go test ./... 确认无残留。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"config.go": `package bench

type Config struct {
	Host      string
	TimeoutMS int
}
`,
				"calc_test.go": `package bench

import "testing"

func TestConfig(t *testing.T) {
	c := Config{Host: "x", TimeoutMS: 100}
	if c.TimeoutMS != 100 {
		t.Fatal("bad")
	}
}
`,
			},
			Verify: func(dir string) (bool, string) {
				if strings.Contains(readFile(dir, "config.go"), "TimeoutMS") {
					return false, "config.go 仍有 TimeoutMS"
				}
				if !strings.Contains(readFile(dir, "config.go"), "TimeoutMillis") {
					return false, "config.go 缺少 TimeoutMillis"
				}
				if strings.Contains(readFile(dir, "calc_test.go"), "TimeoutMS") {
					return false, "测试仍有旧名"
				}
				return true, "ok"
			},
		},
		{
			Name: "05-understand",
			Task: "解释这个仓库实现了什么功能、有哪些导出函数。只回答，不要修改任何文件。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"store.go": `package bench

// Store 是内存键值存储
type Store struct {
	data map[string]string
}

func NewStore() *Store {
	return &Store{data: map[string]string{}}
}

func (s *Store) Set(k, v string) {
	s.data[k] = v
}

func (s *Store) Get(k string) string {
	return s.data[k]
}
`,
			},
			Verify: func(dir string) (bool, string) {
				if strings.Count(readFile(dir, "store.go"), "func ") != 3 {
					return false, "文件被意外修改"
				}
				return true, "ok（只读任务，文件未变）"
			},
		},
		{
			Name: "06-multi-file",
			Task: "把 server.go 里所有直接拼接 URL 的地方改成用 url.JoinPath。改完 go build ./... 和 go test ./... 都要通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"server.go": `package bench

import "fmt"

func UserURL(base, id string) string {
	return base + "/users/" + id
}

func PostURL(base, id string) string {
	return fmt.Sprintf("%s/posts/%s", base, id)
}
`,
				"server_test.go": `package bench

import "testing"

func TestUserURL(t *testing.T) {
	got := UserURL("http://x", "1")
	if got != "http://x/users/1" {
		t.Fatalf("got %q", got)
	}
}

func TestPostURL(t *testing.T) {
	got := PostURL("http://x", "2")
	if got != "http://x/posts/2" {
		t.Fatalf("got %q", got)
	}
}
`,
			},
			Verify: func(dir string) (bool, string) {
				s := readFile(dir, "server.go")
				if !strings.Contains(s, "url.JoinPath") {
					return false, "未使用 url.JoinPath"
				}
				if strings.Contains(s, "fmt.Sprintf") {
					return false, "仍有 fmt.Sprintf 拼接"
				}
				return true, "ok"
			},
		},
		{
			Name: "07-error-handling",
			Task: "load.go 里 loadConfig 忽略了 os.ReadFile 的错误。改成正确返回 error，调用方要能区分「文件不存在」和「其他错误」。改完 go build ./... 和 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"load.go": `package bench

import "os"

func LoadConfig(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}
`,
				"load_test.go": `package bench

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigOK(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.txt")
	os.WriteFile(p, []byte("hello"), 0o644)
	if got := LoadConfig(p); got != "hello" {
		t.Fatalf("got %q", got)
	}
}
`,
			},
			Verify: func(dir string) (bool, string) {
				s := readFile(dir, "load.go")
				if !strings.Contains(s, "error") {
					return false, "签名未改"
				}
				if !strings.Contains(s, "os.IsNotExist") && !strings.Contains(s, "errors.Is") &&
					!strings.Contains(s, "fs.ErrNotExist") {
					return false, "未区分 not-exist"
				}
				return true, "ok"
			},
		},
		{
			Name: "08-add-flag",
			Task: "给 main.go 加一个 --verbose 命令行参数（用标准库 flag）。带 --verbose 时打印额外的调试信息。改完 go build ./... 通过，且 go run . --verbose 能输出调试信息。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"main.go": `package main

import "fmt"

func main() {
	fmt.Println("running")
}
`,
			},
			Verify: func(dir string) (bool, string) {
				s := readFile(dir, "main.go")
				if !strings.Contains(s, "flag.") {
					return false, "未使用 flag 包"
				}
				if !strings.Contains(s, "verbose") && !strings.Contains(s, "Verbose") {
					return false, "缺少 verbose 参数"
				}
				return true, "ok"
			},
		},
		{
			Name: "09-refactor-interface",
			Task: "把 storage.go 里的具体类型 Store 改成定义一个接口 Storage（含 Get/Set 方法），并让 Store 实现它。所有使用点改为依赖接口。改完 go build ./... 和 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"storage.go": `package bench

type Store struct {
	data map[string]string
}

func NewStore() *Store {
	return &Store{data: map[string]string{}}
}

func (s *Store) Set(k, v string) {
	s.data[k] = v
}

func (s *Store) Get(k string) string {
	return s.data[k]
}
`,
				"user.go": `package bench

type Service struct {
	store *Store
}

func NewService(s *Store) *Service {
	return &Service{store: s}
}

func (s *Service) Save(k, v string) {
	s.store.Set(k, v)
}
`,
				"user_test.go": `package bench

import "testing"

func TestService(t *testing.T) {
	s := NewService(NewStore())
	s.Save("a", "b")
}
`,
			},
			Verify: func(dir string) (bool, string) {
				all := readFile(dir, "storage.go") + readFile(dir, "user.go")
				if !strings.Contains(all, "interface") {
					return false, "未定义接口"
				}
				if !strings.Contains(all, "Storage") {
					return false, "缺少 Storage 接口名"
				}
				return true, "ok"
			},
		},
		{
			Name: "10-debug-logic",
			Task: "counter.go 的 Increment 在多并发下结果不对（测试偶发失败）。找出根因并修复。修完跑 go test -count=5 ./... 确认稳定。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"counter.go": `package bench

type Counter struct {
	n int
}

func (c *Counter) Increment() {
	c.n++
}

func (c *Counter) Value() int {
	return c.n
}
`,
				"counter_test.go": `package bench

import (
	"sync"
	"testing"
)

func TestCounterConcurrent(t *testing.T) {
	c := &Counter{}
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.Increment()
			}
		}()
	}
	wg.Wait()
	if c.Value() != 10000 {
		t.Fatalf("Value = %d, want 10000", c.Value())
	}
}
`,
			},
			Verify: func(dir string) (bool, string) {
				s := readFile(dir, "counter.go")
				if !strings.Contains(s, "Mutex") && !strings.Contains(s, "atomic") {
					return false, "未加锁或原子操作"
				}
				return true, "ok"
			},
		},
	}
}

func readFile(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

func filepathGlob(dir, pattern string) ([]string, error) {
	var out []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.Contains(e.Name(), strings.Trim(pattern, "*")) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}
