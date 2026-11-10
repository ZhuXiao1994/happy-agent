#!/usr/bin/env pwsh
# 变异测试工具：验证"测试真的能发现这个 bug 吗"（里程碑 129）
#
# 背景：里程碑 108/126/127 三次发现"永远通过的测试"——
#   1. 只 t.Logf 不 t.Error（没有断言）
#   2. 有断言但用例不进分支（TestDetectHardStopExempt）
#   3. 断言在错误的层面（resume_ctx_test 测了写盘没测恢复）
#
# 判断测试有效性的唯一办法是让它失败一次。"跑通了"从来不是证据。
#
# 用法：
#   pwsh -File tools\mutation.ps1 -File internal\perm\readonly.go `
#        -Old "return IsReadOnlyCommand(s)" -New "return true" `
#        -Test ./internal/perm/
#
# 它会：
#   1. 检查 git 工作区是否干净（不干净就拒绝，避免把未提交改动一起还原）
#   2. 应用变异
#   3. 跑测试
#   4. 无论结果如何，用 git checkout 还原
#   5. 规范化行尾并确认工作区回到干净状态

param(
    [Parameter(Mandatory = $true)][string]$File,
    [Parameter(Mandatory = $true)][string]$Old,
    [Parameter(Mandatory = $true)][string]$New,
    [Parameter(Mandatory = $true)][string]$Test,
    [string]$Name = "mutation",
    [int]$TimeoutSec = 300
)

$ErrorActionPreference = "Stop"
$env:GOCACHE = Join-Path $PWD ".gocache"
$env:GOTMPDIR = Join-Path $PWD ".gotmp"

# 1. 工作区必须干净
$dirty = git status --porcelain
if ($dirty) {
    Write-Host "❌ 工作区不干净，拒绝执行（还原会连带丢掉未提交改动）：" -ForegroundColor Red
    $dirty | ForEach-Object { Write-Host "    $_" }
    exit 2
}

if (-not (Test-Path $File)) {
    Write-Host "❌ 文件不存在: $File" -ForegroundColor Red
    exit 2
}

# 2. 应用变异（必须真的匹配上，否则变异无效）
$content = Get-Content $File -Raw
if (-not $content.Contains($Old)) {
    Write-Host "❌ 变异片段未在文件中找到——变异无效，什么都没测到" -ForegroundColor Red
    Write-Host "   片段: $Old"
    exit 2
}
$mutated = $content.Replace($Old, $New)
Set-Content $File -Value $mutated -NoNewline -Encoding utf8

Write-Host "=== 变异 [$Name] ==="
Write-Host "  文件: $File"
Write-Host "  测试: $Test"

$exitCode = 3
try {
    # 3. 先确认能编译（编译失败不算捕获）
    go build ./... 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Write-Host "  ⚠️  变异导致编译失败——这不是有效验证（编译器帮的忙，不是测试）" -ForegroundColor Yellow
        exit 3
    }

    # 4. 跑测试
    $out = go test $Test -count=1 -timeout "${TimeoutSec}s" 2>&1 | Out-String
    if ($out -match 'FAIL|panic|fatal error') {
        Write-Host "  ✅ 捕获 —— 测试确实能发现这个 bug" -ForegroundColor Green
        ($out -split "`n" | Select-String -Pattern '--- FAIL|panic:|fatal error' |
            Select-Object -First 5) | ForEach-Object { Write-Host "     $($_.Line.Trim())" }
        $exitCode = 0
    } else {
        Write-Host "  ❌ 未捕获 —— 测试对这个 bug 是盲的" -ForegroundColor Red
        $exitCode = 1
    }
} finally {
    # 5. 无论成败都还原
    git checkout -- $File
    gofmt -w cmd internal tools 2>$null
    $after = git status --porcelain
    if ($after) {
        Write-Host "  ⚠️  还原后工作区仍有改动：" -ForegroundColor Yellow
        $after | ForEach-Object { Write-Host "     $_" }
    } else {
        Write-Host "  已还原，工作区干净" -ForegroundColor DarkGray
    }
}

exit $exitCode
