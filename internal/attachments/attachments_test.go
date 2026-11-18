package attachments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDetectByMagic 验证类型判定按 magic bytes、不信扩展名。
func TestDetectByMagic(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		file string
		want Kind
	}{
		{"PNG", []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0}, "a.png", KindImage},
		{"JPEG", []byte{0xFF, 0xD8, 0xFF, 0xE0}, "a.jpg", KindImage},
		{"GIF", []byte("GIF89a...."), "a.gif", KindImage},
		{"WebP", append([]byte("RIFF"), append([]byte{0, 0, 0, 0}, []byte("WEBP")...)...), "a.webp", KindImage},
		{"PDF", []byte("%PDF-1.7\n"), "a.pdf", KindPDF},
		{"docx-by-name", []byte{'P', 'K', 0x03, 0x04, 0, 0}, "a.docx", KindOffice},
		{"zip-unsupported", []byte{'P', 'K', 0x03, 0x04, 0, 0}, "a.zip", KindUnsupported},
		{"exe", []byte{'M', 'Z', 0x90, 0}, "a.bin", KindUnsupported},
		{"plain-text", []byte("hello world\n"), "a.txt", KindText},
		{"utf8-chinese", []byte("你好世界\n"), "a.md", KindText},
		{"empty", []byte{}, "a", KindText},
		// 扩展名撒谎：内容是 PNG，名字是 .txt，必须判为 image（不信扩展名）。
		{"png-named-txt", []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, "fake.txt", KindImage},
	}
	for _, c := range cases {
		if got := Detect(c.head, c.file); got != c.want {
			t.Errorf("%s: Detect=%s want %s", c.name, got, c.want)
		}
	}
}

// TestDetectBinaryWithNUL 含 NUL 的字节即便无已知 magic 也应判非文本。
func TestDetectBinaryWithNUL(t *testing.T) {
	head := []byte{'a', 'b', 0x00, 'c', 'd'}
	if got := Detect(head, "x.dat"); got == KindText {
		t.Fatalf("含 NUL 的字节不应判为文本，实得 %s", got)
	}
}

// TestDecodeTextUTF8BOM 验证去 BOM 与 UTF-8 直读。
func TestDecodeTextUTF8BOM(t *testing.T) {
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte("你好")...)
	s, err := DecodeText(data)
	if err != nil {
		t.Fatalf("DecodeText err: %v", err)
	}
	if s != "你好" {
		t.Fatalf("去 BOM 失败，得到 %q", s)
	}
}

// TestDecodeTextPlainUTF8 普通 UTF-8。
func TestDecodeTextPlainUTF8(t *testing.T) {
	s, err := DecodeText([]byte("line1\nline2"))
	if err != nil || s != "line1\nline2" {
		t.Fatalf("got %q err %v", s, err)
	}
}

// TestInspectAndReadText 端到端：写一个真实文本文件 → Inspect → ReadText。
func TestInspectAndReadText(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(p, []byte("你好，附件\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := Inspect(p)
	if err != nil {
		t.Fatalf("Inspect err: %v", err)
	}
	if in.Kind != KindText {
		t.Fatalf("Kind=%s want text", in.Kind)
	}
	if in.Name != "hello.txt" {
		t.Fatalf("Name=%s", in.Name)
	}
	if in.SHA256 == "" {
		t.Fatal("SHA256 不应为空")
	}
	s, err := ReadText(in.AbsPath)
	if err != nil {
		t.Fatalf("ReadText err: %v", err)
	}
	if !strings.Contains(s, "附件") {
		t.Fatalf("读出的内容不含预期文本: %q", s)
	}
}

// TestInspectRejectsDir 目录应被拒绝。
func TestInspectRejectsDir(t *testing.T) {
	dir := t.TempDir()
	if _, err := Inspect(dir); err == nil {
		t.Fatal("目录应被拒绝")
	}
}

// TestInspectRejectsMissing 不存在的文件应被拒绝且报"文件不存在"。
func TestInspectRejectsMissing(t *testing.T) {
	_, err := Inspect(filepath.Join(t.TempDir(), "nope.txt"))
	if err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("期望'不存在'错误，得到 %v", err)
	}
}

// TestStoreCopiesFile 验证落盘复制 + StoredPath 填充 + 原名保留。
func TestStoreCopiesFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := Inspect(src)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := in.Store(base); err != nil {
		t.Fatalf("Store err: %v", err)
	}
	if in.StoredPath == "" {
		t.Fatal("StoredPath 未填充")
	}
	if _, err := os.Stat(in.StoredPath); err != nil {
		t.Fatalf("落盘文件不存在: %v", err)
	}
	// 原始文件必须还在（复制而非移动）。
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("原始文件被破坏了: %v", err)
	}
	// 落盘名应含原文件名后缀。
	if !strings.Contains(filepath.Base(in.StoredPath), "a.txt") {
		t.Fatalf("落盘名未保留原名: %s", in.StoredPath)
	}
}

// TestSanitizeFileName 防目录逃逸。
func TestSanitizeFileName(t *testing.T) {
	cases := map[string]string{
		"../evil.txt": ".._evil.txt",
		"a/b\\c.txt":  "a_b_c.txt",
		"":            "file",
		"..":          "file",
		"normal.txt":  "normal.txt",
	}
	for in, want := range cases {
		if got := sanitizeFileName(in); got != want {
			t.Errorf("sanitize(%q)=%q want %q", in, got, want)
		}
	}
}

// TestImageMIME 图片 MIME 按 magic bytes 判定。
func TestImageMIME(t *testing.T) {
	cases := []struct {
		head []byte
		want string
	}{
		{[]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}, "image/png"},
		{[]byte{0xFF, 0xD8, 0xFF, 0xE0}, "image/jpeg"},
		{[]byte("GIF89a"), "image/gif"},
		{append([]byte("RIFF"), append([]byte{0, 0, 0, 0}, []byte("WEBP")...)...), "image/webp"},
		{[]byte("not an image"), ""},
	}
	for _, c := range cases {
		if got := ImageMIME(c.head); got != c.want {
			t.Errorf("ImageMIME=%q want %q", got, c.want)
		}
	}
}

// TestReadImage 真实 PNG 文件读入返回正确 MIME 与字节。
func TestReadImage(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0, 1, 2, 3, 4}
	p := filepath.Join(t.TempDir(), "pic.png")
	if err := os.WriteFile(p, png, 0o644); err != nil {
		t.Fatal(err)
	}
	mt, data, err := ReadImage(p)
	if err != nil {
		t.Fatalf("ReadImage err: %v", err)
	}
	if mt != "image/png" {
		t.Fatalf("MIME=%s want image/png", mt)
	}
	if len(data) != len(png) {
		t.Fatalf("数据长度不符: %d vs %d", len(data), len(png))
	}
}
