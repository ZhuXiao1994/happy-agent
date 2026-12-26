//go:build windows

package main

import (
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const tokenIntegrityLevelClass = 25

type tokenMandatoryLabel struct {
	Label syscall.SIDAndAttributes
}

// detectProcessIntegrity 通过只读进程令牌查询 Windows Mandatory Integrity Level（0 磁盘写入）。
// 通过 SID 字符串（如 S-1-16-4096）解析 RID，避免 unsafe.Pointer(uintptr) 误用。
// 若 RID < 0x2000（Untrusted / Low），返回 lowIntegrity=true。
func detectProcessIntegrity() (lowIntegrity bool, label string) {
	tok, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false, ""
	}
	defer func() { _ = tok.Close() }()

	var needed uint32
	_ = syscall.GetTokenInformation(tok, tokenIntegrityLevelClass, nil, 0, &needed)
	if needed == 0 {
		return false, ""
	}
	buf := make([]byte, needed)
	if err := syscall.GetTokenInformation(tok, tokenIntegrityLevelClass, &buf[0], needed, &needed); err != nil {
		return false, ""
	}
	tml := (*tokenMandatoryLabel)(unsafe.Pointer(&buf[0]))
	if tml.Label.Sid == nil {
		return false, ""
	}
	sidStr, err := tml.Label.Sid.String()
	if err != nil {
		return false, ""
	}
	idx := strings.LastIndexByte(sidStr, '-')
	if idx < 0 || idx+1 >= len(sidStr) {
		return false, ""
	}
	rid, err := strconv.ParseUint(sidStr[idx+1:], 10, 32)
	if err != nil {
		return false, ""
	}
	switch {
	case rid < 0x1000:
		return true, "Untrusted"
	case rid < 0x2000:
		return true, "Low"
	case rid < 0x3000:
		return false, "Medium"
	case rid < 0x4000:
		return false, "High"
	default:
		return false, "System"
	}
}
