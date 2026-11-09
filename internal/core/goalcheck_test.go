package core

import (
	"strings"
	"testing"
)

func TestGoalCheckFilterChunked(t *testing.T) {
	full := "回答内容\n<goal_check>\nstatus: met\nevidence: 跑了测试\n</goal_check>\n尾巴"
	want := "回答内容\n\n尾巴"

	// 逐字符喂入，模拟最坏的分块情况
	var f goalCheckFilter
	var got strings.Builder
	for _, r := range full {
		got.WriteString(f.filter(string(r)))
	}
	got.WriteString(f.flush())

	if got.String() != want {
		t.Fatalf("逐字符过滤结果错误\n得到: %q\n期望: %q", got.String(), want)
	}

	// 一次性喂入
	var f2 goalCheckFilter
	got2 := f2.filter(full) + f2.flush()
	if got2 != want {
		t.Fatalf("整体过滤结果错误\n得到: %q\n期望: %q", got2, want)
	}
}

func TestGoalCheckFilterNoTag(t *testing.T) {
	var f goalCheckFilter
	var got strings.Builder
	for _, chunk := range []string{"这是", "普通", "回答"} {
		got.WriteString(f.filter(chunk))
	}
	got.WriteString(f.flush())
	if got.String() != "这是普通回答" {
		t.Fatalf("无标签时应原样输出，实得 %q", got.String())
	}
}

// 块未闭合时（模型输出被截断），块内内容也不应展示。
func TestGoalCheckFilterUnclosed(t *testing.T) {
	var f goalCheckFilter
	got := f.filter("前面<goal_check>\nstatus: met")
	got += f.flush()
	if strings.Contains(got, "status") {
		t.Fatalf("未闭合的 goal_check 内容不应展示，实得 %q", got)
	}
	if !strings.Contains(got, "前面") {
		t.Fatalf("标签前的内容应保留，实得 %q", got)
	}
}
