package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Read 读取文件，返回带行号的内容（docs/03 §4.4）。
type Read struct {
	Root string // 工作区根；空表示不限
}

func (t *Read) Name() string           { return "Read" }
func (t *Read) Parallel() bool         { return true }
func (t *Read) Capability() Capability { return Capability{Kind: KindBuiltin, ReadOnly: true} }
func (t *Read) Describe() string {
	return "Read a file from the filesystem. You MUST read a file before editing it. " +
		"Returns content with line numbers prefixed. By default reads 200 lines; use offset to read further. " +
		"For finding files by name use Glob. For searching content use Grep."
}
func (t *Read) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "path":   {"type": "string", "description": "Path to the file, relative to the working directory."},
    "offset": {"type": "integer", "description": "1-based line number to start reading from. Default 1."},
    "limit":  {"type": "integer", "description": "Maximum lines to read. Default 200, max 2000."}
  },
  "required": ["path"]
}`)
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (t *Read) Exec(ctx context.Context, raw json.RawMessage) Result {
	var a readArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return Result{IsError: true, Content: "Read: 参数解析失败: " + err.Error()}
	}
	if a.Path == "" {
		return Result{IsError: true, Content: "Read: " + missingParam(t.Schema(), "path")}
	}
	limit := a.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}
	offset := a.Offset
	if offset < 1 {
		offset = 1
	}

	abs := t.resolve(a.Path)
	f, err := openText(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{IsError: true, Content: fmt.Sprintf(
				"Error: file not found: %s\n该路径不存在。可用 Glob 按文件名查找，或 Grep 搜索内容。", a.Path)}
		}
		return Result{IsError: true, Content: "无法打开：" + friendlyIOError(a.Path, err)}
	}
	defer f.Close()

	if st, err := f.Stat(); err == nil && st.IsDir() {
		return Result{IsError: true, Content: fmt.Sprintf("Error: %s 是目录，不是文件。用 Glob 列出其中的文件。", a.Path)}
	}

	var b strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo, shown := 0, 0
	for sc.Scan() {
		lineNo++
		if lineNo < offset {
			continue
		}
		if shown >= limit {
			fmt.Fprintf(&b, "\n... [已达 %d 行上限，用 offset=%d 继续读取]", limit, lineNo)
			break
		}
		select {
		case <-ctx.Done():
			return Result{IsError: true, Content: "Read: 已取消"}
		default:
		}
		fmt.Fprintf(&b, "%6d→%s\n", lineNo, sc.Text())
		shown++
	}
	if err := sc.Err(); err != nil {
		// 超长单行（minified JS、压缩 JSON、单行 CSV）会撑爆 scanner 缓冲。
		// 这不是"文件读不了"，而是"按行读的方式不适用"——降级为按字符截断读取，
		// 给出前 N 个字符并明确标注，而不是直接报错。
		if strings.Contains(err.Error(), "token too long") {
			return readByChunk(abs, a.Path, offset)
		}
		return Result{IsError: true, Content: fmt.Sprintf("Error: 读取 %s 时出错: %v", a.Path, err)}
	}
	if shown == 0 {
		return Result{Content: fmt.Sprintf("(文件 %s 从第 %d 行起没有内容)", a.Path, offset)}
	}
	return Result{Content: credentialWarning(a.Path, withSecretWarning(a.Path, capReadContent(b.String(), a.Path, shown)))}
}

// readByteCap 是单次 Read 返回内容的上限。
//
// 为什么需要（里程碑 73）：Read 只限制**行数**（默认 200、最多 2000），
// 但 minified JS、压缩 JSON、单行 CSV 这类文件一行就有几 MB。
// 实测一个 1.2MB 的单行文件被原样返回 120 万字符——
// 一次 Read 就能吃掉大半上下文预算，后续对话全部被压缩。
//
// 512KB 足够覆盖正常代码文件，又不会一次撑爆上下文。
const readByteCap = 512 * 1024

// capReadContent 在超限时截断并说明如何继续读。
func capReadContent(content, path string, shownLines int) string {
	if len(content) <= readByteCap {
		return content
	}
	head := content[:readByteCap]
	// 尽量在行边界处断开，避免切出半个 UTF-8 字符
	if idx := strings.LastIndex(head, "\n"); idx > readByteCap/2 {
		head = head[:idx]
	}
	// 去掉可能被切断的半个 rune
	for len(head) > 0 && !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}
	return head + fmt.Sprintf(
		"\n... [内容过大已截断：共 %d 字节（本次显示前 %d 行中的一部分）。"+
			"这是按字节截断，用 offset 翻页按行读更合适；"+
			"要看整体结构用 Grep/Glob，或对压缩文件先做格式化]",
		len(content), shownLines)
}

// withSecretWarning 在读到敏感文件时加一行提醒（docs/05 §4 S12）。
// 只提醒不拦截：用户可能确实需要读自己的 .env 来排查配置。
func withSecretWarning(path, content string) string {
	base := strings.ToLower(filepath.Base(path))
	secret := false
	switch base {
	case ".env", ".env.local", ".env.production", ".env.development",
		"id_rsa", "id_ed25519", "id_ecdsa", ".npmrc", ".pypirc", "credentials",
		".netrc", ".pgpass", ".git-credentials":
		secret = true
	}
	if !secret {
		switch strings.ToLower(filepath.Ext(base)) {
		case ".pem", ".key", ".pfx", ".p12":
			secret = true
		}
	}
	if !secret {
		return content
	}
	return "[注意] 这可能包含凭据/密钥，内容会进入模型上下文与本地会话记录。" +
		"请确认用途；长期保存建议用环境变量或密钥管理。\n" + content
}

// chunkLimit 是降级读取时单次返回的最大字符数。
const chunkLimit = 64 * 1024

// readByChunk 处理"单行超长"的文件：按字节窗口读取并标注。
// offset 在这里解释为"第几个字符块"（1 起）。
func readByChunk(abs, displayPath string, offset int) Result {
	path := displayPath
	f, err := openText(abs)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("Error: 打开 %s 失败: %v", path, err)}
	}
	defer f.Close()

	// 每个"块"对应 chunkLimit 个字符（按字节近似，会按 UTF-8 边界修正）
	start := int64(0)
	if offset > 1 {
		start = int64(offset-1) * chunkLimit
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("Error: 定位 %s 失败: %v", path, err)}
	}
	buf := make([]byte, chunkLimit)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return Result{IsError: true, Content: "读取失败：" + friendlyIOError(path, err)}
	}
	if n <= 0 {
		return Result{Content: fmt.Sprintf("(文件 %s 在第 %d 块处已结束)", path, offset)}
	}
	// 回退到 UTF-8 边界，避免把多字节字符截断
	data := buf[:n]
	for len(data) > 0 && !utf8.Valid(data) {
		data = data[:len(data)-1]
	}

	info, _ := f.Stat()
	var b strings.Builder
	fmt.Fprintf(&b, "[注意] %s 含超长单行（超过 scanner 缓冲），已改为按块读取。\n", path)
	if info != nil {
		fmt.Fprintf(&b, "[文件总大小 %d 字节；本块起始字节 %d，返回 %d 字节]\n", info.Size(), start, len(data))
	}
	b.Write(data)
	next := (start + int64(len(data))) / chunkLimit
	fmt.Fprintf(&b, "\n... [如需继续，用 offset=%d]", next+1)
	return Result{Content: b.String()}
}

func (t *Read) resolve(p string) string {
	if t.Root == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(t.Root, p)
}
