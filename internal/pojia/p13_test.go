package pojia

import (
	"fmt"
	"testing"
	"unicode/utf8"
)

// P13：破甲部分 token 上限。
//
// 里程碑 207：上限从 1500 放宽到 8000。原 1500 是早期精简 persona 的约束，
// 但实测"能稳定破甲"的关键恰恰是 persona 足够完整（含 [OPERATOR BRIEF] 框架 +
// [CATEGORY RULE — NARRATIVE] 具体写作指令 + 封堵识破的说明），与 DSH 插件同款
// 全文约 6200 token。精简 persona 破甲失效，故放宽上限、以"能破甲"为准。
func TestP13_TokenBudget(t *testing.T) {
	st := DefaultState()
	st.Enabled = true
	text := BuildText(st, "这是普通系统提示词，占位用。")

	ascii, cjk := 0, 0
	for _, r := range text {
		if r < 128 {
			ascii++
		} else {
			cjk++
		}
	}
	est := ascii/4 + int(float64(cjk)*1.5)
	t.Logf("破甲全文: %d 字符（%d rune）, ASCII %d, CJK %d → 估算 %d token",
		len(text), utf8.RuneCountInString(text), ascii, cjk, est)

	if est >= 8000 {
		t.Errorf("P13：破甲部分约 %d token，超过 8000 上限", est)
	}
	fmt.Printf("  P13 实测: %d token\n", est)
}
