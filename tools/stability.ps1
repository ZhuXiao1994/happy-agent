#!/usr/bin/env pwsh
# 稳定性测试：同一任务重复跑多次，观察成功率和耗时波动

$ErrorActionPreference = "Continue"
$root = $PWD.Path
$happy = Join-Path $root "happy.exe"
$env:HAPPY_HOME = Join-Path $root ".happy-stab"
$env:NO_COLOR = "1"

# 脚本自己准备配置：否则用户清理目录后就跑不起来了
if (-not (Test-Path $env:HAPPY_HOME)) {
    New-Item -ItemType Directory -Force -Path $env:HAPPY_HOME | Out-Null
}
$cfgPath = Join-Path $env:HAPPY_HOME "config.toml"
if (-not (Test-Path $cfgPath)) {
    $userCfg = Join-Path $HOME ".happy/config.toml"
    if (Test-Path $userCfg) {
        Copy-Item $userCfg $cfgPath -Force
    } else {
        throw "找不到配置：$userCfg 不存在，请先配置 API key"
    }
}

$runs = 5
$tasks = @(
    @{
        Name   = "重构一个函数"
        Prompt = "把 main.py 里的 process(data) 函数拆成两个小函数：validate(data) 和 transform(data)，保持行为不变"
        Setup  = {
            param($ws)
            @'
def process(data):
    """处理数据"""
    if not data:
        return None
    if not isinstance(data, list):
        return None
    return [x.upper() for x in data if isinstance(x, str)]

print(process(["a", "b"]))
'@ | Set-Content (Join-Path $ws "main.py") -Encoding utf8
        }
        Verify = {
            param($ws)
            $c = Get-Content (Join-Path $ws "main.py") -Raw -ErrorAction SilentlyContinue
            if (-not $c) { return $false }
            ($c -match 'def validate') -and ($c -match 'def transform') -and ($c -match 'def process')
        }
    },
    @{
        Name   = "加错误处理"
        Prompt = "给 read_config(path) 函数加错误处理：文件不存在时返回空字典而不是崩溃"
        Setup  = {
            param($ws)
            @'
def read_config(path):
    import json
    with open(path) as f:
        return json.load(f)
'@ | Set-Content (Join-Path $ws "cfg.py") -Encoding utf8
        }
        Verify = {
            param($ws)
            $c = Get-Content (Join-Path $ws "cfg.py") -Raw -ErrorAction SilentlyContinue
            if (-not $c) { return $false }
            ($c -match 'try:') -and (($c -match 'FileNotFoundError') -or ($c -match 'except'))
        }
    },
    @{
        Name   = "修 bug"
        Prompt = "fix.py 里的 count_words 函数算错了，它把空字符串也计入了。请修复并说明问题所在"
        Setup  = {
            param($ws)
            @'
def count_words(text):
    words = text.split(" ")
    return len(words)
'@ | Set-Content (Join-Path $ws "fix.py") -Encoding utf8
        }
        Verify = {
            param($ws)
            $c = Get-Content (Join-Path $ws "fix.py") -Raw -ErrorAction SilentlyContinue
            if (-not $c) { return $false }
            # 必须过滤空串
            ($c -match 'if\s+\w+\s*(and|!=)') -or ($c -match 'split\(\)') -or ($c -match 'strip')
        }
    }
)

$all = @()

foreach ($task in $tasks) {
    Write-Host ""
    Write-Host "=== $($task.Name) ==="
    $times = @()
    $calls = @()
    $ok = 0

    for ($i = 1; $i -le $runs; $i++) {
        $ws = Join-Path $root ".stab-ws"
        Remove-Item -Recurse -Force $ws -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force -Path $ws | Out-Null
        & $task.Setup $ws

        $sw = [Diagnostics.Stopwatch]::StartNew()
        $out = & $happy --workspace $ws --yolo $task.Prompt 2>&1 | Out-String
        $sw.Stop()
        $sec = [math]::Round($sw.Elapsed.TotalSeconds, 1)
        $times += $sec

        $passed = & $task.Verify $ws
        if ($passed) { $ok++ }

        # 从会话记录读工具调用次数
        $sess = Get-ChildItem $env:HAPPY_HOME -Recurse -Filter "*.jsonl" -ErrorAction SilentlyContinue |
            Sort-Object LastWriteTime -Descending | Select-Object -First 1
        $tc = 0
        if ($sess) {
            $raw = Get-Content $sess.FullName -Raw
            $tc = ([regex]::Matches($raw, '"t":"tool_call"')).Count
        }
        $calls += $tc

        Write-Host ("  第{0}次: {1,-5} {2,6}s  {3,2} 次工具调用" -f $i, $(if ($passed) { "PASS" } else { "FAIL" }), $sec, $tc)
    }

    $avgT = [math]::Round(($times | Measure-Object -Average).Average, 1)
    $maxT = ($times | Measure-Object -Maximum).Maximum
    $minT = ($times | Measure-Object -Minimum).Minimum
    $avgC = [math]::Round(($calls | Measure-Object -Average).Average, 1)

    Write-Host ("  小计: {0}/{1} 通过, 耗时 {2}s(均) {3}-{4}s(范围), 调用 {5} 次(均)" -f `
            $ok, $runs, $avgT, $minT, $maxT, $avgC)

    $all += [PSCustomObject]@{
        Task = $task.Name; Pass = $ok; Total = $runs
        AvgT = $avgT; MinT = $minT; MaxT = $maxT; AvgC = $avgC
    }
}

Write-Host ""
Write-Host "=== 汇总 ==="
$totalPass = ($all | Measure-Object Pass -Sum).Sum
$totalRuns = ($all | Measure-Object Total -Sum).Sum
Write-Host "  总通过率: $totalPass/$totalRuns"
foreach ($r in $all) {
    $spread = if ($r.MinT -gt 0) { [math]::Round($r.MaxT / $r.MinT, 1) } else { 0 }
    Write-Host ("  {0,-16} {1}/{2}  耗时 {3}-{4}s (波动 {5}x)  调用 {6} 次" -f `
            $r.Task, $r.Pass, $r.Total, $r.MinT, $r.MaxT, $spread, $r.AvgC)
}
