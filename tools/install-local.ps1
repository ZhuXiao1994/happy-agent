#!/usr/bin/env pwsh
# 本地双产物打包安装脚本：同时产出 build\happy.exe 与 %USERPROFILE%\.local\bin\happy.exe，
# 并在 Windows 上将完整性级别设为 Medium，避免继承沙箱目录的 Low Mandatory Level。
#
# 用法（请在普通用户终端执行，不要在 IDE 低完整性沙箱中执行）：
#   pwsh -File tools\install-local.ps1
#   pwsh -File tools\install-local.ps1 -InstallDir "D:\bin"
#   pwsh -File tools\install-local.ps1 -SkipBuildCopy

param(
    [string]$InstallDir = (Join-Path $env:USERPROFILE ".local\bin"),
    [switch]$SkipBuildCopy
)

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $repoRoot
try {
    $env:GOCACHE = Join-Path $repoRoot ".gocache"
    $env:GOTMPDIR = Join-Path $repoRoot ".gotmp"

    $exeName = if ($IsWindows -or $env:OS -eq "Windows_NT") { "happy.exe" } else { "happy" }
    $buildExe = Join-Path $repoRoot (Join-Path "build" $exeName)
    $installExe = Join-Path $InstallDir $exeName
    $onWindows = $IsWindows -or $env:OS -eq "Windows_NT"

    function Set-MediumIntegrity([string]$path) {
        if (-not $onWindows -or -not (Test-Path $path)) { return $true }
        & icacls $path /setintegritylevel medium | Out-Null
        if ($LASTEXITCODE -ne 0) {
            Write-Warning "无法为 $path 设置 Medium 完整性（可能当前终端仍处于低完整性沙箱，请在普通终端执行）。"
            return $false
        }
        $acl = & icacls $path 2>&1 | Out-String
        if ($acl -match 'Low Mandatory Level') {
            Write-Warning "$path 仍带 Low Mandatory Level 标签，请在普通终端重新执行：icacls `"$path`" /setintegritylevel medium"
            return $false
        }
        return $true
    }

    if (-not $SkipBuildCopy) {
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $buildExe) | Out-Null
        Write-Host "[1/2] 构建 $buildExe ..."
        & go build -o $buildExe ./cmd/happy
        if ($LASTEXITCODE -ne 0) {
            throw "go build 到 $buildExe 失败（退出码 $LASTEXITCODE）"
        }
        $okBuild = Set-MediumIntegrity $buildExe
        $bi = Get-Item $buildExe
        Write-Host ("  ✓ {0} ({1:N0} bytes, {2}, medium={3})" -f $bi.FullName, $bi.Length, $bi.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss"), $okBuild)
    }

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    Write-Host "[2/2] 安装 $installExe ..."
    # 直接构建到目标目录，避免复制低完整性文件的扩展属性/完整性标签。
    & go build -o $installExe ./cmd/happy
    if ($LASTEXITCODE -ne 0) {
        throw "go build 到 $installExe 失败（退出码 $LASTEXITCODE；若文件被占用请先退出正在运行的 happy 进程，或在普通终端执行）"
    }
    $okInstall = Set-MediumIntegrity $installExe
    $ii = Get-Item $installExe
    Write-Host ("  ✓ {0} ({1:N0} bytes, {2}, medium={3})" -f $ii.FullName, $ii.Length, $ii.LastWriteTime.ToString("yyyy-MM-dd HH:mm:ss"), $okInstall)

    if ($onWindows) {
        $hits = @(& where.exe happy 2>$null)
        Write-Host ""
        if ($hits.Count -gt 0) {
            $first = $hits[0].Trim()
            Write-Host "PATH 命中顺序首条：$first"
            if ($first.ToLower() -ne $installExe.ToLower()) {
                Write-Warning "当前 happy 命令未优先指向 $installExe。请在用户 PATH 中将 $InstallDir 移到 build 目录之前，或移除 build 目录。"
            } else {
                Write-Host "✓ happy 命令已优先指向非沙箱本地目录。"
            }
        } else {
            Write-Warning "当前 PATH 中未找到 happy。请将 $InstallDir 加入用户 PATH。"
        }
    }
} finally {
    Pop-Location
}
