package src

import "strconv"

// Parse 解析整数
func Parse(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return v
}
