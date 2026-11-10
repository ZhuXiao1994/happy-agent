package main

import (
	"os"
	"strings"
	"testing"
)

// 接线断言：run() 必须通过 resolveDataDir 决定数据目录，而不能直接
// 调 ensureDataDir(happyHome()) —— 后者在不可写时会让程序起不来。
//
// 为什么要这条测试：TestResolveDataDir* 只验证了 resolveDataDir 函数本身，
// 变异测试显示把 run() 里的 resolveDataDir 改回 ensureDataDir(happyHome())
// 时测试仍是绿的（函数还在，只是没被调用）。这是"测了函数、没测接线"的
// 典型漏洞。这里直接断言源码里的调用点，堵住这个盲区。
func TestRunWiresResolveDataDir(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if !strings.Contains(s, "resolveDataDir(root)") {
		t.Error("run() 应调用 resolveDataDir(root) 来决定数据目录（支持不可写时回退）")
	}
	// 反例：不允许出现裸的 ensureDataDir(happyHome())，那是不回退的旧写法。
	if strings.Contains(s, "ensureDataDir(happyHome())") {
		t.Error("run() 不应直接调用 ensureDataDir(happyHome())，否则数据目录不可写时程序无法启动")
	}
}
