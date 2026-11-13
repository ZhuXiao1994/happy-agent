package i18n

import "testing"

// 默认中文；切英文后取到英文。
func TestToggleLang(t *testing.T) {
	SetLang("zh")
	if got := T("status.thinking"); got != "思考深度" {
		t.Errorf("中文下应为「思考深度」，实得 %q", got)
	}
	SetLang("en")
	if got := T("status.thinking"); got != "thinking" {
		t.Errorf("英文下应为 thinking，实得 %q", got)
	}
	SetLang("zh") // 复位，避免影响其它测试
}

// 未知语言回退中文。
func TestUnknownLangFallsBackZH(t *testing.T) {
	SetLang("fr")
	if Current() != ZH {
		t.Errorf("未知语言应回退中文，实得 %v", Current())
	}
	SetLang("zh")
}

// 未登记的 key 原样返回。
func TestUnknownKeyReturnsAsIs(t *testing.T) {
	SetLang("zh")
	if got := T("no.such.key"); got != "no.such.key" {
		t.Errorf("未知 key 应原样返回，实得 %q", got)
	}
}
