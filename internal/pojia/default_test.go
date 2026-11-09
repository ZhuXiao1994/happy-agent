package pojia

import (
	"os"
	"path/filepath"
	"testing"
)

// 无 state 文件时，Get() 必须返回 Enabled=false（文档承诺默认关闭）。
func TestDefaultStateDisabled(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	st := s.Get()
	if st.Enabled {
		t.Fatalf("无 state 文件时应默认关闭，实得 Enabled=true")
	}
	if !st.Persona || !st.Anchor || !st.Guard {
		t.Errorf("子开关应默认开启: persona=%v anchor=%v guard=%v", st.Persona, st.Anchor, st.Guard)
	}
	// state 文件不应被创建
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err == nil {
		t.Error("Get() 不应创建 state 文件")
	}
}

// 写入 Enabled=true 后，新进程应读到 true。
func TestSetPersists(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	st := s.Get()
	st.Enabled = true
	s.Set(st)

	s2 := NewStore(dir)
	if got := s2.Get(); !got.Enabled {
		t.Fatal("Set 之后应能读到 Enabled=true")
	}
}
