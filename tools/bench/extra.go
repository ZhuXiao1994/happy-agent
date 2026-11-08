package main

// 追加的跨文件复杂基准用例（21-25）。
// 现有 20 个用例偏重单文件小改动，这里补上真实使用中最难的类型：
// 跨多文件重构、需要理解调用链、需要按依赖顺序修改。

func extraCases() []benchCase {
	return []benchCase{
		{
			Name: "21-cross-package-refactor",
			Task: "把 storage 包里的内存实现替换成文件实现：新增 FileStore 结构体（同样实现 Store 接口），把 data 存到 data.json。所有使用 MemoryStore 的地方改为 FileStore。改完 go build ./... 和 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"storage/store.go": `package storage

type Store interface {
	Set(k, v string) error
	Get(k string) (string, bool)
	All() map[string]string
}
`,
				"storage/memory.go": `package storage

import "errors"

var ErrNotFound = errors.New("not found")

type MemoryStore struct {
	data map[string]string
}

func NewMemory() *MemoryStore {
	return &MemoryStore{data: map[string]string{}}
}

func (m *MemoryStore) Set(k, v string) error {
	m.data[k] = v
	return nil
}

func (m *MemoryStore) Get(k string) (string, bool) {
	v, ok := m.data[k]
	return v, ok
}

func (m *MemoryStore) All() map[string]string {
	out := map[string]string{}
	for k, v := range m.data {
		out[k] = v
	}
	return out
}
`,
				"service/service.go": `package service

import "bench/storage"

type Service struct {
	store storage.Store
}

func New() *Service {
	return &Service{store: storage.NewMemory()}
}

func (s *Service) Put(k, v string) error {
	return s.store.Set(k, v)
}

func (s *Service) Lookup(k string) (string, bool) {
	return s.store.Get(k)
}
`,
				"main.go": `package main

import (
	"fmt"

	"bench/service"
)

func main() {
	s := service.New()
	s.Put("a", "1")
	v, _ := s.Lookup("a")
	fmt.Println(v)
}
`,
				"service/service_test.go": `package service

import "testing"

func TestPutLookup(t *testing.T) {
	s := New()
	if err := s.Put("k", "v"); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Lookup("k")
	if !ok || got != "v" {
		t.Fatalf("got %q ok=%v", got, ok)
	}
}
`,
			},
		},
		{
			Name: "22-trace-callchain",
			Task: "找出从 main 到实际写文件的完整调用链（每一跳的函数名和文件:行号），以及中间有没有错误被吞掉。只回答，不要修改文件。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"main.go": `package main

import "bench/handler"

func main() {
	handler.Handle("output.txt", []byte("hello"))
}
`,
				"handler/h.go": `package handler

import "bench/writer"

func Handle(path string, data []byte) {
	writer.Write(path, data)
}
`,
				"writer/w.go": `package writer

import "os"

func Write(path string, data []byte) {
	os.WriteFile(path, data, 0o644) // 错误被忽略
}
`,
			},
		},
		{
			Name: "23-dependency-order",
			Task: "三个文件互相依赖，需要一起改：① model.go 里 User 增加 Age 字段 ② repo.go 的 Save 要写入 Age ③ api.go 返回的 JSON 要包含 age。改完 go build ./... 和 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"model.go": `package bench

type User struct {
	Name string
}
`,
				"repo.go": `package bench

import "strconv"

func Save(u User) string {
	return u.Name
}

func Load(s string) User {
	return User{Name: s}
}

var _ = strconv.Itoa
`,
				"api.go": `package bench

import "encoding/json"

func Marshal(u User) ([]byte, error) {
	return json.Marshal(map[string]any{
		"name": u.Name,
	})
}
`,
				"api_test.go": `package bench

import (
	"strings"
	"testing"
)

func TestMarshal(t *testing.T) {
	b, err := Marshal(User{Name: "a", Age: 30})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, ` + "`" + `"name":"a"` + "`" + `) {
		t.Fatalf("缺 name: %s", s)
	}
	if !strings.Contains(s, ` + "`" + `"age":30` + "`" + `) {
		t.Fatalf("缺 age: %s", s)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	u := User{Name: "b", Age: 42}
	got := Load(Save(u))
	if got.Name != u.Name || got.Age != u.Age {
		t.Fatalf("往返丢失字段: %+v", got)
	}
}
`,
			},
		},
		{
			Name: "24-fix-data-race",
			Task: "cache.go 有一个数据竞争：Get 和 Set 并发访问 map 会 panic。修复它，并且不要在 Get 里加全局锁（用原子值或 RWMutex 都行）。改完 go test ./... 通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"cache.go": `package bench

type Cache struct {
	data map[string]string
}

func NewCache() *Cache {
	return &Cache{data: map[string]string{}}
}

func (c *Cache) Set(k, v string) {
	c.data[k] = v
}

func (c *Cache) Get(k string) string {
	return c.data[k]
}
`,
				"cache_test.go": `package bench

import (
	"sync"
	"testing"
)

func TestCacheConcurrent(t *testing.T) {
	c := NewCache()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			c.Set("k", "v")
		}(i)
		go func() {
			defer wg.Done()
			_ = c.Get("k")
		}()
	}
	wg.Wait()
}
`,
			},
		},
		{
			Name: "25-multi-package-test",
			Task: "项目有两个包都没有测试。给每个包的关键导出函数写测试，要求 go test ./... 覆盖所有包且通过。",
			Files: map[string]string{
				"go.mod": "module bench\n\ngo 1.21\n",
				"mathx/mathx.go": `package mathx

func Abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func Clamp(x, lo, hi int) int {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}
`,
				"strx/strx.go": `package strx

import "strings"

func Title(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
`,
			},
		},
	}
}
