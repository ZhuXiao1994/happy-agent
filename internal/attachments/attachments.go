// Package attachments 实现"外部文件上传"的落盘、类型判定与文本抽取
// （对应 docs/TODO-NEW.md 的 T8 · 外部文件上传 · 文本类最小可用版本）。
//
// 设计原则（与 Codex / OpenCode 对齐，详见 docs/design/18-attachments.md）：
//   - 类型判定按**文件头 magic bytes**，不信扩展名（改扩展名骗不过去）；
//   - 只把"文本类"文件读成文本注入对话；图片/PDF/docx 等转给专业能力（T7/解析层），
//     本包遇到不支持的类型返回明确的"不支持"分类，由调用方降级提示，而不是报错崩溃；
//   - 落盘只存引用（路径 + 原名 + 大小 + sha256），不把二进制塞进会话 JSONL；
//   - 单文件有大小上限，避免把巨文件读进内存。
//
// 本包是纯逻辑（除落盘 Copy 外无副作用、不碰 TUI、不碰 perm），便于单测。
package attachments

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Kind 是附件的类型分类（决定如何注入对话）。
type Kind string

const (
	// KindText 文本类：可直接读成文本注入（UTF-8/GBK/BOM 等）。
	KindText Kind = "text"
	// KindImage 图片类：需要多模态支持（依赖 T7），min 版本本包只识别、不注入。
	KindImage Kind = "image"
	// KindPDF PDF 文档：需要文档解析（依赖解析层）。
	KindPDF Kind = "pdf"
	// KindOffice Office 文档（docx/xlsx/pptx）：需要文档解析（依赖解析层）。
	KindOffice Kind = "office"
	// KindUnsupported 明确不支持（音视频、压缩包、可执行文件等）。
	KindUnsupported Kind = "unsupported"
)

// MaxBytes 是单个附件的默认大小上限（解码后字节数）。
//
// 与 OpenCode 的 "单附件 20 MiB" 对齐（docs/design/18-attachments.md §5）。
// 超过则拒绝，并给出"如何缩小"的下一步提示——绝不把巨文件整个读进内存。
const MaxBytes int64 = 20 * 1024 * 1024

// Info 是一个已识别附件的元信息（不含内容本身）。
type Info struct {
	// SourcePath 用户给出的原始路径（可能相对、可能是工作区外）。
	SourcePath string
	// AbsPath 解析后的绝对路径（用于读取与展示）。
	AbsPath string
	// Name 原始文件名（basename）。
	Name string
	// Kind 类型分类。
	Kind Kind
	// Size 文件字节数。
	Size int64
	// SHA256 内容哈希（十六进制），用于落盘去重与溯源。
	SHA256 string
	// StoredPath 落盘后的绝对路径（仅当调用 Store 成功后非空）。
	StoredPath string
}

// Detect 根据文件头 magic bytes 与前缀推断类型。
//
// 判定顺序很关键：先查有明确 magic 的二进制格式（图片/PDF/ZIP 容器），
// 再看是否像文本。这样一张 PNG 不会因为"恰好能当 UTF-8 解析"被误判成文本。
//
// 注意：ZIP 头既可能是 docx/xlsx/pptx，也可能是普通 zip 压缩包——本函数只能
// 判到"是 ZIP 容器"，具体是不是 Office，由 IsOfficeZip 进一步看内部结构（轻量启发）。
func Detect(head []byte, name string) Kind {
	// 1) 有明确 magic 的二进制格式。
	switch {
	case hasPrefix(head, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return KindImage // PNG
	case hasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return KindImage // JPEG
	case hasPrefix(head, []byte("GIF87a")), hasPrefix(head, []byte("GIF89a")):
		return KindImage // GIF
	case hasPrefix(head, []byte("RIFF")) && len(head) >= 12 && string(head[8:12]) == "WEBP":
		return KindImage // WebP
	case hasPrefix(head, []byte("%PDF-")):
		return KindPDF // PDF
	case hasPrefix(head, []byte{'P', 'K', 0x03, 0x04}):
		// ZIP 容器：可能是 docx/xlsx/pptx（Office），也可能是普通 zip。
		if isOfficeByName(name) {
			return KindOffice
		}
		return KindUnsupported // 普通压缩包不解，避免误读二进制
	}

	// 2) 明确不支持的二进制前缀（可执行文件、音视频等）。
	if isKnownBinary(head) {
		return KindUnsupported
	}

	// 3) 文本判定：无 NUL 字节，且能按 UTF-8 或 GBK 解码（见 looksLikeText）。
	if looksLikeText(head) {
		return KindText
	}

	return KindUnsupported
}

// hasPrefix 判断 b 是否以 prefix 开头。
func hasPrefix(b, prefix []byte) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := range prefix {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

// isOfficeByName 按扩展名判断 ZIP 容器是否为 Office 文档。
//
// 这里用扩展名是**辅助判断**（Office 的 ZIP 头与普通 zip 相同，光看 magic 分不出），
// 主类型判定仍然是 magic bytes；即使扩展名撒谎，最坏也是"把普通 zip 当 Office 送去解析"，
// 不会造成安全问题（解析层会自己拒绝）。
func isOfficeByName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx", ".xlsx", ".pptx", ".docm", ".xlsm", ".pptm":
		return true
	}
	return false
}

// isKnownBinary 判断是否是可明确识别的"不支持"二进制（可执行、音视频等）。
//
// 只做轻量识别——目的是把明显的二进制挡在"文本误判"之外，不追求覆盖全部格式。
func isKnownBinary(head []byte) bool {
	switch {
	case hasPrefix(head, []byte{'M', 'Z'}): // Windows PE
		return true
	case hasPrefix(head, []byte{0x7F, 'E', 'L', 'F'}): // ELF
		return true
	case hasPrefix(head, []byte{0xFF, 0xFB}), hasPrefix(head, []byte{0xFF, 0xF3}),
		hasPrefix(head, []byte("ID3")): // MP3
		return true
	case hasPrefix(head, []byte("OggS")): // Ogg（音频/视频）
		return true
	case hasPrefix(head, []byte{0x00, 0x00, 0x00}) && len(head) >= 8 && string(head[4:8]) == "ftyp":
		return true // MP4/MOV 等（ftyp 在偏移 4）
	}
	return false
}

// looksLikeText 判断一段字节是否像文本。
//
// 规则：
//   - 含 NUL 字节 → 二进制（绝大多数文本文件不含 NUL）；
//   - 能被 UTF-8 解码 → 文本；
//   - 否则尝试按 GBK 解码（中文 Windows 常见编码）；
//   - 都不行 → 非文本。
//
// 只检查文件头若干字节（调用方传入 head），对超大文件也足够判断。
func looksLikeText(head []byte) bool {
	if len(head) == 0 {
		return true // 空文件当作文本（空内容，无副作用）
	}
	for _, b := range head {
		if b == 0x00 {
			return false
		}
	}
	if utf8.Valid(head) {
		return true
	}
	// 尾部可能截断在半个多字节字符上，去掉最后几个字节再判，减少误判。
	trimmed := trimPartialRune(head)
	if len(trimmed) > 0 && utf8.Valid(trimmed) {
		return true
	}
	if gbkLooksValid(head) {
		return true
	}
	return false
}

// trimPartialRune 去掉末尾可能被截断的半个 UTF-8 多字节字符（最多回退 3 字节）。
func trimPartialRune(b []byte) []byte {
	for i := 0; i < 3 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

// gbkLooksValid 是一个极轻量的 GBK 合法性启发：双字节字符高字节在 0x81–0xFE，
// 低字节在 0x40–0xFE（排除 0x7F）。命中率高但可能误判，仅作为 UTF-8 失败后的兜底。
func gbkLooksValid(b []byte) bool {
	i := 0
	pairs := 0
	for i < len(b) {
		c := b[i]
		if c < 0x80 {
			i++
			continue
		}
		if i+1 >= len(b) {
			i++
			continue // 末尾残字节，忽略
		}
		lo := b[i+1]
		if c >= 0x81 && c <= 0xFE && lo >= 0x40 && lo <= 0xFE && lo != 0x7F {
			pairs++
			i += 2
			continue
		}
		return false
	}
	return pairs > 0
}

// ReadHead 读出文件的前 n 字节用于类型判定（不读整个文件）。
func ReadHead(absPath string, n int) ([]byte, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	return buf[:got], nil
}

// Inspect 检查一个路径并返回其附件信息（不读全部内容，只读文件头 + 统计大小 + 算哈希）。
//
// 会校验：路径存在、是普通文件、不超过 MaxBytes。返回的错误是给用户看的中文说明。
func Inspect(path string) (*Info, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("无法解析路径 %q: %w", path, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("文件不存在: %s", abs)
		}
		return nil, fmt.Errorf("无法访问 %s: %w", abs, err)
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("%s 是一个目录，/upload 只接受文件（目录可用 Read/Glob 工具浏览）", abs)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是普通文件，无法上传", abs)
	}
	if fi.Size() > MaxBytes {
		return nil, fmt.Errorf("文件过大: %s 有 %s，超过单文件上限 %s（可用系统工具先拆分/压缩再上传）",
			filepath.Base(abs), HumanBytes(fi.Size()), HumanBytes(MaxBytes))
	}

	head, err := ReadHead(abs, 8192)
	if err != nil {
		return nil, fmt.Errorf("读取文件头失败: %w", err)
	}
	kind := Detect(head, abs)

	sum, err := hashFile(abs)
	if err != nil {
		return nil, fmt.Errorf("计算文件哈希失败: %w", err)
	}

	return &Info{
		SourcePath: path,
		AbsPath:    abs,
		Name:       filepath.Base(abs),
		Kind:       kind,
		Size:       fi.Size(),
		SHA256:     sum,
	}, nil
}

// hashFile 计算文件内容的 sha256（十六进制）。
func hashFile(absPath string) (string, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ReadText 读取一个文本类附件的全文并返回字符串。
//
// 调用方应先用 Inspect 确认 Kind==KindText。本函数做编码兼容：
//   - 去 UTF-8 BOM；
//   - 合法 UTF-8 直接返回；
//   - 否则按 GBK 解码（中文 Windows 常见）。
//
// 解码失败返回错误，绝不返回乱码——宁可报错让用户另存为 UTF-8。
func ReadText(absPath string) (string, error) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return "", err
	}
	return DecodeText(data)
}

// ImageMIME 返回图片的 MIME（按 magic bytes，不信扩展名）。
// 仅支持 PNG/JPEG/GIF/WebP（T7 首版范围）——与 OpenCode 的图片白名单一致。
// 不认识的返回空串。
func ImageMIME(head []byte) string {
	switch {
	case hasPrefix(head, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "image/png"
	case hasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case hasPrefix(head, []byte("GIF87a")), hasPrefix(head, []byte("GIF89a")):
		return "image/gif"
	case hasPrefix(head, []byte("RIFF")) && len(head) >= 12 && string(head[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// ReadImage 读取一张图片，返回 MIME 与原始字节，供多模态注入（T7）。
//
// 调用方应先用 Inspect 确认 Kind==KindImage。本函数再次按字节确认 MIME，
// 不在白名单内的（理论上不会走到）返回错误。
// 图片不做缩放/重编码——首版按原图发送，由服务端/模型侧处理尺寸。
func ReadImage(absPath string) (mediaType string, data []byte, err error) {
	head, err := ReadHead(absPath, 16)
	if err != nil {
		return "", nil, err
	}
	mt := ImageMIME(head)
	if mt == "" {
		return "", nil, fmt.Errorf("不是受支持的图片格式（仅 PNG/JPEG/GIF/WebP）")
	}
	data, err = os.ReadFile(absPath)
	if err != nil {
		return "", nil, err
	}
	return mt, data, nil
}

// DecodeText 把一段字节解码成字符串（含 BOM 处理与 GBK 兜底）。独立出来便于单测。
func DecodeText(data []byte) (string, error) {
	// 去 UTF-8 BOM
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
	}
	if utf8.Valid(data) {
		return string(data), nil
	}
	if s, ok := decodeGBK(data); ok {
		return s, nil
	}
	// 解码不了：不返回乱码，明确报错。
	return "", fmt.Errorf("无法按 UTF-8 或 GBK 解码该文本文件（可能使用了其它编码，请另存为 UTF-8 后重试）")
}

// HumanBytes 把字节数格式化为人类可读（如 1.2 MB）。
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
