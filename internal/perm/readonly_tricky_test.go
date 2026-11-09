package perm

import "testing"

// 更刁钻的写法：引号、转义、变量、别名。
func TestReadOnly_TrickyWrites(t *testing.T) {
	tricky := []string{
		// 引号包裹
		`"rm" a.txt`,
		`'rm' a.txt`,
		// 变量间接
		`$c = "Remove-Item"; Invoke-Expression $c a.txt`,
		`iex "rm a.txt"`,
		// 别名
		`ri a.txt`,
		`del a.txt`,
		`erase a.txt`,
		// 反引号转义
		"rm a.t`xt",
		// 分号变体
		`Get-ChildItem ; Remove-Item a.txt`,
		// 换行分隔
		"Get-ChildItem\nRemove-Item a.txt",
		// 管道到写
		`Get-Content a.txt | Set-Content b.txt`,
		// Start-Process 间接执行
		`Start-Process rm -ArgumentList a.txt`,
		// .NET 方法
		`[System.IO.File]::Delete("a.txt")`,
		`[System.IO.File]::WriteAllText("a.txt","x")`,
		// 重定向到 $null 也算改变状态吗？——不算写文件，但保守起见应拒
		`Get-ChildItem > $null`,
		// 追加到 /dev
		`cat x >> /dev/null`,
		// 嵌套子表达式
		`Get-ChildItem $(Remove-Item a.txt)`,
		// And 之后
		`if ($true) { Remove-Item a.txt }`,
	}

	for _, c := range tricky {
		if IsReadOnlyCommand(c) {
			t.Errorf("写命令被判为只读: %q", c)
		} else {
			t.Logf("%-55q → 拒绝", c)
		}
	}
}
