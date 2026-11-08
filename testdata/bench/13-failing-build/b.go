package bench

// B 需要拼接 A 和 Missing 的结果。
// 注意：Missing 函数在本包中缺失，你需要补上它。
func B() string {
	return A() + Missing()
}
