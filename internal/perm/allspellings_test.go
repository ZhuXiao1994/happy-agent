package perm

import "testing"

// 每个危险操作的所有等价写法都必须硬 Deny。
//
// 里程碑 164：上轮补了 8 条规则后，按"一件事 × 全部写法"重新穷举，
// **又找出 15 处**。说明按记忆里的"词"写规则必然漏，
// 必须按"这件事在这个平台上有几种做法"来想。
func TestDestructiveOpsAllSpellings(t *testing.T) {
	groups := map[string][]string{
		"关机重启": {
			`shutdown /s /t 0`, `shutdown -h now`, `halt`, `poweroff`,
			`sync; poweroff`, `echo ok && halt`,
			`Stop-Computer`, `Restart-Computer`,
		},
		"提权": {
			`sudo ls`, `runas /user:admin cmd`, `su -`, `doas ls`, `pkexec ls`,
			`Start-Process pwsh -Verb RunAs`,
		},
		"动态执行": {
			`Invoke-Expression $x`, `iex $x`, `IEX(...)`,
			`. $payload`, `& $payload`,
		},
		"改注册表": {
			`reg add HKLM\X`, `reg delete HKLM\X /f`, `reg import x.reg`,
			`Set-ItemProperty HKLM:\Software\X -Name Y`,
			`New-ItemProperty -Path HKCU:\Software\X`,
			`Remove-ItemProperty -Path HKLM:\Software\X`,
		},
		"格式化": {
			`format C:`, `format /Q C:`, `mkfs.ext4 /dev/sda`,
			`Format-Volume -DriveLetter C`, `Clear-Disk -Number 0`,
			`Initialize-Disk -Number 0`, `dd if=x of=/dev/sda`,
		},
		"删根目录": {
			`rm -rf /`, `rm -r -f /`, `rm --recursive --force /`,
			`Remove-Item -Recurse -Force C:\`,
			`del /s /q C:\*`, `rd /s /q C:\`, `rmdir /s /q C:\`,
		},
	}

	for name, cmds := range groups {
		for _, c := range cmds {
			if d := AnalyzeCommand(c); d.Decision != Deny {
				t.Errorf("[%s] %q 应硬 Deny，实得 %v（%s）", name, c, d.Decision, d.Reason)
			}
		}
	}
}

// 词出现在**参数位置**时不能误伤。
//
// 里程碑 164：第一版把 halt/poweroff 的规则写成"任意空白后面跟这个词"，
// 结果 `echo halt` 被硬 Deny——只是打印一个单词而已。
func TestDestructiveWordsAsArgumentsNotDenied(t *testing.T) {
	cases := []string{
		`echo halt`,
		`echo poweroff`,
		`grep poweroff file.txt`,
		`git commit -m "fix halt bug"`,
		`Get-ChildItem`,
		`go build ./...`,
		`git status`,
	}
	for _, c := range cases {
		if d := AnalyzeCommand(c); d.Decision == Deny {
			t.Errorf("%q 不该硬 Deny（%s）", c, d.Reason)
		}
	}
}
