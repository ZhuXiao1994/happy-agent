package perm

import "testing"

// 系统性排查：常见只读命令里还有哪些被误拒。
func TestReadOnlyWhitelistCoverage(t *testing.T) {
	shouldAllow := []string{
		// 目录/文件枚举
		`Get-ChildItem -Path . -Recurse`,
		`ls -R`,
		`dir /s`,
		`tree`,
		// 统计
		`Get-ChildItem -Recurse | Measure-Object -Property Length -Sum`,
		`Get-ChildItem -Recurse | Group-Object Extension`,
		`Get-ChildItem -Recurse | Where-Object { $_.Length -gt 1000 }`,
		`Get-ChildItem -Recurse | Select-Object -ExpandProperty FullName`,
		`(Get-ChildItem -Recurse).Count`,
		// 内容查找
		`Select-String -Path *.go -Pattern "func"`,
		`Get-Content file.go -TotalCount 10`,
		`Get-Content file.go -Tail 5`,
		// 排序/取头部
		`Get-ChildItem -Recurse | Sort-Object Length -Descending | Select-Object -First 10`,
		`ls | sort | head`,
		// 管道链
		`Get-ChildItem -Recurse -Filter *.go | Where-Object Length -gt 0 | Sort-Object Length -Descending | Select-Object -First 1 Name, Length`,
		// 多重嵌套
		`Get-ChildItem -Recurse | ForEach-Object { if ($_.Length -gt 0) { $_.Name } }`,
	}
	for _, c := range shouldAllow {
		if !IsReadOnlyCommand(c) {
			t.Errorf("应放行但被拒: %s", c)
		}
	}
}
