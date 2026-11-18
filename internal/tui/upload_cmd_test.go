package tui

import (
	"reflect"
	"strings"
	"testing"
)

// TestParseQuotedArgs 验证带引号参数解析（2026-11-18 修：/upload "含空格路径" 被切碎）。
func TestParseQuotedArgs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		// 用户实际场景：带引号、含中文与空格的路径，引号必须被剥掉、空格不被切。
		{`/upload "C:\Users\94438\Desktop\大肥鱼拉弓.png"`, []string{`C:\Users\94438\Desktop\大肥鱼拉弓.png`}},
		{`/upload "C:\a b\x.png"`, []string{`C:\a b\x.png`}},
		// 多个参数，引号与裸路径混用。
		{`/upload "C:\a b\x.png" notes.txt`, []string{`C:\a b\x.png`, "notes.txt"}},
		// 裸路径（无空格）照常。
		{`/upload /tmp/a.txt /tmp/b.txt`, []string{"/tmp/a.txt", "/tmp/b.txt"}},
		// 无参。
		{`/upload`, nil},
		{`/upload   `, nil},
		// 未闭合引号：剩余整段当一个参数（容错）。
		{`/upload "C:\a b\x.png`, []string{`C:\a b\x.png`}},
	}
	for _, c := range cases {
		got := parseQuotedArgs(c.in)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseQuotedArgs(%q)=%v want %v", c.in, got, c.want)
		}
	}
}

// TestHandleCommandUploadDispatches 验证 /upload 会把参数（保留大小写）传给 Session。
func TestHandleCommandUploadDispatches(t *testing.T) {
	fs := &fakeSession{}
	r, _ := newTestREPL(fs, "")
	r.handleCommand("/upload /tmp/MyFile.TXT another.md")

	if len(fs.lastUploadPaths) != 2 {
		t.Fatalf("期望收到 2 个路径，实得 %d: %v", len(fs.lastUploadPaths), fs.lastUploadPaths)
	}
	// 大小写必须保留（路径大小写敏感）。
	if fs.lastUploadPaths[0] != "/tmp/MyFile.TXT" {
		t.Fatalf("路径大小写被破坏: %q", fs.lastUploadPaths[0])
	}
	// 调用记录含 Upload:。
	found := false
	for _, c := range fs.commands {
		if strings.HasPrefix(c, "Upload:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("未调用 UploadAttachments，commands=%v", fs.commands)
	}
}

// TestHandleCommandUploadNoArgs 验证无参时打印用法、不调用 Session。
func TestHandleCommandUploadNoArgs(t *testing.T) {
	fs := &fakeSession{}
	r, _ := newTestREPL(fs, "")
	r.handleCommand("/upload")
	if fs.lastUploadPaths != nil {
		t.Fatalf("无参不应调用 UploadAttachments，实得 %v", fs.lastUploadPaths)
	}
}

// TestUploadRegisteredInRegistry 验证 /upload 已进入命令注册表（联想 /help 可见）。
func TestUploadRegisteredInRegistry(t *testing.T) {
	found := false
	for _, c := range commandRegistry {
		if c.Name == "/upload" {
			found = true
			if c.HelpKey == "" {
				t.Fatal("/upload 缺少 HelpKey")
			}
		}
	}
	if !found {
		t.Fatal("/upload 未注册进 commandRegistry")
	}
}
