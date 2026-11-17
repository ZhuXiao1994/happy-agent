package main

import "testing"

// looksLikeInfraError 是"不要让网络抖动污染首次成功率"的唯一闸门。
// 真实教训（2026-11-17）：E3 基线曾把网络断连判成能力失败，低估 84%（实为 100%）。
func TestLooksLikeInfraError(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{
			name: "真实网络 EOF（TUN 代理 fake-ip）",
			output: "模型调用失败\n[错误: 无法连接模型端点 https://amr-link.open-design.ai/v1: " +
				"重试 3 次后仍失败: Post \"...\": EOF\n诊断：... 198.18.0.34 ...]",
			want: true,
		},
		{
			name:   "本地模型端点不可达",
			output: "错误: 无法连接本地模型端点 http://127.0.0.1:11434: dial tcp: connection refused",
			want:   true,
		},
		{
			name:   "重试后仍失败（无 else 关键词也算）",
			output: "请求失败：重试 3 次后仍失败: timeout",
			want:   true,
		},
		{
			name:   "真实能力失败——测试红，不应判为环境错误",
			output: "改完了。go test 输出：FAIL bench 0.1s  --- FAIL: TestParse",
			want:   false,
		},
		{
			name:   "真实能力失败——没改文件",
			output: "已阅读代码。建议改成早返回。",
			want:   false,
		},
		{
			name:   "正常成功输出",
			output: "改完并验证通过。go test ./... ok",
			want:   false,
		},
		{
			name:   "空输出",
			output: "",
			want:   false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := looksLikeInfraError(c.output) != ""
			if got != c.want {
				t.Fatalf("looksLikeInfraError()=%v, want %v (output=%q)", got, c.want, c.output)
			}
		})
	}
}
