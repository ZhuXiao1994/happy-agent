package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Event 只允许在 event.go 的构造器里创建（里程碑 138）。
//
// 背景：Event 有 6 个指针字段，每个 Kind 只该填其中一个。
// 改造前全项目 22 处直接构造，字段全靠手填——
// 填错的话渲染层会发现"这个事件什么数据都没有"，但不会有任何报错。
//
// 收成构造器之后，字段缺失会在调用点就暴露。
func TestEventOnlyBuiltByConstructors(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}

	checked := 0
	for _, pkg := range pkgs {
		for path, file := range pkg.Files {
			ast.Inspect(file, func(n ast.Node) bool {
				cl, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				id, ok := cl.Type.(*ast.Ident)
				if !ok || id.Name != "Event" {
					return true
				}
				checked++
				if filepath.Base(path) != "event.go" {
					pos := fset.Position(cl.Pos())
					t.Errorf("%s:%d 直接构造了 Event——请用 event.go 里的构造器"+
						"（textEvent / toolStartEvent / turnFinishedEvent / …），"+
						"否则容易漏填字段", filepath.Base(path), pos.Line)
				}
				return true
			})
		}
	}
	if checked == 0 {
		t.Fatal("没找到任何 Event 字面量，检查逻辑可能失效了")
	}
	t.Logf("检查了 %d 个 Event 构造点，全部在 event.go 内（构造器）", checked)
}
