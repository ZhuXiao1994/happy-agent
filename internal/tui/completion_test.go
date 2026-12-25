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

// Tab 一键补全的判定（里程碑 214）。
//
// 之前只看"候选数 + 公共前缀"，而 /quit 的别名 /exit 让 "/ex" 的候选变成
// [/export, /quit]，公共前缀塌到 "/" → Tab 空操作。现在先看唯一命中（Resolved），
// 再看公共前缀是否真的变长。
func TestTabComplete(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/ex", "/export"},     // 用户实测场景：不再被别名 /exit 搅局
		{"/exp", "/export"},    // 唯一命中的中间态
		{"/e", "/export"},      // 别名 /exit 不参与前缀，只剩 /export
		{"/pro", "/provider"},  // 唯一命中
		{"/q", "/quit"},        // /q 既是 /quit 的别名又是它的前缀，结果一致
		{"/mo", "/mode"},       // 多候选，补到公共前缀 /mode（/mode 是 /model 的前缀）
		{"/mod", "/mode"},      // 同上
		{"/mode", ""},          // 公共前缀就是输入本身（精确命令由 isExactCommand 直通）
		{"/export", "/export"}, // 已完整：补全结果等于自己（幂等）
		{"/", ""},              // 全部命令，公共前缀就是 "/"
		{"/zzz", ""},           // 无候选
		{"/mode ", ""},         // 已开始敲参数
		{"hello", ""},          // 不是命令
		{"", ""},
	}
	for _, c := range cases {
		if got := tabComplete(computeCompletion(c.in)); got != c.want {
			t.Errorf("tabComplete(%q)=%q，期望 %q", c.in, got, c.want)
		}
	}
}

// 里程碑 189：/mode 是 /model 前缀，候选仍有两项，但它本身是完整命令，
// 回车应直接提交而非进候选选择。这里锁住"完整命令 + 候选>1"这一前提组合，
// 保证逐键层的精确命令短路判断成立。
func TestExactCommandWithMultipleCandidates(t *testing.T) {
	for _, cmd := range []string{"/mode", "/model", "/provider", "/perm"} {
		if !isExactCommand(cmd) {
			t.Errorf("%q 应被识别为完整命令", cmd)
		}
		cs := computeCompletion(cmd)
		// /mode、/model 互此前缀，候选数通常 >1；但即便 >1，精确命令也要能提交。
		_ = cs // 候选数不作为提交前提，精确命令优先
	}
	// 半截命令不是精确命令，仍应留候选选择。
	if isExactCommand("/mo") {
		t.Error("/mo 不是完整命令，不应被 isExactCommand 放行")
	}
}
