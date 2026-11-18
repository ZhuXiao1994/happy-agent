package main

import (
	"os"
	"strings"
	"testing"
)

// 接线断言：run() 必须通过 resolveDataDir 决定数据目录，而不能直接
// 调 ensureDataDir(happyHome())（那绕过了统一入口）。
//
// 为什么要这条测试：TestResolveDataDir* 只验证了 resolveDataDir 函数本身，
// 变异测试显示把 run() 里的 resolveDataDir 改回 ensureDataDir(happyHome())
// 时测试仍是绿的（函数还在，只是没被调用）。这是"测了函数、没测接线"的
// 典型漏洞。这里直接断言源码里的调用点，堵住这个盲区。
//
// 2026-11-18：resolveDataDir 语义已改为"固定 ~/.happy、不可写即报错"，
// 但"run() 必须走统一入口、不得裸调 ensureDataDir(happyHome())"这条接线约束不变。
func TestRunWiresResolveDataDir(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if !strings.Contains(s, "resolveDataDir(root)") {
		t.Error("run() 应调用 resolveDataDir(root) 来决定数据目录")
	}
	// 反例：不允许出现裸的 ensureDataDir(happyHome())，那是绕过统一入口的旧写法。
	if strings.Contains(s, "ensureDataDir(happyHome())") {
		t.Error("run() 不应直接调用 ensureDataDir(happyHome())，应走 resolveDataDir")
	}
}
