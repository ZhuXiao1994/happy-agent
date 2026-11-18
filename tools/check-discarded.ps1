#!/usr/bin/env pwsh
# 检查"有返回值的调用被丢弃返回值"的地方（里程碑 168）
#
# 背景：里程碑 167 发现 REPL 写 `r.Sess.Run(ctx, text)` 丢弃返回值，
# 导致 Bash 改动提示在交互模式完全看不到。这是"多路径只改一条"的第 6 次。
#
# 这类问题靠人工审查抓不住，用 AST 可以精确找。
#
# 用法：pwsh -File tools\check-discarded.ps1
# 退出码：0 无问题 / 1 发现需要人工确认的调用

$ErrorActionPreference = "Continue"
$env:GOCACHE = Join-Path $PWD ".gocache"
$env:GOTMPDIR = Join-Path $PWD ".gotmp"

$tmp = Join-Path $PWD ".tmp-discarded"
Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $tmp | Out-Null

@'
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 已知可以安全丢弃返回值的方法。
//
// 判定标准：丢弃它们不会让用户失去信息或让错误静默吞掉。
var safeToIgnore = map[string]string{
	"Close":   "关闭失败通常无法补救，且调用点已经不需要它",
	"Unlock":  "解锁没有返回值",
	"Lock":    "加锁没有返回值",
	"Flush":   "输出缓冲刷新失败会在下次写入时暴露",
	"Write":   "写字节缓冲区（bytes.Buffer）永不失败",
	"Append":  "history.Append 是内存操作；writer.Append 的失败已由 NoteTurn 单独上报",
	"Add":      "Registry.Add 只登记，不会失败",
	"Set":     "http.Header.Set 不会失败",
	"Store":   "atomic.Value.Store 不会失败",
	"Init":    "样式初始化幂等",
	"SetGoalObjective": "纯设置",
	"SetMode":          "纯设置",
	"SetBoundary":      "纯设置",
	"SetPojia":         "开关语义，bool 结果在 /pojia 命令里有单独回显",
	"SetObserver":      "纯设置",
	"Note":             "记录到内存",
	"Reset":            "重置缓冲区",
	"BeginTurn":        "开始分组",
	"FinalizeTurn":     "结束分组",
	"RecordToolEvent":  "记录到内存",
	"PruneEmptyDirs":   "清理空目录，失败不影响主流程",
	"SetTextDir":       "设置目录",
	"Render":           "TUI 渲染（screen.Render 无返回值；个别 Render 返回 error 的调用点为终端写失败，无补救措施）",
	"SetLang":          "i18n 切语言（无返回值语义；个别返回 bool 的 SetLang 调用点无需处理结果）",
	"Error":            "logx 记日志（写日志失败无补救；个别 Error 返回 error 的调用点已无需再上报）",
	"Call":             "Win32 syscall（imeprobe 里的 windows.LazyProc.Call，SetConsoleMode/ReleaseContext 等错误按惯例忽略）",
}

func main() {
	fset := token.NewFileSet()
	returnsValue := map[string]bool{}
	var files []string

	filepath.WalkDir(".", func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if d != nil && d.IsDir() && strings.HasPrefix(d.Name(), ".") && d.Name() != "." {
				return filepath.SkipDir
			}
			if d != nil && d.IsDir() && (d.Name() == "testdata" || d.Name() == "tools") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		files = append(files, p)
		return nil
	})

	for _, p := range files {
		f, _ := parser.ParseFile(fset, p, nil, 0)
		if f == nil {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			fd, ok := n.(*ast.FuncDecl)
			if !ok || fd.Type.Results == nil || len(fd.Type.Results.List) == 0 {
				return true
			}
			returnsValue[fd.Name.Name] = true
			return true
		})
	}

	type hit struct {
		file string
		line int
		name string
	}
	var hits []hit

	for _, p := range files {
		f, _ := parser.ParseFile(fset, p, nil, 0)
		if f == nil {
			continue
		}
		ast.Inspect(f, func(node ast.Node) bool {
			es, ok := node.(*ast.ExprStmt)
			if !ok {
				return true
			}
			call, ok := es.X.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !returnsValue[sel.Sel.Name] {
				return true
			}
			if _, safe := safeToIgnore[sel.Sel.Name]; safe {
				return true
			}
			pos := fset.Position(call.Pos())
			hits = append(hits, hit{filepath.Base(p), pos.Line, sel.Sel.Name})
			return true
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].file != hits[j].file {
			return hits[i].file < hits[j].file
		}
		return hits[i].line < hits[j].line
	})

	if len(hits) == 0 {
		fmt.Println("  ✓ 未发现可疑的丢弃返回值")
		return
	}
	fmt.Println("  以下调用丢弃了返回值，请确认是否有意为之：")
	for _, h := range hits {
		fmt.Printf("    %s:%d  %s\n", h.file, h.line, h.name)
	}
	fmt.Printf("\n  共 %d 处。确认无误后把它们加进 tools/check-discarded.ps1 的 safeToIgnore。\n", len(hits))
	os.Exit(1)
}
'@ | Set-Content (Join-Path $tmp "main.go") -Encoding utf8

go run ./$([System.IO.Path]::GetFileName($tmp))
$code = $LASTEXITCODE
Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
exit $code
