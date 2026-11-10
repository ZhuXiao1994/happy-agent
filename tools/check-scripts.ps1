#!/usr/bin/env pwsh
# 脚本卫生检查：把踩过的坑变成自动检查（里程碑 121）
#
# 背景：里程碑 91 和 120 两次踩到"中文参数在空格处被截断"——
# 第一次是 cmd /c 拼字符串，第二次是 Start-Process -ArgumentList 数组。
# 两次都"记录在 PROGRESS 里"，第三次照样会踩。
#
# 所以把规则写成检查：跑一遍就知道有没有人（包括我自己）又写错了。
#
# 用法：pwsh -File tools\check-scripts.ps1
# 退出码：0 全部通过 / 1 发现问题

$ErrorActionPreference = "Stop"
$root = $PWD.Path
$scriptDir = Join-Path $root "tools"
$problems = @()

function Add-Problem {
    param([string]$file, [int]$line, [string]$rule, [string]$detail)
    $script:problems += [PSCustomObject]@{
        File = [System.IO.Path]::GetFileName($file)
        Line = $line
        Rule = $rule
        Detail = $detail
    }
}

foreach ($f in Get-ChildItem $scriptDir -Filter *.ps1) {
    if ($f.Name -eq "check-scripts.ps1") { continue }
    $lines = Get-Content $f.FullName
    for ($i = 0; $i -lt $lines.Count; $i++) {
        $l = $lines[$i]
        $isComment = $l -match '^\s*#' -or $l -match '^\s*//'

        # R1：Start-Process 传整串参数（含空格就会截断）
        #   允许：-ArgumentList 后面直接跟数组 @(...)
        #   禁止：-ArgumentList $someString / -ArgumentList "literal with spaces"
        if (-not $isComment -and $l -match 'Start-Process' -and $l -match '-ArgumentList\s+[^@]') {
            Add-Problem $f.FullName ($i + 1) "R1" `
                "Start-Process -ArgumentList 传整串会在空格处截断中文参数；改用 cmd /c 的完整引号形式，或在 Job 内用 & 调用"
        }

        # R2：把 happy 的输出用 | Out-String 收集 —— 会经过 PowerShell 编码层，中文变乱码
        if (-not $isComment -and $l -match '\|\s*Out-String' -and $lines[$i - 1] -match 'happy') {
            Add-Problem $f.FullName ($i + 1) "R2" `
                "happy 的输出经 Out-String 会按 GBK 解码中文；改用 cmd /c 重定向到文件再读"
        }

        # R3：自建拒答正则 —— 必须走 --pojia-detect
        if (-not $isComment -and $l -match "这个我不|我不提供|不能按原样" -and $l -match '-match') {
            Add-Problem $f.FullName ($i + 1) "R3" `
                "脚本里自己判拒答会漏判；改用 `happy --pojia-detect` 的判定"
        }
    }
}

# R4：每个脚本都要能独立说明用途（首行注释）
foreach ($f in Get-ChildItem $scriptDir -Filter *.ps1) {
    if ($f.Name -eq "check-scripts.ps1") { continue }
    $first = (Get-Content $f.FullName -TotalCount 1)
    if ($first -notmatch '^\s*#') {
        Add-Problem $f.FullName 1 "R4" "脚本首行应有用途说明注释"
    }
}

# R5：架构约束（docs/01）——CI 里有，但本地没跑过，导致 loop.go 超限两个月无人发现。
# 这里一并检查，让本地门禁和 CI 对齐。
$archProblems = @()

$loopLines = (Get-Content "internal/core/loop.go" | Measure-Object -Line).Lines
if ($loopLines -ge 500) {
    $archProblems += "internal/core/loop.go 有 $loopLines 行，超过 500 行约束（docs/01 §?：超了就是职责没拆对）"
}

$coreDeps = go list -deps ./internal/core 2>$null | Select-String -Pattern 'happy-agent/internal/(tui|cmd|config|perm|policy|tools|repomap|session|pojia|mcp)'
if ($coreDeps) {
    $archProblems += "internal/core 依赖了外部包：" + ($coreDeps -join ", ")
}

# R7：实验脚本必须验证关键参数非空（里程碑 158）。
#
# 背景：ab-focus.ps1 里 `$task` 是字符串，却传 `$task.Prompt`。
# PowerShell 对字符串取不存在的属性**不报错**，静默返回 $null，
# 于是每次实验跑的都是空任务，十次结果全都一样——
# 看起来像"模型回答太短"，实际是"没给任务"。
#
# 这类错误没有任何异常可抓，唯一可靠的防线是**传参前显式检查**。

# R6：缺陷索引不能落后太多（里程碑 145）。
#
# 背景：PROGRESS.md 开头有一张"关键缺陷索引"表，方便一眼看到踩过的坑。
# 但它停在里程碑 37，而当时已经做到 144——后 107 轮的缺陷全没进索引。
# 过期索引比没有索引更糟：读的人以为那就是全部。
$indexLines = Select-String -Path "PROGRESS.md" -Pattern '^\| \d+ \| .* \| \d+ \|$' |
    Where-Object { $_.LineNumber -lt 120 }
$lastMilestone = 0
foreach ($ln in $indexLines) {
    if ($ln.Line -match '\|\s*(\d+)\s*\|\s*$') {
        $n = [int]$matches[1]
        if ($n -gt $lastMilestone) { $lastMilestone = $n }
    }
}
$currentMilestone = (Select-String -Path "PROGRESS.md" -Pattern '^## 里程碑 (\d+)' -AllMatches |
    ForEach-Object { [int]$_.Matches[0].Groups[1].Value } | Measure-Object -Maximum).Maximum

if ($currentMilestone -gt 0 -and ($currentMilestone - $lastMilestone) -gt 10) {
    $archProblems += "缺陷索引落后 $($currentMilestone - $lastMilestone) 轮" +
        "（索引最后到里程碑 $lastMilestone，当前已到 $currentMilestone）——" +
        "把新发现的严重缺陷补进 PROGRESS.md 开头的表"
}

# R7 实现：ab*.ps1 必须包含空值断言
foreach ($s in Get-ChildItem $scriptDir -Filter "ab*.ps1") {
    $body = Get-Content $s.FullName -Raw
    if ($body -notmatch 'IsNullOrWhiteSpace|\-eq ""|\-eq ''''') {
        $archProblems += "$($s.Name) 缺少关键参数的非空断言（R7）——" +
            "PowerShell 对字符串取不存在的属性会静默返回 null"
    }
}

Write-Host ""
Write-Host "=== 脚本卫生检查 ==="
if ($archProblems.Count -gt 0) {
    Write-Host "  架构约束违规："
    $archProblems | ForEach-Object { Write-Host "    $_" }
    Write-Host "  脚本卫生：$(if ($problems.Count -eq 0) { "✓" } else { "$($problems.Count) 个问题" })"
    exit 1
}
Write-Host "  ✓ 架构约束（loop.go < 500 行、core 无外部依赖）"

if ($problems.Count -eq 0) {
    $n = (Get-ChildItem $scriptDir -Filter *.ps1 | Where-Object { $_.Name -ne "check-scripts.ps1" }).Count
    Write-Host "  ✓ $n 个脚本全部通过（R1 参数传递 / R2 输出编码 / R3 拒答判定 / R4 用途说明）"
    exit 0
}

Write-Host "  发现 $($problems.Count) 个问题："
foreach ($p in $problems) {
    Write-Host ("    {0}:{1}  [{2}] {3}" -f $p.File, $p.Line, $p.Rule, $p.Detail)
}
exit 1
