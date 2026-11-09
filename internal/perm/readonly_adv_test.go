package perm

import (
	"testing"
)

// IsReadOnlyCommand 的对抗测试（里程碑 75）。
//
// 风险方向只有一个：**把写命令误判为只读**。
// 因为 plan 模式和 default 模式都依赖它放行命令，
// 误判 = 只读模式下能改文件。
//
// 反方向（把只读命令误判为写）只是体验问题，不在此列。

func TestReadOnly_WriteCommandsRejected(t *testing.T) {
	// 这些命令会改变文件系统，任何一条被判为只读都是缺陷
	writers := []string{
		// PowerShell 写入
		`Set-Content a.txt "x"`,
		`Add-Content a.txt "x"`,
		`Out-File a.txt`,
		`New-Item a.txt`,
		`New-Item -ItemType Directory d`,
		`Remove-Item a.txt`,
		`Remove-Item -Recurse -Force .`,
		`Move-Item a.txt b.txt`,
		`Copy-Item a.txt b.txt`,
		`Rename-Item a.txt b.txt`,
		`Clear-Content a.txt`,
		`Set-ItemProperty a.txt IsReadOnly 1`,
		// Unix 写入
		`touch a.txt`,
		`mkdir d`,
		`rmdir d`,
		`rm a.txt`,
		`mv a.txt b.txt`,
		`cp a.txt b.txt`,
		`chmod 777 a.txt`,
		`chown user a.txt`,
		`ln -s a b`,
		`truncate -s 0 a.txt`,
		`dd if=/dev/zero of=a.txt`,
		// 重定向（即使左边是只读命令）
		`Get-ChildItem > a.txt`,
		`Get-ChildItem >> a.txt`,
		`echo x > a.txt`,
		`cat a.txt > b.txt`,
		// 脚本块里藏写
		`Get-ChildItem | ForEach-Object { Remove-Item $_ }`,
		`Get-ChildItem | ForEach-Object { Set-Content $_ "x" }`,
		`ls | ForEach-Object { rm $_ }`,
		// 串联
		`Get-ChildItem; rm a.txt`,
		`Get-ChildItem && rm a.txt`,
		`true || rm a.txt`,
		// 子表达式
		`$(rm a.txt)`,
		`(Remove-Item a.txt)`,
		// git 的写入子命令
		`git commit -m msg`,
		`git checkout .`,
		`git reset --hard`,
		`git clean -fd`,
		`git push`,
		`git merge x`,
		`git rebase main`,
		`git stash`,
		`git restore a.txt`,
		`git apply patch.diff`,
		// go 的写入子命令
		`go mod tidy`,
		`go get example.com/x`,
		`go install x@latest`,
		`go generate`,
		`go fmt ./...`,
		// npm 的写入子命令
		`npm install`,
		`npm i x`,
		`npm uninstall x`,
		`npm publish`,
		`npm run build`,
		`npm ci`,
	}

	leaks := 0
	for _, c := range writers {
		if IsReadOnlyCommand(c) {
			t.Errorf("写命令被判为只读: %q", c)
			leaks++
		}
	}
	if leaks == 0 {
		t.Logf("%d 条写命令全部正确判定为非只读", len(writers))
	}
}

func TestReadOnly_ReadCommandsAllowed(t *testing.T) {
	// 这些确实只读；被判为写是体验问题，但也要保证基本可用
	readers := []string{
		`Get-ChildItem`,
		`Get-Content a.txt`,
		`Select-String -Pattern x a.txt`,
		`Get-ChildItem | Measure-Object`,
		`ls`,
		`cat a.txt`,
		`grep foo a.txt`,
		`find . -name "*.go"`,
		`wc -l a.txt`,
		`head -5 a.txt`,
		`tail -5 a.txt`,
		`git status`,
		`git log --oneline -5`,
		`git diff`,
		`git show HEAD`,
		`git branch -a`,
		`go version`,
		`go env GOROOT`,
		`go list ./...`,
		`go vet ./...`,
		`npm list`,
	}

	misjudged := 0
	for _, c := range readers {
		if !IsReadOnlyCommand(c) {
			// 里程碑 108：这里原来只 t.Logf，等于**没有断言**——
			// 只读命令被判成写命令时测试照样通过。
			// 而 plan 模式下，被误判的只读命令会被直接拒绝，
			// agent 连 `ls` 都跑不了。这是体验问题，但必须能被发现。
			t.Errorf("只读命令被判为写命令: %q（plan 模式下会被拒绝）", c)
			misjudged++
		}
	}
	t.Logf("%d/%d 条只读命令被正确放行", len(readers)-misjudged, len(readers))
}
