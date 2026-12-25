//go:build windows

package tui

import (
	"context"
	"strings"
	"testing"
)

// 逐键复现用户报的场景：输入 "/ex" 再按 Tab。
//
// 里程碑 214：旧逻辑里 /quit 的别名 /exit 也参与前缀联想，"/ex" 的候选变成
// [/export, /quit]，公共前缀塌到 "/"，Tab 完全没反应。这里断言逐键链路真的
// 把输入补成了 /export——纯函数单测只能证明 tabComplete 算对了，证明不了
// 逐键路径里"接上了"。
func TestLineAltTabCompletesExport(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 80)
	s.status = "BAR"
	r := &REPL{scr: s}

	keys := []keyEvent{
		{down: true, char: '/'},
		{down: true, char: 'e'},
		{down: true, char: 'x'},
		{down: true, vk: vkTab},
		{down: true, vk: vkReturn},
	}
	i := 0
	afterTab := ""
	next := func() (keyEvent, bool) {
		if i >= len(keys) {
			return keyEvent{}, false
		}
		// 处理 Enter 之前记下"Tab 之后屏幕上的输入行"。
		if keys[i].vk == vkReturn {
			afterTab = string(s.input)
		}
		k := keys[i]
		i++
		return k, true
	}

	got, ok := r.lineAltLoop(context.Background(), next)
	if !ok || got != "/export" {
		t.Fatalf("lineAltLoop = (%q,%v)，期望 (\"/export\",true)", got, ok)
	}
	if afterTab != "/export" {
		t.Errorf("Tab 后屏幕上的输入行应为 /export，实得 %q", afterTab)
	}
	if s.showCands {
		t.Error("提交后候选区应关闭")
	}
	if last := fs.last(); strings.Contains(last, "/quit") {
		t.Errorf("最后一帧不应出现 /quit（别名不该被联想出来），实际:\n%s", last)
	}
}

// Tab 在多候选时补到"最长公共前缀"：/mod → /mode（/mode、/model 的公共前缀）。
func TestLineAltTabLongestCommonPrefix(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 80)
	s.status = "BAR"
	r := &REPL{scr: s}

	keys := []keyEvent{
		{down: true, char: '/'},
		{down: true, char: 'm'},
		{down: true, char: 'o'},
		{down: true, char: 'd'},
		{down: true, vk: vkTab},
		{down: true, vk: vkReturn},
	}
	i := 0
	afterTab := ""
	next := func() (keyEvent, bool) {
		if i >= len(keys) {
			return keyEvent{}, false
		}
		if keys[i].vk == vkReturn {
			afterTab = string(s.input)
		}
		k := keys[i]
		i++
		return k, true
	}

	got, ok := r.lineAltLoop(context.Background(), next)
	if !ok || got != "/mode" {
		t.Fatalf("lineAltLoop = (%q,%v)，期望 (\"/mode\",true)", got, ok)
	}
	if afterTab != "/mode" {
		t.Errorf("Tab 后输入行应补到 /mode，实得 %q", afterTab)
	}
}

// 公共前缀等于输入本身时（单独一个 "/"）Tab 不该乱补：输入保持不变，
// 候选继续列出供 ↑↓ 选。
func TestLineAltTabKeepsInputWhenNothingToExtend(t *testing.T) {
	fs := &frameSink{}
	s := newScreen(fs, 20, 80)
	s.status = "BAR"
	r := &REPL{scr: s}

	keys := []keyEvent{
		{down: true, char: '/'},
		{down: true, vk: vkTab},
	}
	// 第 2 个按键（Tab）处理完后再看屏幕状态。
	i := 0
	var afterTab string
	var cands []string
	next := func() (keyEvent, bool) {
		if i == len(keys) {
			afterTab = string(s.input)
			cands = append([]string(nil), s.candidates...)
			return keyEvent{}, false
		}
		k := keys[i]
		i++
		return k, true
	}

	if _, ok := r.lineAltLoop(context.Background(), next); ok {
		t.Fatal("按键耗尽应返回 ok=false")
	}
	if afterTab != "/" {
		t.Errorf("Tab 对无可延伸的输入不应改动，实得 %q", afterTab)
	}
	if len(cands) < 5 {
		t.Errorf("单独的 / 应列出全部命令，实得 %d 个: %v", len(cands), cands)
	}
}
