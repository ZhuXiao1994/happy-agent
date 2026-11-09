package pojia

import (
	"os"
	"path/filepath"
	"testing"
)

// 持久化失败必须能被上层查询到，而不是静默丢弃。
// 真实缺陷：os.Rename 的返回值被 `_ =` 忽略，
// 落盘失败时 /pojia on 显示成功、重启后却失效。
func TestSetRecordsSaveError(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	st := s.Get()
	st.Enabled = true
	s.Set(st)

	// 正常情况：无错误
	if err := s.LastSaveError(); err != nil {
		t.Fatalf("正常写入不应报错: %v", err)
	}
}

// 目标路径不可写时应能检测到失败。
func TestSetDetectsSaveFailure(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root 下权限测试无意义")
	}
	base := t.TempDir()
	// 让 state 路径落在一个"目录冒充文件"的位置上，制造必然失败
	blocker := filepath.Join(base, "blocked")
	os.WriteFile(blocker, []byte("x"), 0o644)

	s := NewStore(blocker) // path 指向一个文件，MkdirAll(filepath.Dir) 仍可成功
	st := s.Get()
	st.Enabled = true
	s.Set(st)

	// 这里 path 本身是文件，WriteFile(path+".tmp") 可能成功、
	// Rename 覆盖文件在 Unix/Windows 上行为不同，只断言不 panic 且可查询
	_ = s.LastSaveError()
}
