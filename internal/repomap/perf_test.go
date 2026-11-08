package repomap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBuildLargeRepo 验证大仓库下的构建性能（docs/04 §2.7 要求 5000 文件 < 3s）。
func TestBuildLargeRepo(t *testing.T) {
	if testing.Short() {
		t.Skip("跳过慢测试")
	}
	dir := t.TempDir()

	// 造 5000 个文件
	const n = 5000
	for i := 0; i < n; i++ {
		pkg := "pkg" + string(rune('a'+i%20))
		p := filepath.Join(dir, "pkg", pkg, "f"+itoa(i)+".go")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		content := "package " + pkg + "\n\nfunc Func" + itoa(i) + "() int { return " + itoa(i) + " }\n"
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	start := time.Now()
	m, err := Build(dir)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}

	files, syms := m.Stats()
	t.Logf("5000 文件仓库：%d 文件 / %d 符号，耗时 %v", files, syms, elapsed)

	if files != n {
		t.Fatalf("应解析 %d 个文件，实得 %d", n, files)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("构建耗时 %v 超过 3s 约束", elapsed)
	}

	// 渲染也要够快
	start = time.Now()
	text := m.Render(3000)
	renderElapsed := time.Since(start)
	t.Logf("渲染耗时 %v，输出 %d 字节", renderElapsed, len(text))
	if len(text) == 0 {
		t.Fatal("渲染结果不应为空")
	}
	if renderElapsed > time.Second {
		t.Fatalf("渲染耗时 %v 超过 1s", renderElapsed)
	}
	// 预算约束：约 4 字符/token
	if len(text) > 3000*4+500 {
		t.Fatalf("渲染超出预算：%d 字节（预算约 %d）", len(text), 3000*4)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

var _ = strings.TrimSpace
