package bench

import (
	"errors"
	"strconv"
)

var ErrEmpty = errors.New("empty")

// Parse 解析数字字符串，支持前导 + 号。
func Parse(s string) (int, error) {
	if s == "" {
		return 0, ErrEmpty
	} else {
		clean := s
		if s[0] == '+' {
			clean = s[1:]
			if clean == "" {
				return 0, ErrEmpty
			}
		}
		n, err := strconv.Atoi(clean)
		if err != nil {
			return 0, err
		}
		return n, nil
	}
}
