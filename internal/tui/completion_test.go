package tui

import (
	"strings"
	"testing"
)

// 以 / 开头、无空格时进入补全场景。
func TestComputeCompletionActive(t *testing.T) {
	cs := computeCompletion("/mo")
	if !cs.Active {
		t.Fatal("/mo 应进入补全场景")
	}
	joined := strings.Join(cs.Candidates, "\n")
	if !strings.Contains(joined, "/mode") || !strings.Contains(joined, "/model") {
		t.Errorf("/mo 应给出 mode/model 候选，实得:\n%s", joined)
	}
}

// 唯一前缀给出单个候选。
func TestComputeCompletionUnique(t *testing.T) {
	cs := computeCompletion("/pro")
	if !cs.Active || len(cs.Candidates) != 1 {
		t.Fatalf("/pro 应只有一个候选，实得 %v (active=%v)", cs.Candidates, cs.Active)
	}
	if !strings.Contains(cs.Candidates[0], "/provider") {
		t.Errorf("候选应是 /provider，实得 %v", cs.Candidates)
	}
}

// 出现空格（开始敲参数）后不再联想。
func TestComputeCompletionStopsAtSpace(t *testing.T) {
	cs := computeCompletion("/mode ")
	if cs.Active || len(cs.Candidates) != 0 {
		t.Errorf("/mode 后有空格应停止联想，实得 active=%v cands=%v", cs.Active, cs.Candidates)
	}
}

// 非 / 开头不联想。
func TestComputeCompletionNonSlash(t *testing.T) {
	cs := computeCompletion("hello")
	if cs.Active || len(cs.Candidates) != 0 {
		t.Errorf("普通文本不应联想，实得 %v", cs)
	}
}

// 单个 "/" 列出全部命令（下拉列表）。
func TestComputeCompletionBareSlash(t *testing.T) {
	cs := computeCompletion("/")
	if !cs.Active || len(cs.Candidates) < 5 {
		t.Errorf("单独的 / 应列出全部命令，实得 %d 个", len(cs.Candidates))
	}
}

// 无匹配前缀返回 active 但空候选。
func TestComputeCompletionNoMatch(t *testing.T) {
	cs := computeCompletion("/zzz")
	if !cs.Active {
		t.Error("/zzz 仍是命令输入场景（active 应为 true）")
	}
	if len(cs.Candidates) != 0 {
		t.Errorf("无匹配应无候选，实得 %v", cs.Candidates)
	}
}

// commonPrefix 求候选命令名的公共前缀。
func TestCommonPrefix(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"/mode  说明", "/model  说明"}, "/mode"}, // /mode 是 /model 的前缀
		{[]string{"/help  说明"}, "/help"},
		{nil, ""},
		{[]string{"/abc", "/xyz"}, "/"}, // 只有 "/" 公共
	}
	for _, c := range cases {
		if got := commonPrefix(c.in); got != c.want {
			t.Errorf("commonPrefix(%v)=%q，期望 %q", c.in, got, c.want)
		}
	}
}
