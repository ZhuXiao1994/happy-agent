//go:build !windows

package tools

// decodeANSI 在非 Windows 平台没有 GBK 概念，直接报告失败，让调用方回退。
// （Unix 工具输出基本都是 UTF-8；这个桩只是为了满足编译。）
func decodeANSI(b []byte) (string, bool) {
	return "", false
}
