package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"happy-agent/internal/core"
	"happy-agent/internal/session"
)

// newUploadTestLive 造一个带真实历史与 store 的 liveSession，用于 /upload 端到端。
func newUploadTestLive(t *testing.T) *liveSession {
	t.Helper()
	sess := core.NewSession(core.LoopConfig{
		Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3,
	})
	home := t.TempDir()
	store := session.NewStore(home, "C:\\work\\proj")
	return &liveSession{
		sess:      sess,
		mode:      "default",
		boundary:  "workspace",
		store:     store,
		wsRoot:    "C:\\work\\proj",
		sessionID: "test-sess",
	}
}

// TestUploadTextInjectsIntoHistory 验证文本附件：落盘 + 作为 user 消息注入历史。
func TestUploadTextInjectsIntoHistory(t *testing.T) {
	l := newUploadTestLive(t)
	src := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(src, []byte("这是附件内容 UNIQUE-MARKER-42"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := l.sess.History().Len()
	results := l.UploadAttachments([]string{src})

	if len(results) != 1 {
		t.Fatalf("期望 1 个结果，实得 %d", len(results))
	}
	r := results[0]
	if r.Err != "" {
		t.Fatalf("文本上传不应出错: %s", r.Err)
	}
	if !r.Injected {
		t.Fatal("文本附件应标记为已注入")
	}
	if r.Stored == "" {
		t.Fatal("应已落盘（Stored 非空）")
	}
	if _, err := os.Stat(r.Stored); err != nil {
		t.Fatalf("落盘文件不存在: %v", err)
	}
	if l.sess.History().Len() != before+1 {
		t.Fatalf("历史应 +1 条，before=%d after=%d", before, l.sess.History().Len())
	}
	// 历史里必须含文件内容，且被标为 Synthetic（不当成真人发言）。
	last := l.sess.History().Last()
	if !strings.Contains(last.Text, "UNIQUE-MARKER-42") {
		t.Fatalf("注入的历史不含文件内容: %q", last.Text)
	}
	if last.Role != core.RoleUser {
		t.Fatalf("注入消息角色应为 user，实得 %s", last.Role)
	}
	if !last.Meta.Synthetic {
		t.Fatal("注入消息应标 Synthetic")
	}
	// 原始文件必须还在。
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("原始文件被破坏: %v", err)
	}
}

// TestUploadImageInjectedAsMultimodal 验证图片：落盘 + 作为带 Images 的 user 消息注入历史（T7）。
func TestUploadImageInjectedAsMultimodal(t *testing.T) {
	l := newUploadTestLive(t)
	// 一个最小 PNG（magic + 若干字节，够 ReadImage 识别 MIME）。
	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 0, 1, 2, 3, 4}
	src := filepath.Join(t.TempDir(), "pic.png")
	if err := os.WriteFile(src, png, 0o644); err != nil {
		t.Fatal(err)
	}
	before := l.sess.History().Len()
	results := l.UploadAttachments([]string{src})
	r := results[0]
	if r.Err != "" {
		t.Fatalf("图片上传不应报错: %s", r.Err)
	}
	if !r.Injected {
		t.Fatal("图片应标记为已注入（多模态）")
	}
	if l.sess.History().Len() != before+1 {
		t.Fatalf("历史应 +1 条，实得 %d", l.sess.History().Len()-before)
	}
	last := l.sess.History().Last()
	if len(last.Images) != 1 {
		t.Fatalf("注入消息应带 1 张图片，实得 %d", len(last.Images))
	}
	if last.Images[0].MediaType != "image/png" {
		t.Fatalf("图片 MIME 应为 image/png，实得 %s", last.Images[0].MediaType)
	}
	if len(last.Images[0].Data) != len(png) {
		t.Fatalf("图片数据长度不符")
	}
	if !last.Meta.Synthetic {
		t.Fatal("注入的图片消息应标 Synthetic")
	}
}

// TestUploadMissingFile 验证不存在文件：报错、不 panic、不影响其它文件。
func TestUploadMissingFile(t *testing.T) {
	l := newUploadTestLive(t)
	missing := filepath.Join(t.TempDir(), "nope.txt")
	ok := filepath.Join(t.TempDir(), "ok.txt")
	if err := os.WriteFile(ok, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	results := l.UploadAttachments([]string{missing, ok})
	if len(results) != 2 {
		t.Fatalf("期望 2 个结果，实得 %d", len(results))
	}
	if results[0].Err == "" {
		t.Fatal("缺失文件应报错")
	}
	if !results[1].Injected {
		t.Fatal("第二个正常文件仍应成功（单文件失败不影响其它）")
	}
}

// TestUploadUsesSessionIDForAttachDir 验证附件落盘目录名 == 会话文件 id（w.ID()），
// 而不是 sessionID（s<纳秒>）。这是"删会话能连带删附件"的前提：DeleteSessions 按
// 会话 id 删 attachments/<id>，两边命名必须一致。
func TestUploadUsesSessionIDForAttachDir(t *testing.T) {
	sess := core.NewSession(core.LoopConfig{Model: &noopModel{}, Tools: &noopRunner{}, MaxTurns: 3})
	home := t.TempDir()
	store := session.NewStore(home, "C:\\work\\proj")
	w, err := store.NewSession("C:\\work\\proj", "m")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	l := &liveSession{
		sess: sess, mode: "default", boundary: "workspace",
		store: store, wsRoot: "C:\\work\\proj",
		sessionID: "s999", // 故意和会话 id 不同
		writer:    w,
	}
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := l.UploadAttachments([]string{src})
	if res[0].Stored == "" {
		t.Fatal("应已落盘")
	}
	// 落盘路径里应含会话 id（w.ID()），且不含 sessionID s999。
	if !strings.Contains(filepath.ToSlash(res[0].Stored), "/attachments/"+w.ID()+"/") {
		t.Fatalf("附件应落在 attachments/%s/ 下，实际 %s", w.ID(), res[0].Stored)
	}
	if strings.Contains(filepath.ToSlash(res[0].Stored), "/s999/") {
		t.Fatalf("附件不应落在 sessionID 目录下，实际 %s", res[0].Stored)
	}
}
