#!/usr/bin/env pwsh
# 批量任务质量统计：每个任务独立跑，用客观标准判断成功与否

$ErrorActionPreference = "Continue"
$root = $PWD.Path
$happy = Join-Path $root "happy.exe"
$homeDir = Join-Path $root ".happy-batch"
$env:HAPPY_HOME = $homeDir
$env:NO_COLOR = "1"

$results = @()

function Run-Task {
    param($Name, $Prompt, $Verify, $VerifyDesc)

    $ws = Join-Path $root ".batch-ws"
    Remove-Item -Recurse -Force $ws -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Force -Path $ws | Out-Null

    # 按任务预置初始文件
    switch ($Name) {
        "修改已有文件"   { Set-Content (Join-Path $ws "config.txt") "HOST=localhost`nPORT=8080" -Encoding utf8 }
        "删除文件"       { Set-Content (Join-Path $ws "remove_me.txt") "delete me" -Encoding utf8 }
        "追加内容"       { Set-Content (Join-Path $ws "log.txt") "BEGIN`nline1" -Encoding utf8 }
        "重命名"         { Set-Content (Join-Path $ws "old.txt") "content" -Encoding utf8 }
        "修复语法错误"   { Set-Content (Join-Path $ws "broken.py") "def f(:`n    print(1)`n" -Encoding utf8 }
        "查找并报告"     { Set-Content (Join-Path $ws "data.txt") ((1..42) -join "`n") -Encoding utf8 }
        "多步组合"       { Set-Content (Join-Path $ws "input.txt") "alpha`nbeta" -Encoding utf8 }
    }

    $sw = [Diagnostics.Stopwatch]::StartNew()
    $out = & $happy --workspace $ws --yolo $Prompt 2>&1 | Out-String
    $sw.Stop()

    $ok = & $Verify $ws $out
    $script:results += [PSCustomObject]@{
        Task = $Name
        Pass = $ok
        Sec  = [math]::Round($sw.Elapsed.TotalSeconds, 1)
        Note = if ($ok) { "" } else { $VerifyDesc }
    }
    Write-Host ("  {0,-28} {1,-6} {2,6}s" -f $Name, $(if ($ok) { "PASS" } else { "FAIL" }), [math]::Round($sw.Elapsed.TotalSeconds, 1))
}

Write-Host "=== 批量任务质量统计 ==="

Run-Task "创建单文件" "创建 hello.py 打印 hello" {
    param($ws, $out)
    $p = Join-Path $ws "hello.py"
    (Test-Path $p) -and ((Get-Content $p -Raw) -match 'print')
} "hello.py 未创建或无 print"

Run-Task "创建多文件" "创建 a.py b.py c.py，每个打印自己的文件名" {
    param($ws, $out)
    $ok = $true
    foreach ($f in @("a.py", "b.py", "c.py")) {
        if (-not (Test-Path (Join-Path $ws $f))) { $ok = $false }
    }
    $ok
} "有文件未创建"

Run-Task "修改已有文件" "把 config.txt 里的 PORT=8080 改成 PORT=9090" {
    param($ws, $out)
    $ok = $false
    $c = Get-Content (Join-Path $ws "config.txt") -Raw -ErrorAction SilentlyContinue
    $c -match 'PORT=9090'
} "PORT 未改成 9090"

Run-Task "删除文件" "删除 remove_me.txt" {
    param($ws, $out)
    -not (Test-Path (Join-Path $ws "remove_me.txt"))
} "remove_me.txt 仍存在"

Run-Task "追加内容" "在 log.txt 末尾追加一行 END" {
    param($ws, $out)
    $c = Get-Content (Join-Path $ws "log.txt") -Raw -ErrorAction SilentlyContinue
    ($c -match 'END') -and ($c -match 'BEGIN')
} "log.txt 未正确追加"

Run-Task "重命名" "把 old.txt 改名成 new.txt" {
    param($ws, $out)
    (Test-Path (Join-Path $ws "new.txt")) -and (-not (Test-Path (Join-Path $ws "old.txt")))
} "重命名未完成"

Run-Task "创建目录结构" "创建 src/utils/helper.py，内容是一个空函数" {
    param($ws, $out)
    Test-Path (Join-Path $ws "src/utils/helper.py")
} "嵌套目录未创建"

Run-Task "修复语法错误" "修复 broken.py 里的语法错误，让它能通过 python 语法检查" {
    param($ws, $out)
    $p = Join-Path $ws "broken.py"
    if (-not (Test-Path $p)) { return $false }
    $r = & python -c "import ast,sys; ast.parse(open(r'$p',encoding='utf-8').read())" 2>&1
    $LASTEXITCODE -eq 0
} "broken.py 仍有语法错误"

Run-Task "查找并报告" "统计 data.txt 有多少行，把数字写到 count.txt" {
    param($ws, $out)
    $c = Get-Content (Join-Path $ws "count.txt") -Raw -ErrorAction SilentlyContinue
    $c -match '\b42\b'
} "count.txt 内容不是 42"

Run-Task "多步组合" "读取 input.txt，把每行转成大写，写到 output.txt" {
    param($ws, $out)
    $c = Get-Content (Join-Path $ws "output.txt") -Raw -ErrorAction SilentlyContinue
    ($c -match 'ALPHA') -and ($c -match 'BETA')
} "output.txt 内容不是大写"

Write-Host ""
$pass = ($results | Where-Object { $_.Pass }).Count
$total = $results.Count
$avg = [math]::Round(($results | Measure-Object Sec -Average).Average, 1)
Write-Host "=== 结果: $pass/$total 通过, 平均 $avg 秒 ==="
$results | Where-Object { -not $_.Pass } | ForEach-Object { "  失败: $($_.Task) — $($_.Note)" }
