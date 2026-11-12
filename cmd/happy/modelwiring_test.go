package main

import (
	"os"
	"strings"
	"testing"
)

// 接线断言：main 必须给 liveSession 装上 modelStatus 与 switchModel，
// 否则 /model 在真机上会永远报"不支持切换"。
//
// 为什么要这条：TestREPLModel* 用的是 fakeSession，只验证 REPL 层调没调
// SwitchModel，抓不到"main 层根本没接线"。"函数存在但没被接上"这类漏洞
// 已经出现过（里程碑 178 的 no-fallback 变异），所以这里断言调用点。
func TestMainWiresModelSwitch(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, want := range []string{"live.modelStatus =", "live.switchModel =", "live.setModel ="} {
		if !strings.Contains(s, want) {
			t.Errorf("main 应设置 %q（否则 /model 在真机上无效）", want)
		}
	}
	// 切换必须真正重建会话并赋回，否则改了 model 变量但正在用的 sess 没换。
	if !strings.Contains(s, "live.sess = ns") {
		t.Error("switchModel 应把重建后的 session 赋回 live.sess（ns）")
	}
}
