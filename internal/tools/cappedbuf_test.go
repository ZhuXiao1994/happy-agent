package tools

import (
	"strings"
	"testing"
)

// cappedBuffer 的边界行为直接测，不依赖端到端。
//
// 里程碑 130：批量变异扫描发现，把 `if remain <= 0` 改成 false 之后，
// 端到端测试（2MB 输出）照样通过——因为它只验证"最终长度没超上限"，
// 没验证"超出后的写入被安全丢弃"。
func TestCappedBufferBoundaries(t *testing.T) {
	t.Run("超限后继续写入不 panic", func(t *testing.T) {
		c := newCappedBuffer(10)
		c.Write([]byte("0123456789"))         // 正好填满
		n, err := c.Write([]byte("overflow")) // 再写
		if err != nil {
			t.Fatalf("超限写入不应返回错误: %v", err)
		}
		if n != len("overflow") {
			t.Errorf("应报告全部写入（否则子进程会重试/阻塞），实得 %d", n)
		}
		if c.String() != "0123456789" {
			t.Errorf("内容应保持在前 10 字节，实得 %q", c.String())
		}
		if !c.wasTruncated() {
			t.Error("应标记截断")
		}
	})

	t.Run("单次写入跨过边界", func(t *testing.T) {
		c := newCappedBuffer(10)
		c.Write([]byte("12345"))
		c.Write([]byte("67890ABCDE")) // 跨越边界
		if got := c.String(); got != "1234567890" {
			t.Errorf("应截到 10 字节，实得 %q（长 %d）", got, len(got))
		}
		if !c.wasTruncated() {
			t.Error("应标记截断")
		}
	})

	t.Run("未超限不标记", func(t *testing.T) {
		c := newCappedBuffer(100)
		c.Write([]byte(strings.Repeat("x", 50)))
		if c.wasTruncated() {
			t.Error("未超限不应标记截断")
		}
	})

	t.Run("正好等于上限不标记", func(t *testing.T) {
		c := newCappedBuffer(10)
		c.Write([]byte("0123456789"))
		if c.wasTruncated() {
			t.Error("正好等于上限不应算截断")
		}
	})
}
