#!/usr/bin/env pwsh
# 统一门禁：本地一条命令跑完 CI 的全部检查（里程碑 142）
#
# 为什么需要（里程碑 141 的教训）：
# docs/01 规定 loop.go 不超过 500 行，CI 里有对应检查，
# 但**本地门禁里没有**。结果 loop.go 涨到 540 行，超标两个多月没人发现——
# 因为我一直用本地门禁判断"全绿"，而那个绿是假的。
#
# 一条写进 CI 但本地不跑的检查，等于没有检查：
# 写代码的人永远看不到它失败。
#
# 用法：
#   pwsh -File tools\gate.ps1              # 全部（含 e2e，约 2 分钟）
#   pwsh -File tools\gate.ps1 -SkipE2E     # 跳过 e2e（约 1 分钟）

param(
    [switch]$SkipE2E
)

$ErrorActionPreference = "Continue"
$env:GOCACHE = Join-Path $PWD ".gocache"
$env:GOTMPDIR = Join-Path $PWD ".gotmp"

$failures = @()
$step = 0

function Step($name, $block) {
    $script:step++
    Write-Host ""
    Write-Host "[$script:step] $name" -ForegroundColor Cyan
    $sw = [Diagnostics.Stopwatch]::StartNew()
    $ok = & $block
    $sw.Stop()
    $ms = [math]::Round($sw.Elapsed.TotalSeconds, 1)
    if ($ok) {
        Write-Host "    ✓ 通过（${ms}s）" -ForegroundColor Green
    } else {
        Write-Host "    ❌ 失败（${ms}s）" -ForegroundColor Red
        $script:failures += $name
    }
}

# 1. 构建
Step "Build" {
    go build ./... 2>&1 | Select-Object -First 5 | ForEach-Object { Write-Host "    $_" }
    $LASTEXITCODE -eq 0
}

# 2. Vet
Step "Vet" {
    go vet ./... 2>&1 | Select-Object -First 5 | ForEach-Object { Write-Host "    $_" }
    $LASTEXITCODE -eq 0
}

# 3. gofmt（曾累积 39 个未格式化文件而无人发现）
Step "gofmt" {
    $bad = gofmt -l cmd internal tools
    if ($bad) {
        Write-Host "    以下文件未格式化（运行 gofmt -w 修复）：" -ForegroundColor Yellow
        $bad | ForEach-Object { Write-Host "      $_" }
        $false
    } else { $true }
}

# 4. 架构红线：core 不得依赖表现层/配置/工具实现
Step "Architecture redline" {
    $deps = go list -deps ./internal/core 2>$null
    $bad = $deps | Select-String -Pattern 'happy-agent/internal/(tui|cmd|config|perm|policy|tools|repomap|session|pojia|mcp)'
    if ($bad) {
        Write-Host "    VIOLATION: internal/core 依赖了外部包：" -ForegroundColor Yellow
        $bad | ForEach-Object { Write-Host "      $_" }
        $false
    } else { $true }
}

# 5. loop.go 行数上限（与 .github/workflows/ci.yml 保持同一物理总行口径，R-07）
Step "Loop size limit" {
    $lines = (Get-Content internal/core/loop.go).Count
    Write-Host "    loop.go: $lines 行（上限 500）"
    $lines -lt 500
}

# 6. 脚本卫生 + 架构副本
Step "Script hygiene" {
    pwsh -File tools/check-scripts.ps1 2>&1 | ForEach-Object { Write-Host "    $_" }
    $LASTEXITCODE -eq 0
}

# 7. 丢弃返回值检查（里程碑 168）
Step "Discarded-return check" {
    pwsh -File tools/check-discarded.ps1 2>&1 | ForEach-Object { Write-Host "    $_" }
    $LASTEXITCODE -eq 0
}

# 8. 单元测试
Step "Test" {
    $out = go test ./... -count=1 -timeout 300s 2>&1 | Out-String
    $code = $LASTEXITCODE
    if ($code -ne 0) {
        ($out -split "`n" | Select-String -Pattern '^FAIL|--- FAIL' | Select-Object -First 10) |
            ForEach-Object { Write-Host "    $($_.Line.Trim())" }
        Write-Host "    go test 退出码: $code（以退出码为准，输出仅用于诊断）"
        $false
    } else {
        $pass = ($out -split "`n" | Select-String -Pattern '^(ok|\?)' | Measure-Object).Count
        Write-Host "    $pass 个包通过"
        $true
    }
}

# 8. e2e（CI 里没有单独这一步，但这是本地最重要的补充）
if (-not $SkipE2E) {
    Step "e2e" {
        go build -o happy.exe ./cmd/happy 2>&1 | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Host "    构建 happy.exe 失败"
            return $false
        }
        $out = go test -tags e2e ./cmd/happy -count=1 -timeout 400s 2>&1 | Out-String
        $code = $LASTEXITCODE
        Remove-Item happy.exe -ErrorAction SilentlyContinue
        if ($code -ne 0) {
            ($out -split "`n" | Select-String -Pattern '^--- FAIL' | Select-Object -First 5) |
                ForEach-Object { Write-Host "    $($_.Line.Trim())" }
            Write-Host "    e2e go test 退出码: $code（以退出码为准，输出仅用于诊断）"
            $false
        } else { $true }
    }
}

# 汇总
Write-Host ""
Write-Host "════════════════════════════════════════" -ForegroundColor Cyan
if ($failures.Count -eq 0) {
    Write-Host "  ✅ 全部 $step 项通过" -ForegroundColor Green
    exit 0
}
Write-Host "  ❌ $($failures.Count) 项失败：" -ForegroundColor Red
$failures | ForEach-Object { Write-Host "     - $_" }
exit 1
