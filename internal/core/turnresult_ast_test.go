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

// 源码级检查：每个 TurnResult 字面量都必须带 InputTokens。
//
// 里程碑 135/136 教训：同一份数据要在 4 个构造点都填上，
// 而"统一出口"是假设不是事实——
//   - loop.go 的 finish()（大部分终止点走这里）
//   - loop.go 的 completed 分支（直接构造）
//   - loop.go 的 empty-response 分支（直接构造）
//   - goal.go 的 goalFinish()
//
// 漏掉任何一个，那条路径的用户就看不到用量。
// 这个测试会让新增的构造点在忘记带 token 时立刻失败。
func TestAllTurnResultLiteralsCarryTokens(t *testing.T) {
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
				if id, ok := cl.Type.(*ast.Ident); !ok || id.Name != "TurnResult" {
					return true
				}
				checked++
				hasTokens := false
				for _, el := range cl.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "InputTokens" {
							hasTokens = true
						}
					}
				}
				if !hasTokens {
					pos := fset.Position(cl.Pos())
					t.Errorf("%s:%d 的 TurnResult 字面量没带 InputTokens——"+
						"这条路径的用户将看不到 token 用量", filepath.Base(path), pos.Line)
				}
				// 里程碑 137：TurnResult 只允许在 newTurnResult 里构造。
				// 其他位置必须调用构造器，否则必填字段迟早会漏。
				if filepath.Base(path) != "event.go" {
					pos := fset.Position(cl.Pos())
					t.Errorf("%s:%d 直接构造了 TurnResult——"+
						"请改用 newTurnResult()，否则必填字段（tokens/TurnsRun）迟早会漏",
						filepath.Base(path), pos.Line)
				}
				return true
			})
		}
	}
	if checked == 0 {
		t.Fatal("没找到任何 TurnResult 字面量，检查逻辑可能失效了")
	}
	t.Logf("检查了 %d 个 TurnResult 构造点：全部带 token，且只在 event.go 的 newTurnResult 内构造", checked)
}
