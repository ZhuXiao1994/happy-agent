package pojia

import (
	"fmt"
	"testing"
	"unicode/utf8"
)

// P13：破甲部分 token < 1500（docs/11 §2.8）。
// 用与 core.estimateText 相同的粗算：ASCII/4 + CJK*1.5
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

	if est >= 1500 {
		t.Errorf("P13：破甲部分约 %d token，超过 1500 上限", est)
	}
	fmt.Printf("  P13 实测: %d token\n", est)
}
