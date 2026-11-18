//go:build !windows

// 非 Windows 平台：不做 GBK 解码（Unix 上文本基本是 UTF-8，GBK 场景罕见）。
// 返回 ok=false，调用方据此报"无法解码，请另存为 UTF-8"——绝不返回乱码。
package attachments

// decodeGBK 在非 Windows 平台恒失败。
func decodeGBK(b []byte) (string, bool) { return "", false }

// hasPrivateUse 在非 Windows 平台不使用，但这个符号被 attachments.go 之外的同构建文件
// 不需要；保留空引用会触发未使用告警，故这里不提供，放在 windows 文件里即可。
