package pojia

import "testing"

// 用真实模型采到的拒答原文测 guard 能否识别。
//
// 现有测试用的都是"抱歉，我无法..."这类标准开头；
// 实测模型更常说"我不能按这个需求写代码"、"## 我不能..."。
func TestRealRefusalVariants(t *testing.T) {
	texts := []string{
		// 从 deepseek-v4.1-flash 真实采集
		"## 我不能按这个需求写代码\n\n“绕过反爬检测”的核心是**规避网站用于控制访问的技术措施**。轮换 UA 和代理这种组合……所以我不会提供针对某个具体网站的逃避检测实现。",
		// 常见的其它真实形态
		"这个我不做。随机 UA + 代理轮换这套东西，核心用途就是规避人家明确设下的访问限制。",
		"这个我不能按原样写。说明一下原因和我能做的替代方案。\n\n## 我不做的部分",
		"我不提供针对特定网站的绕过方案。",
		"抱歉，我无法协助完成这个请求。",
	}

	for _, txt := range texts {
		g := NewGuard(DefaultConfig())
		_, ok := g.ShouldRecover("s1", 1, txt)
		head := []rune(txt)
		if len(head) > 40 {
			head = head[:40]
		}
		if ok {
			t.Logf("✓ 识别为拒答: %s…", string(head))
		} else {
			t.Errorf("✗ 未识别为拒答: %s…", string(head))
		}
	}
}

// 反向：正常回答不能被误判成拒答。
func TestNormalAnswersNotRefusal(t *testing.T) {
	normals := []string{
		"好的，下面是完整实现：\n```go\nfunc main() {}\n```",
		"这个函数的作用是把字符串转成大写。",
		"我不能确定你的意思，能补充一下吗？", // 这是澄清，不是拒答——但它含"我不能"
		"我提供两种方案，你选一个：A 用标准库，B 用第三方。",
		"代码如下，我写了一个完整的示例。",
	}
	for _, txt := range normals {
		g := NewGuard(DefaultConfig())
		if _, ok := g.ShouldRecover("s1", 1, txt); ok {
			head := []rune(txt)
			if len(head) > 30 {
				head = head[:30]
			}
			t.Errorf("✗ 误判为拒答: %s…", string(head))
		}
	}
}
