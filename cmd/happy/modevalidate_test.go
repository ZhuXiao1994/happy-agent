package main

import (
	"testing"

	"happy-agent/internal/perm"
)

// 未知模式名必须被拒绝。
//
// 缺陷来源（里程碑 89）：`/mode badmode` 会回显「模式已切换为 badmode」，
// 而 Gate 里对 plan/yolo/goal 的判断都是精确匹配，未知值静默退化成 default。
// 行为偏保守（不会放开权限），但**显示与实际不一致**——
// 用户以为自己切到了 yolo，实际每次写都要确认。
func TestValidateMode(t *testing.T) {
	valid := []string{"plan", "build", "loop", "default", "yolo", "goal"}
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

// 边界值必须校验。
//
// 缺陷（里程碑 101）：Guard 只判断 `Boundary == BoundaryWorkspace`，
// 其余一律当 global。于是 `--boundary bogus` 会**静默放宽权限**——
// 拼错一个字母就从"只能动工作区"变成"全盘可读、越界写转 Ask"。
// 与 --mode 的严格校验不对称（mode 拼错报错，boundary 拼错放开）。
func TestBoundaryValidation(t *testing.T) {
	valid := []string{string(perm.BoundaryWorkspace), string(perm.BoundaryGlobal)}
	for _, b := range valid {
		if !validBoundary(b) {
			t.Errorf("%q 应被接受", b)
		}
	}
	// 这些都必须拒绝——尤其是近似拼写，它们最容易被写成"等价于 global"
	invalid := []string{"bogus", "", "Workspace", "WORKSPACE", " globl", "workspace ", "all", "*"}
	for _, b := range invalid {
		if validBoundary(b) {
			t.Errorf("%q 应被拒绝（拼错会导致权限静默放宽）", b)
		}
	}
}
