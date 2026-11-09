package session

import (
	"os"
	"path/filepath"
	"testing"
)

// 会话写入失败会怎样？这是"对话是否被保存"的关键路径。
func TestWriterAppendFailure(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "/tmp/ws")
	if err := s.Ensure("/tmp/ws"); err != nil {
		t.Fatal(err)
	}
	w, err := s.NewSession("/tmp/ws", "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// 正常写一条
	if err := w.Append(Record{T: "user", Text: "第一条"}); err != nil {
		t.Fatalf("正常写入失败: %v", err)
	}

	// 模拟磁盘故障：把文件句柄关掉后写
	w.Close()
	err = w.Append(Record{T: "user", Text: "第二条"})
	t.Logf("关闭后的写入错误: %v", err)
	if err == nil {
		t.Error("关闭后写入应报错（否则调用方无法感知失败）")
	}

	// 检查磁盘上的内容
	p := filepath.Join(s.sessionsDir(), w.ID()+".jsonl")
	data, _ := os.ReadFile(p)
	t.Logf("磁盘内容长度: %d 字节", len(data))
}
