package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readCapped 的边界行为直接测，不依赖端到端。
//
// 里程碑 177：输出限额从"写端 cappedBuffer 丢弃"改为"读端 readCapped 截断"。
// 保留原有的边界保护力：截断判定必须准确（正好等于上限不算截断、超过 1 字节
// 必须算截断），否则模型会拿到超长内容或漏掉截断提示。
func TestReadCappedBoundaries(t *testing.T) {
	write := func(t *testing.T, s string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "out")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("短内容原样返回且不标记截断", func(t *testing.T) {
		p := write(t, "hello")
		got, trunc := readCapped(p, 100)
		if got != "hello" {
			t.Errorf("应返回原内容，实得 %q", got)
		}
		if trunc {
			t.Error("未超限不应标记截断")
		}
	})

	t.Run("正好等于上限不标记截断", func(t *testing.T) {
		p := write(t, "0123456789")
		got, trunc := readCapped(p, 10)
		if got != "0123456789" {
			t.Errorf("应返回恰好 10 字节，实得 %q", got)
		}
		if trunc {
			t.Error("正好等于上限不应算截断")
		}
	})

	t.Run("超过上限 1 字节即标记截断并截到上限", func(t *testing.T) {
		p := write(t, "0123456789A")
		got, trunc := readCapped(p, 10)
		if got != "0123456789" {
			t.Errorf("应截到前 10 字节，实得 %q", got)
		}
		if !trunc {
			t.Error("超过上限应标记截断")
		}
	})

	t.Run("远超上限只读上限长度", func(t *testing.T) {
		p := write(t, strings.Repeat("x", 5000))
		got, trunc := readCapped(p, 100)
		if len(got) != 100 {
			t.Errorf("应只返回 100 字节，实得 %d", len(got))
		}
		if !trunc {
			t.Error("应标记截断")
		}
	})

	t.Run("不存在的文件返回空且不标记", func(t *testing.T) {
		got, trunc := readCapped(filepath.Join(t.TempDir(), "nope"), 10)
		if got != "" || trunc {
			t.Errorf("不存在文件应返回空且不标记，实得 %q/%v", got, trunc)
		}
	})
}
