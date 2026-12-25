package tui

import (
	"context"
	"strings"
	"testing"
)

// 里程碑 222：重选当前模型不是失败——会重新探测上下文窗口，并如实提示。
func TestREPLModelSameModelRefreshes(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		modelProv: "openkodo", modelName: "m"}
	r, out := newTestREPL(fs, "/model m\n/quit\n")
	r.Loop(context.Background())

	got := stripANSI(out.String())
	if !strings.Contains(got, "模型已是 m") {
		t.Errorf("同模型重选应提示已重新探测，实际:\n%s", got)
	}
	if strings.Contains(got, "切换模型失败") {
		t.Errorf("同模型重选不应报错，实际:\n%s", got)
	}
	setCalled := false
	for _, c := range fs.commands {
		if c == "SetModel:m" {
			setCalled = true
		}
	}
	if !setCalled {
		t.Errorf("同模型重选也应调用 SetModel（后台会重新探针），实际命令: %v", fs.commands)
	}
}

// 里程碑 222：新增 provider 选完模型后也要探针并保存 ContextSize
// （以前只有“编辑 provider”会探，新增漏了）。
func TestREPLProviderAddProbesContextSize(t *testing.T) {
	fs := &fakeSession{mode: "default", boundary: "workspace",
		fetchModelsResult: []string{"m1"},
		modelCaps:         map[string]int{"m1": 1048000}}
	// 顺序：name → base_url → key → 输入编号 1 选 m1
	r, _ := newTestREPL(fs, "/provider add p\nhttps://x/v1\nsk-k\n1\n/quit\n")
	r.Loop(context.Background())

	if len(fs.providerList) == 0 {
		t.Fatal("应新增一个 provider")
	}
	last := fs.providerList[len(fs.providerList)-1]
	if last.Name != "p" {
		t.Fatalf("应新增 provider p，实得 %q", last.Name)
	}
	if last.ContextSize != 1048000 {
		t.Errorf("新增 provider 应探针并保存上下文窗口 1048000，实得 %d", last.ContextSize)
	}
}
