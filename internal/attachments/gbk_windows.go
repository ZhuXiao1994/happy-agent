//go:build windows

// GBK 解码的 Windows 实现：用系统 API MultiByteToWideChar（零外部依赖，符合项目红线）。
//
// 为什么不能用第三方库：项目"零外部依赖"（go.mod 只有模块声明）是硬约束。
// Windows 自带的 936（GBK/GB2312）与 54936（GB18030）代码页即可覆盖简体中文，
// 通过 syscall 调 kernel32 即可，不需要任何 cgo 或第三方包。
package attachments

import (
	"syscall"
	"unsafe"
)

const (
	codePageGBK     = 936
	codePageGB18030 = 54936
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procMultiByteToWide = kernel32.NewProc("MultiByteToWideChar")
)

// decodeGBK 尝试把非 UTF-8 字节按 GBK/GB18030 解码。
//
// 返回 ok=false 表示解码失败（调用方应报错，绝不返回乱码）。
// 含 Unicode 私用区字符视为"宽松误映射"的乱码信号，判失败（与 internal/tools 同策略）。
func decodeGBK(b []byte) (string, bool) {
	if len(b) == 0 {
		return "", true
	}
	for _, cp := range []uint32{codePageGBK, codePageGB18030} {
		if s, ok := multiByteToUTF8(b, cp); ok {
			if hasPrivateUse(s) {
				continue
			}
			return s, true
		}
	}
	return "", false
}

// hasPrivateUse 报告字符串是否含 Unicode 私用区（U+E000–U+F8FF），常见乱码信号。
func hasPrivateUse(s string) bool {
	for _, r := range s {
		if r >= 0xE000 && r <= 0xF8FF {
			return true
		}
	}
	return false
}

// multiByteToUTF8 用 MultiByteToWideChar 把 src 从代码页 cp 转为 UTF-8。
func multiByteToUTF8(src []byte, cp uint32) (string, bool) {
	if len(src) == 0 {
		return "", true
	}
	// flags=0：严格转换，遇非法字节返回 0（失败）。
	n, _, _ := procMultiByteToWide.Call(
		uintptr(cp), 0,
		uintptr(unsafe.Pointer(&src[0])), uintptr(len(src)),
		0, 0,
	)
	if n == 0 {
		return "", false
	}
	wbuf := make([]uint16, n)
	r, _, _ := procMultiByteToWide.Call(
		uintptr(cp), 0,
		uintptr(unsafe.Pointer(&src[0])), uintptr(len(src)),
		uintptr(unsafe.Pointer(&wbuf[0])), uintptr(n),
	)
	if r == 0 {
		return "", false
	}
	return utf16ToString(wbuf), true
}

// utf16ToString 把 UTF-16 码元转 UTF-8，正确处理代理对。
func utf16ToString(u []uint16) string {
	sz := len(u)
	for sz > 0 && u[sz-1] == 0 {
		sz--
	}
	if sz == 0 {
		return ""
	}
	runes := make([]rune, 0, sz)
	for i := 0; i < sz; i++ {
		c := u[i]
		if c < 0xD800 || c > 0xDFFF {
			runes = append(runes, rune(c))
			continue
		}
		if c >= 0xD800 && c <= 0xDBFF && i+1 < sz {
			lo := u[i+1]
			if lo >= 0xDC00 && lo <= 0xDFFF {
				runes = append(runes, rune(c-0xD800)<<10+rune(lo-0xDC00)+0x10000)
				i++
				continue
			}
		}
		runes = append(runes, 0xFFFD)
	}
	return string(runes)
}
