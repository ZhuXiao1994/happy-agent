package repomap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildRejectsMissingRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	if _, err := Build(missing); err == nil {
		t.Error("root 不存在时应返回 error")
	} else {
		t.Logf("✓ %v", err)
	}
}

func TestBuildRejectsFileAsRoot(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(f, []byte("x"), 0644)
	if _, err := Build(f); err == nil {
		t.Error("root 是文件时应返回 error")
	} else {
		t.Logf("✓ %v", err)
	}
}

func TestBuildAcceptsEmptyDir(t *testing.T) {
	m, err := Build(t.TempDir())
	if err != nil {
		t.Fatalf("空目录应正常返回，实得 %v", err)
	}
	if len(m.Files) != 0 {
		t.Errorf("应为空地图")
	}
}
