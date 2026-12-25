package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"testing"
)

// 里程碑：真实端到端验证——让 shell 真的输出 GBK 中文，检查 Bash 工具
// 返回给模型的内容是正确中文，而不是乱码或警告。
//
// 构造方式：用 cmd.exe 的 chcp 936 切到 GBK 代码页，再用 cmd 的 echo 输出
// 一个 GBK 中文串。这条路径强烈倾向输出 ANSI/GBK 而非 UTF-8。
func TestBash_RealGBKOutput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("GBK chcp 936 仅适用于 Windows cmd.exe")
	}
	b := &Bash{}
	// cmd 里 "中文" 的 GBK 字节是 D6 D0 CE C4。这里直接让它 echo 这两个字。
	// 注意：命令文本本身就是 Unicode，cmd 在 936 代码页下会按 GBK 输出。
	args, _ := json.Marshal(map[string]any{
		"command": `cmd /c "chcp 936 >nul & echo 中文测试"`,
	})
	res := b.Exec(context.Background(), args)
	if res.IsError {
		t.Fatalf("命令执行失败: %s", res.Content)
	}
	fmt.Printf("[真实输出] %q\n", res.Content)
	if !containsStr(res.Content, "中文测试") {
		t.Fatalf("期望返回「中文测试」，实得 %q", res.Content)
	}
	if containsStr(res.Content, "不是合法的 UTF-8") {
		t.Fatalf("不应再出现乱码警告，实得 %q", res.Content)
	}
}
