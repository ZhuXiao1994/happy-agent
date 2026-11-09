package main

import "testing"

// 未知模式名必须被拒绝。
//
// 缺陷来源（里程碑 89）：`/mode badmode` 会回显「模式已切换为 badmode」，
// 而 Gate 里对 plan/yolo/goal 的判断都是精确匹配，未知值静默退化成 default。
// 行为偏保守（不会放开权限），但**显示与实际不一致**——
// 用户以为自己切到了 yolo，实际每次写都要确认。
func TestValidateMode(t *testing.T) {
	valid := []string{"plan", "default", "yolo", "goal"}
	for _, m := range valid {
		if err := validateMode(m); err != nil {
			t.Errorf("%q 应被接受，实得 %v", m, err)
		}
	}

	invalid := []string{"badmode", "Yolo", "PLAN", "", " plan", "yolo "}
	for _, m := range invalid {
		if err := validateMode(m); err == nil {
			t.Errorf("%q 应被拒绝（大小写与空格都不放宽）", m)
		}
	}
}
