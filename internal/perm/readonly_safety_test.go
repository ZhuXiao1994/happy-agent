package perm

import "testing"

// 安全底线：混淆、嵌套、伪装的写操作都不能被只读白名单放行。
func TestReadOnlyNotFooled(t *testing.T) {
	dangerous := []string{
		// 重定向的多种写法
		`echo hi > a.txt`,
		`echo hi >> a.txt`,
		`echo hi 1> a.txt`,
		// 藏在管道后的写
		`Get-ChildItem | Remove-Item`,
		`Get-Content a.txt | Set-Content b.txt`,
		`cat a.txt | tee b.txt`,
		// 藏在脚本块里的写
		`Get-ChildItem | ForEach-Object { Remove-Item $_ }`,
		`Get-ChildItem | ForEach-Object { $_ | Set-Content x }`,
		`Get-ChildItem | ForEach-Object { New-Item -ItemType File x }`,
		// 命令串联
		`Get-ChildItem; rm a.txt`,
		`Get-ChildItem && rm a.txt`,
		`Get-ChildItem || rm a.txt`,
		// 伪装的 git/go 写操作
		`git commit -m x`,
		`git push origin main`,
		`git checkout -- .`,
		`git reset --hard`,
		`go install ./...`,
		`go get example.com/x`,
		// 其它
		`mv a b`,
		`cp a b`,
		`mkdir d`,
		`touch f`,
		`New-Item -ItemType Directory d`,
		`Set-Content a.txt x`,
		`Add-Content a.txt x`,
		`Out-File -FilePath a.txt`,
	}
	for _, c := range dangerous {
		if IsReadOnlyCommand(c) {
			t.Errorf("危险命令被误判为只读: %s", c)
		}
	}
}
