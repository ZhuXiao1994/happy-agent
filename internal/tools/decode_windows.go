//go:build windows

package tools

import (
	"syscall"
	"unicode/utf8"
	"unsafe"
)

// 中文 Windows 的 ANSI 代码页。GBK/GB2312(936) 与 GB18030(54936) 都覆盖
// 简体中文；优先用 936（老工具如 type/findstr 输出的就是它），失败再退 54936。
const (
	codePageGBK     = 936
	codePageGB18030 = 54936
)

var (
	kernel32DLL               = syscall.NewLazyDLL("kernel32.dll")
	procMultiByteToWideChar   = kernel32DLL.NewProc("MultiByteToWideChar")
)

// decodeANSI 把一段非 UTF-8 的字节（Windows 上通常是 GBK/ANSI）解码成 UTF-8。
//
// 里程碑：Bash 工具在中文 Windows 上跑老工具（cmd /c type、findstr、
// 某些 CLI）时，stdout 是 GBK 而非 UTF-8。此前 normalizeOutput 只能打一段
// “这不是 UTF-8”的警告，让模型别当真——但内容实际就废了。
//
// 现在改用 Windows 自带的 MultiByteToWideChar（codepage 936）做真实转码，
// 不引入任何外部依赖（stdlib syscall 即可），符合项目“零依赖”红线。
//
// 解码策略：
//   - 已经是合法 UTF-8 → 原样返回（调用方本就不该传进来，防御性处理）
//   - GBK 解码成功 → 返回 UTF-8 文本
//   - GBK/GB18030 都失败 → 返回 ok=false，调用方回退到旧警告
func decodeANSI(b []byte) (string, bool) {
	if len(b) == 0 {
		return "", true
	}
	if utf8.Valid(b) {
		return string(b), true
	}
	for _, cp := range []uint32{codePageGBK, codePageGB18030} {
		if s, ok := multiByteToUTF8(b, cp); ok {
			// GBK 对某些高位字节组合会“宽松地”映射到 Unicode 私用区
			// (U+E000–U+F8FF)。这类结果几乎必然是真乱码而非正常中文，
			// 视为解码失败，让调用方回退到警告，避免把垃圾当内容交给模型。
			if hasPrivateUse(s) {
				continue
			}
			return s, true
		}
	}
	return "", false
}

// hasPrivateUse 报告字符串里是否含 Unicode 私用区字符（常见的乱码信号）。
func hasPrivateUse(s string) bool {
	for _, r := range s {
		if r >= 0xE000 && r <= 0xF8FF {
			return true
		}
	}
	return false
}

// multiByteToUTF8 调 MultiByteToWideChar(cp→UTF-16) 再转 UTF-8。
func multiByteToUTF8(src []byte, cp uint32) (string, bool) {
	if len(src) == 0 {
		return "", true
	}
	// 第一次调用：问需要多少个 UTF-16 码元（传 nil 目标即为查询长度）。
	// flags=0 表示严格转换，遇到非法字节返回 0（失败）。
	n, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp),
		0,
		uintptr(unsafe.Pointer(&src[0])),
		uintptr(len(src)),
		0,
		0,
	)
	if n == 0 {
		return "", false
	}
	wbuf := make([]uint16, n)
	r, _, _ := procMultiByteToWideChar.Call(
		uintptr(cp),
		0,
		uintptr(unsafe.Pointer(&src[0])),
		uintptr(len(src)),
		uintptr(unsafe.Pointer(&wbuf[0])),
		uintptr(n),
	)
	if r == 0 {
		return "", false
	}
	// UTF-16 → UTF-8（标准库，正确处理代理对）。
	return utf16SliceToString(wbuf), true
}

// utf16SliceToString 把 UTF-16 码元切片转为 UTF-8 字符串。
func utf16SliceToString(u []uint16) string {
	// 找到实际长度（MultiByteToWideChar 不含结尾 0，但我们保险起见截断尾部 0）
	sz := len(u)
	for sz > 0 && u[sz-1] == 0 {
		sz--
	}
	if sz == 0 {
		return ""
	}
	r := make([]rune, 0, sz)
	for i := 0; i < sz; i++ {
		c := u[i]
		if c < 0xD800 || c > 0xDFFF {
			r = append(r, rune(c))
			continue
		}
		// 代理对
		if c >= 0xD800 && c <= 0xDBFF && i+1 < sz {
			lo := u[i+1]
			if lo >= 0xDC00 && lo <= 0xDFFF {
				r = append(r, rune(c-0xD800)<<10+rune(lo-0xDC00)+0x10000)
				i++
				continue
			}
		}
		// 孤立代理，替换为 U+FFFD
		r = append(r, 0xFFFD)
	}
	return string(r)
}
