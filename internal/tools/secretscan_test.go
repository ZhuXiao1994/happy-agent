package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 真凭据应被检出。
func TestScanCredentials_Detects(t *testing.T) {
	cases := map[string]string{
		"env样式":   "DB_PASSWORD=SuperSecret123\n",
		"yaml样式":  "password: hunter2xyz\n",
		"中文":      "密码：admin123456\n",
		"连接串":     "postgres://user:secretpw@db.prod.internal:5432/x\n",
		"aws key": "AKIAQZ7XKM4PLR2TNVWB\n",
		"openai":  "sk-abcdefghijklmnopqrstuvwxyz123456\n",
	}
	for name, content := range cases {
		kinds, _ := scanCredentials(content)
		if len(kinds) == 0 {
			t.Errorf("%s 应被检出: %q", name, content)
		} else {
			t.Logf("%s → %v", name, kinds)
		}
	}
}

// 占位符和示例不应误报。
func TestScanCredentials_NoFalsePositives(t *testing.T) {
	cases := map[string]string{
		"占位符":     "password: your_password_here\n",
		"星号":      "password: ****\n",
		"环境变量":    "password: ${DB_PASSWORD}\n",
		"示例注释":    "// example: password = abc123def\n",
		"变量名无值":   "var password string\n",
		"文档提到":    "This page describes the password field.\n",
		"短值":      "password: abc\n",
		"空值":      "password:\n",
		"中文说明不含值": "密码字段需要至少 8 位。\n",
	}
	for name, content := range cases {
		kinds, _ := scanCredentials(content)
		if len(kinds) > 0 {
			t.Errorf("%s 不应误报: %q → %v", name, content, kinds)
		}
	}
}

// 真实项目源码不应被误报（这是最关键的一条）。
func TestScanCredentials_RealSourceNoFalsePositive(t *testing.T) {
	// 用本仓库自己的源码做样本
	dirs := []string{"../../internal/core", "../../internal/perm", "../../cmd/happy"}
	checked := 0
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			// 排除测试文件（里程碑 174）。
			//
			// 测试里**必然**出现假密钥当样本——像 `sk-abcdefghijklmnop12345`。
			// 它们长得和真 key 一样，任何基于形态的扫描器都会报警。
			// 真正该检查的是产品代码，不是测试夹具。
			if strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(d, e.Name()))
			if err != nil {
				continue
			}
			checked++
			if kinds, _ := scanCredentials(string(b)); len(kinds) > 0 {
				t.Errorf("源码 %s 被误报为含 %v", e.Name(), kinds)
			}
		}
	}
	t.Logf("检查了 %d 个源文件，无误报", checked)
	if checked < 20 {
		t.Skipf("样本太少（%d），跳过", checked)
	}
}

// 函数调用不是密钥（里程碑 175）。
//
// 实测：Python 标准库 5000 个文件里 88 个误报，最多的一类是
//
//	pwd = os.getcwd()
//	passwd = fallback_getpass(prompt, stream)
//
// ——赋值右边是函数调用，只是变量名里带 password/pwd。
// 修法：值里不允许括号。真密钥不会长成 foo(bar)。
func TestScanCredentialsFunctionCallNotSecret(t *testing.T) {
	cases := []string{
		`pwd = os.getcwd()`,
		`passwd = fallback_getpass(prompt, stream)`,
		`password = getpass.getpass('Password: ')`,
	}
	for _, s := range cases {
		if kinds, _ := scanCredentials(s); len(kinds) > 0 {
			t.Errorf("%q 被误报为 %v——右边是函数调用，不是密钥", s, kinds)
		}
	}
}

// 真密钥一个都不能漏——安全方向。
func TestScanCredentialsNoFalseNegative(t *testing.T) {
	cases := []string{
		`DB_PASSWORD = "hunter2secret"`,
		`api_key = "sk-abcdefghijklmnopqrstuvwx"`,
		`postgres://user:pass1234@host:5432/db`,
		`token = "ghp_abcdefghijklmnopqrstuvwxyz123456"`,
		`password: myS3cretPass`,
	}
	for _, s := range cases {
		if kinds, _ := scanCredentials(s); len(kinds) == 0 {
			t.Errorf("%q 应被检出为含凭据", s)
		}
	}
}
