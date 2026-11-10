package prompt

import (
	"strings"
	"testing"
)

// 回答语言必须跟随用户。
//
// docs/00-vision.md 第 21 行写的是「界面语言：中文界面 + 英文命令名」，
// 但里程碑 132 实测发现系统提示词里**没有任何语言约束**——
// 同一个中文任务，模型开场说了句 "I'll create the file now."，
// 后面又切回中文。加约束后该现象消失。
func TestIdentityHasLanguageRule(t *testing.T) {
	out := Build(Env{CWD: t.TempDir(), OS: "windows", Arch: "amd64", Shell: "pwsh"})
	for _, want := range []string{"回答语言", "跟随用户的语言"} {
		if !strings.Contains(out, want) {
			t.Errorf("system prompt 应包含语言约束 %q", want)
		}
	}
	// 代码/命令不应被要求翻译
	if !strings.Contains(out, "标识符保持原样") {
		t.Error("应说明代码与标识符不翻译")
	}
}
