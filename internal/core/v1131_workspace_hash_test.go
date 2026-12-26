package core

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestV1131D_LargeFileStreamingHashBoundaryRenameTruncateAndTOCTOU(t *testing.T) {
	ts := time.Unix(1700000000, 0)

	t.Run("4MiB_minus1_exact_plus1_same_size_same_mtime", func(t *testing.T) {
		for _, size := range []int{int(wsHashMaxFileBytes) - 1, int(wsHashMaxFileBytes), int(wsHashMaxFileBytes) + 1} {
			root := t.TempDir()
			f := filepath.Join(root, "blob.bin")
			if err := os.WriteFile(f, bytes.Repeat([]byte("a"), size), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(f, ts, ts); err != nil {
				t.Fatal(err)
			}
			s1 := SnapshotWorkspace(root)
			if s1.Unknown {
				t.Fatalf("size=%d unexpected unknown: %s", size, s1.UnknownWhy)
			}
			if strings.HasPrefix(s1.Files["blob.bin"], "large:") {
				t.Fatalf("size=%d must not fall back to metadata fingerprint: %s", size, s1.Files["blob.bin"])
			}

			// 仅翻转最后一个字节，保持大小与 mtime 完全一致
			buf := bytes.Repeat([]byte("a"), size)
			buf[size-1] = 'z'
			if err := os.WriteFile(f, buf, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(f, ts, ts); err != nil {
				t.Fatal(err)
			}
			s2 := SnapshotWorkspace(root)
			if s2.Unknown || s1.Fingerprint == s2.Fingerprint {
				t.Fatalf("size=%d tail edit with same mtime not detected: s1=%s s2=%s unk=%v",
					size, s1.Fingerprint, s2.Fingerprint, s2.Unknown)
			}
		}
	})

	t.Run("large_file_rename_truncate_and_external_edit", func(t *testing.T) {
		root := t.TempDir()
		size := int(wsHashMaxFileBytes) + 64
		f := filepath.Join(root, "asset.dat")
		if err := os.WriteFile(f, bytes.Repeat([]byte("x"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		l := NewEvidenceLedger()
		l.BindWorkspace(root)
		v := l.RecordValidation(ValidationEvidence{Command: "check", Passed: true, ExplicitCheck: true}, "ok")
		if l.ValidationFreshness(v) != "CURRENT" {
			t.Fatal("expected CURRENT")
		}

		// 截断
		if err := os.Truncate(f, wsHashMaxFileBytes); err != nil {
			t.Fatal(err)
		}
		if d := l.SyncWorkspace(1, "external"); !d.HasChanges() || l.ValidationFreshness(v) != "STALE" {
			t.Fatalf("truncate not detected: diff=%+v freshness=%s", d, l.ValidationFreshness(v))
		}

		// 重命名
		v2 := l.RecordValidation(ValidationEvidence{Command: "check", Passed: true, ExplicitCheck: true}, "ok")
		dst := filepath.Join(root, "asset2.dat")
		if err := os.Rename(f, dst); err != nil {
			t.Fatal(err)
		}
		if d := l.SyncWorkspace(2, "external"); len(d.Added) != 1 || len(d.Removed) != 1 || l.ValidationFreshness(v2) != "STALE" {
			t.Fatalf("rename not detected: diff=%+v freshness=%s", d, l.ValidationFreshness(v2))
		}

		// 外部编辑
		v3 := l.RecordValidation(ValidationEvidence{Command: "check", Passed: true, ExplicitCheck: true}, "ok")
		if err := os.WriteFile(dst, bytes.Repeat([]byte("y"), size), 0o600); err != nil {
			t.Fatal(err)
		}
		if d := l.SyncWorkspace(3, "external"); len(d.Modified) != 1 || l.ValidationFreshness(v3) != "STALE" {
			t.Fatalf("external edit not detected: diff=%+v freshness=%s", d, l.ValidationFreshness(v3))
		}
	})

	t.Run("concurrent_modification_during_read_marks_unknown", func(t *testing.T) {
		root := t.TempDir()
		f := filepath.Join(root, "mutating.bin")
		if err := os.WriteFile(f, bytes.Repeat([]byte("1"), 256*1024), 0o600); err != nil {
			t.Fatal(err)
		}
		mutated := false
		origHook := wsOnHashChunk
		wsOnHashChunk = func(relPath string, bytesRead int64) {
			if !mutated && relPath == "mutating.bin" && bytesRead >= 64*1024 {
				mutated = true
				_ = os.WriteFile(f, bytes.Repeat([]byte("2"), 256*1024+10), 0o600)
			}
		}
		defer func() { wsOnHashChunk = origHook }()

		snap := SnapshotWorkspace(root)
		if !snap.Unknown || !strings.Contains(snap.UnknownWhy, "变更") {
			t.Fatalf("concurrent file change during read must return UNKNOWN, got %+v", snap)
		}
	})

	t.Run("size_cap_total_cap_and_timeout_mark_unknown", func(t *testing.T) {
		root := t.TempDir()
		f := filepath.Join(root, "big.bin")
		if err := os.WriteFile(f, bytes.Repeat([]byte("a"), 1024), 0o600); err != nil {
			t.Fatal(err)
		}

		// 单文件上限
		origFileCap := wsMaxStreamFileBytes
		wsMaxStreamFileBytes = 512
		snap1 := SnapshotWorkspace(root)
		wsMaxStreamFileBytes = origFileCap
		if !snap1.Unknown {
			t.Fatalf("exceeding per-file hash cap must return UNKNOWN, got %+v", snap1)
		}

		// 总字节上限
		origTotalCap := wsScanMaxTotalBytes
		wsScanMaxTotalBytes = 512
		snap2 := SnapshotWorkspace(root)
		wsScanMaxTotalBytes = origTotalCap
		if !snap2.Unknown {
			t.Fatalf("exceeding total hash byte cap must return UNKNOWN, got %+v", snap2)
		}

		// 超时（使用负时长保证在任意系统时钟粒度下都确定性触发 deadline 过期）
		origDur := wsScanMaxDuration
		wsScanMaxDuration = -1 * time.Second
		snap3 := SnapshotWorkspace(root)
		wsScanMaxDuration = origDur
		if !snap3.Unknown {
			t.Fatalf("scan timeout must return UNKNOWN, got %+v", snap3)
		}
	})

	t.Run("valid_source_dirs_not_silently_excluded", func(t *testing.T) {
		for _, p := range []string{
			"internal/cache/store.go",
			"pkg/log/logger.go",
			"internal/logs/formatter.go",
			"internal/snapshots/snap.go",
			"internal/tmp/helper.go",
			"internal/appdata/schema.go",
		} {
			if !IsRelevantWorkspaceFile(p) {
				t.Fatalf("valid source file %q must NOT be excluded", p)
			}
		}
		for _, d := range []string{"cache", "log", "logs", "tmp", "temp", "snapshots", "appdata"} {
			if WorkspaceSkipDir(d) {
				t.Fatalf("valid source directory %q must NOT be skipped", d)
			}
		}
		for _, d := range []string{".git", "node_modules", ".cache", ".happy", ".gocache", ".gotmp"} {
			if !WorkspaceSkipDir(d) {
				t.Fatalf("cache/vcs directory %q must still be skipped", d)
			}
		}
	})
}

func BenchmarkSnapshotWorkspace_RepoAndLargeFile(b *testing.B) {
	root := b.TempDir()
	// 50 个典型源码文件
	for i := 0; i < 50; i++ {
		dir := filepath.Join(root, "pkg", string(rune('a'+i%5)))
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "file_"+string(rune('0'+i%10))+".go"), bytes.Repeat([]byte("package x\n"), 200), 0o600)
	}
	// 1 个 5 MiB 大文件（验证流式真实 SHA-256 性能）
	_ = os.WriteFile(filepath.Join(root, "large.bin"), bytes.Repeat([]byte("A"), 5*1024*1024), 0o600)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap := SnapshotWorkspace(root)
		if snap.Unknown {
			b.Fatalf("unexpected unknown: %s", snap.UnknownWhy)
		}
	}
}
