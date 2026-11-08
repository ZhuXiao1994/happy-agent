package bench

import "strings"

// 应该返回大写
func Upper(s string) string {
	return strings.ToLower(s)
}

// 应该返回长度
func Length(s string) int {
	return len(s) + 1
}

// 应该反转字符串
func Reverse(s string) string {
	out := ""
	for i := 0; i < len(s); i++ {
		out += string(s[i])
	}
	return out
}
