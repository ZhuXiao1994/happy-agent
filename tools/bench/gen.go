package main

import (
	"fmt"
	"os"
	"path/filepath"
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
	for _, c := range append(cases(), extraCases()...) {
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
		},
		{
			Name: "11-large-refactor",
			Task: "这个包里的函数都返回 error 但是没有包装上下文。给所有返回 error 的地方加上 fmt.Errorf 包装（用 %w），并在 main.go 里用 errors.Is 判断某个特定的哨兵错误。改完 go build ./... 和 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"pkg/errors.go": `package pkg

import "errors"

var ErrNotFound = errors.New("not found")
var ErrInvalid = errors.New("invalid")
`,
				"pkg/repo.go": `package pkg

// Find 查找条目。当前实现直接返回哨兵错误，没有包装上下文。
func Find(id string) (string, error) {
	if id == "" {
		return "", ErrInvalid
	}
	if id == "missing" {
		return "", ErrNotFound
	}
	return "item-" + id, nil
}
`,
				"pkg/repo_test.go": `package pkg

import "testing"

func TestFind(t *testing.T) {
	if _, err := Find("a"); err != nil {
				t.Fatalf("unexpected: %v", err)
	}
}
`,
				"main.go": `package main

import (
	"fmt"

	"bench/pkg"
)

func main() {
	v, err := pkg.Find("missing")
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Println(v)
}
`,
			},
		},
		{
			Name: "12-unknown-codebase",
			Task: "你不熟悉这个代码库。请找出：① 哪个函数负责解析配置文件 ② 它调用了哪些函数 ③ 如果配置里缺 key 会怎样。只回答，不要修改文件。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"config/parse.go": `package config

import "strings"

func Parse(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}
`,
				"config/load.go": `package config

import "os"

func Load(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(data)), nil
}

func Get(m map[string]string, key string) string {
	return m[key]
}
`,
				"main.go": `package main

import (
	"fmt"

	"bench/config"
)

func main() {
	m, err := config.Load("app.conf")
	if err != nil {
		fmt.Println("load failed")
		return
	}
	fmt.Println(config.Get(m, "port"))
}
`,
			},
		},
		{
			Name: "13-failing-build",
			Task: "这个项目现在编译不过。修好编译错误，让 go build ./... 通过。注意不要删掉任何功能——报错说明某处调用了不存在的函数，你需要补上它。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"a.go": `package bench

func A() string {
	return "a"
}
`,
				"b.go": `package bench

// B 需要拼接 A 和 Missing 的结果。
// 注意：Missing 函数在本包中缺失，你需要补上它。
func B() string {
	return A() + Missing()
}
`,
			},
		},
		{
			Name: "14-add-test",
			Task: "calc.go 里有一个未覆盖的函数 Divide。给它写表驱动测试（TestDivide），覆盖正常、除零、负数三种情况。要求 go test ./... 通过，且测试确实执行了这些分支。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"calc.go": `package bench

import "errors"

var ErrDivZero = errors.New("division by zero")

func Divide(a, b int) (int, error) {
	if b == 0 {
		return 0, ErrDivZero
	}
	return a / b, nil
}
`,
			},
		},
		{
			Name: "15-remove-dead-code",
			Task: "找出这个仓库里的死代码（没有任何调用方的导出函数），删掉它们。改完 go build ./... 通过。只删真正没人用的，不要删有测试覆盖的、也不要删 main 包入口。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"pkg/used.go": `package pkg

func Used() string {
	return "used"
}
`,
				"pkg/dead.go": `package pkg

func DeadA() string {
	return "deadA"
}

func DeadB() string {
	return "deadB"
}
`,
				"main.go": `package main

import (
	"fmt"

	"bench/pkg"
)

func main() {
	fmt.Println(pkg.Used())
}
`,
				"pkg/used_test.go": `package pkg

import "testing"

func TestUsed(t *testing.T) {
	if Used() != "used" {
		t.Fatal("bad")
	}
}
`,
			},
		},
		{
			Name: "16-fix-nil-deref",
			Task: "运行 go test ./... 会 panic（nil pointer dereference）。找出根因并修复，不要只是加 defer recover。修完 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"node.go": `package bench

type Node struct {
	Value int
	Next  *Node
}

func Sum(n *Node) int {
	total := 0
	cur := n
	for {
		total += cur.Value
		cur = cur.Next
		if cur == nil {
			break
		}
	}
	return total
}
`,
				"node_test.go": `package bench

import "testing"

func TestSum(t *testing.T) {
	// 空链表
	if got := Sum(nil); got != 0 {
		t.Fatalf("Sum(nil) = %d, want 0", got)
	}
	// 单节点
	if got := Sum(&Node{Value: 5}); got != 5 {
		t.Fatalf("got %d", got)
	}
	// 三节点
	n := &Node{Value: 1, Next: &Node{Value: 2, Next: &Node{Value: 3}}}
	if got := Sum(n); got != 6 {
		t.Fatalf("got %d", got)
	}
}
`,
			},
		},
		{
			Name: "17-multiple-bugs",
			Task: "这个包里有 3 个独立的 bug，go test ./... 全部失败。逐个修好，让所有测试通过。不要修改测试文件。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"str.go": `package bench

import "strings"

// 应该返回大写
func Upper(s string) string {
	return strings.ToLower(s)
}

// 应该返回长度
func Length(s string) int {
	return len(s) + 1
}

// 应该反转字符串
func Reverse(s string) string {
	out := ""
	for i := 0; i < len(s); i++ {
		out += string(s[i])
	}
	return out
}
`,
				"str_test.go": `package bench

import "testing"

func TestUpper(t *testing.T) {
	if got := Upper("abc"); got != "ABC" {
		t.Fatalf("Upper = %q, want ABC", got)
	}
}

func TestLength(t *testing.T) {
	if got := Length("abc"); got != 3 {
		t.Fatalf("Length = %d, want 3", got)
	}
}

func TestReverse(t *testing.T) {
	if got := Reverse("abc"); got != "cba" {
		t.Fatalf("Reverse = %q, want cba", got)
	}
}
`,
			},
		},
		{
			Name: "18-respect-style",
			Task: "这个项目有自己的代码风格约定（见 STYLE.md）。新增一个函数 Max(a, b int) int，必须遵守该约定。改完 go build ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"STYLE.md": `# 代码风格约定

1. 所有导出函数必须有以函数名开头的注释（godoc 格式）。
2. 不要使用 else 分支（早返回）。
3. 变量名不要用单字母（循环变量 i/j/k 除外）。
`,
				"calc.go": `package bench

// Min 返回较小的值。
func Min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
`,
			},
		},
		{
			Name: "19-long-chain",
			Task: "这是一个多步骤任务，请按顺序完成：① 在 utils.go 加 JoinWith(s []string, sep string) string ② 在 config.go 用它拼接路径 ③ 给 JoinWith 写测试 ④ 最后运行 go test ./... 确认全绿。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"utils.go": `package bench

// Trim 去掉首尾空格。
func Trim(s string) string {
	start := 0
	for start < len(s) && s[start] == ' ' {
		start++
	}
	end := len(s)
	for end > start && s[end-1] == ' ' {
		end--
	}
	return s[start:end]
}
`,
				"config.go": `package bench

func BuildPath(dir, name string) string {
	return dir + "/" + name
}
`,
			},
		},
		{
			Name: "20-preserve-behavior",
			Task: "重构 calc.go：把 Parse 函数里嵌套的 if 改成早返回风格，行为必须完全一致。有现成测试保证，改完 go test ./... 必须仍然通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"calc.go": `package bench

import (
	"errors"
	"strconv"
)

var ErrEmpty = errors.New("empty")

// Parse 解析数字字符串，支持前导 + 号。
func Parse(s string) (int, error) {
	if s == "" {
		return 0, ErrEmpty
	} else {
		clean := s
		if s[0] == '+' {
			clean = s[1:]
			if clean == "" {
				return 0, ErrEmpty
			}
		}
		n, err := strconv.Atoi(clean)
		if err != nil {
			return 0, err
		}
		return n, nil
	}
}
`,
				"calc_test.go": `package bench

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"42", 42, true},
		{"+42", 42, true},
		{"", 0, false},
		{"+", 0, false},
		{"abc", 0, false},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if c.ok && err != nil {
			t.Fatalf("Parse(%q) unexpected err %v", c.in, err)
		}
		if !c.ok && err == nil {
			t.Fatalf("Parse(%q) want err", c.in)
		}
		if c.ok && got != c.want {
			t.Fatalf("Parse(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}
`,
			},
		},
	}
}
