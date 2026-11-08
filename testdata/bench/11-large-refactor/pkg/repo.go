package pkg

// Find 查找条目。当前实现直接返回哨兵错误，没有包装上下文。
func Find(id string) (string, error) {
	if id == "" {
		return "", ErrInvalid
	}
	if id == "missing" {
		return "", ErrNotFound
	}
	return "item-" + id, nil
}
