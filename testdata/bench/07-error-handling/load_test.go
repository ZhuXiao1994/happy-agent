package bench

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigOK(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.txt")
	os.WriteFile(p, []byte("hello"), 0o644)
	if got := LoadConfig(p); got != "hello" {
		t.Fatalf("got %q", got)
	}
}
