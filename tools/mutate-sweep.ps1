#!/usr/bin/env pwsh
# 批量变异扫描：每个包挑关键函数，统一跑一遍（里程碑 130）
#
# 目的：得到一张"哪些函数真的有测试保护"的整体图，
# 而不是逐个手工试。工具见 tools/mutation.ps1。
#
# 用法：pwsh -File tools\mutate-sweep.ps1
# 退出码：0 全部被捕获 / 1 有未捕获项

$ErrorActionPreference = "Stop"

if (git status --porcelain) {
    Write-Host "❌ 工作区不干净，拒绝执行" -ForegroundColor Red
    exit 2
}

# 每一项：包路径、文件、函数签名片段、变异后的样子、说明
$cases = @(
    @{ Pkg = "config"; File = "internal/config/config.go"
       Old = "func Merge("
       New = "func MergeForMutation("          # 改名 → 调用方编译失败，属于无效变异，跳过
       Skip = $true },

    @{ Pkg = "core"; File = "internal/core/compact.go"
       Old = "func (c *Compactor) NeedsCompact("
       New = "func (c *Compactor) NeedsCompactForTest("
       Skip = $true },

    @{ Pkg = "core"; File = "internal/core/goal.go"
       Old = "func StripGoalCheck(text string) string {"
       New = "func StripGoalCheck(text string) string {
	return text
}"
       Desc = "StripGoalCheck 原样返回（goal_check 会泄漏给用户）" },

    @{ Pkg = "perm"; File = "internal/perm/guard.go"
       Old = "	if isSystemProtected(abs) {"
       New = "	if false {"
       Desc = "去掉系统目录保护（C:\\Windows 可写）" },

    @{ Pkg = "pojia"; File = "internal/pojia/guard.go"
       Old = "	if utf8.RuneCountInString(body) < 8 {"
       New = "	if false {"
       Desc = "去掉最短长度门槛（G3）" },

    @{ Pkg = "policy"; File = "internal/policy/hook.go"
       Old = "	if isForeignTool(name) {"
       New = "	if false {"
       Desc = "MCP 工具不再需要确认" },

    @{ Pkg = "repomap"; File = "internal/repomap/map.go"
       Old = "		if skipDirs[d.Name()] {"
       New = "		if false {"
       Desc = "不跳过 node_modules/.git 等目录" },

    @{ Pkg = "session"; File = "internal/session/snapshot.go"
       Old = "	if r, err := filepath.EvalSymlinks(target); err == nil {"
       New = "	if r, err := filepath.EvalSymlinks(target); err == nil && false {"
       Desc = "不做符号链接解析（junction 逃逸会回来）" },

    @{ Pkg = "tools"; File = "internal/tools/bash.go"
       Old = "	if remain <= 0 {"
       New = "	if false {"
       Desc = "输出上限失效（cappedBuffer 不截断）" },

    @{ Pkg = "tui"; File = "internal/tui/repl.go"
       Old = "		} else if arg != `"plan`" && arg != `"default`" && arg != `"yolo`" && arg != `"goal`" {"
       New = "		} else if false {"
       Desc = "非法模式名不再被拒绝" }
)

$results = @()
foreach ($c in $cases) {
    if ($c.Skip) {
        $results += [PSCustomObject]@{ Pkg = $c.Pkg; Result = "跳过"; Detail = "改名类变异会让调用方编译失败，不是有效验证" }
        continue
    }
    Write-Host ""
    Write-Host "──────── [$($c.Pkg)] $($c.Desc)" -ForegroundColor Cyan
    $out = pwsh -File tools/mutation.ps1 -File $c.File -Old $c.Old -New $c.New `
        -Test "./internal/$($c.Pkg)/" -Name $c.Pkg 2>&1 | Out-String
    $code = $LASTEXITCODE

    $result = switch ($code) {
        0 { "✅ 捕获" }
        1 { "❌ 未捕获" }
        default { "⚠️ 无效" }
    }
    Write-Host "  → $result"
    $results += [PSCustomObject]@{ Pkg = $c.Pkg; Result = $result; Detail = $c.Desc }
}

Write-Host ""
Write-Host "=== 批量变异扫描汇总 ===" -ForegroundColor Cyan
$results | Format-Table -AutoSize | Out-String | Write-Host

$uncaught = ($results | Where-Object { $_.Result -eq "❌ 未捕获" }).Count
if ($uncaught -gt 0) {
    Write-Host "❌ $uncaught 处未被捕获" -ForegroundColor Red
    exit 1
}
Write-Host "✅ 全部被捕获（跳过的见上表）" -ForegroundColor Green
