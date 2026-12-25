#Requires -Version 5.1
<#
.SYNOPSIS
    观影(GYING) 可用地址检测器：DoH 取真实 IP -> 绕过被污染的本地 DNS -> 逐个探活。

.DESCRIPTION
    观影站点定期换域名，且域名在国内被 DNS 污染（本机解析会拿到 28.0.0.x 假 IP）。
    本脚本：
      1. 用 DoH（阿里 / DNSPod / Cloudflare，自动降级）查真实 A 记录，递归跟 CNAME；
      2. 逐字节数探测 http:80 与 https:443，拿到状态码；
      3. 打印判定表，可选打印 hosts 片段 / 直接写入 hosts（需管理员）。

.PARAMETER DryRun
    不发起任何网络请求，只打印将要检测的地址清单（用于自检脚本本身）。

.PARAMETER ShowHosts
    打印 hosts 片段（不写入）。

.PARAMETER WriteHosts
    把解析结果写入 %SystemRoot%\System32\drivers\etc\hosts（需管理员），并自动备份。

.PARAMETER TimeoutSec
    单次探测超时秒数，默认 12。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\tools\check-gying.ps1

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\tools\check-gying.ps1 -WriteHosts
#>
[CmdletBinding()]
param(
    [switch]$DryRun,
    [switch]$ShowHosts,
    [switch]$WriteHosts,
    [int]$TimeoutSec = 12,
    [string]$OverrideIp = ''
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Continue'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

# ---------------------------------------------------------------- 候选地址表
# 中文域名 -> 由 IdnMapping 现场转 punycode，避免手写 xn-- 出错
$Sites = @(
    @{ Name = '教父.com';         Role = '主站' }
    @{ Name = '肖申克的救赎.com'; Role = '主站' }
    @{ Name = '盗梦空间.com';     Role = '主站' }
    @{ Name = '星际穿越.com';     Role = '主站' }
    @{ Name = '楚门的世界.com';   Role = '主站' }
    @{ Name = '挂了.com';         Role = '地址发布页' }
)

$Legacy = @(
    'gyg.la', 'gying.net', 'gying.in', 'gying.page',
    'gying.org', 'gying.si', 'gyg.si', 'gying.top', 'gying.com'
)

# ---------------------------------------------------------------- 工具函数
$script:Idn = New-Object System.Globalization.IdnMapping

function ConvertTo-AsciiHost {
    param([string]$UnicodeHost)
    try { $script:Idn.GetAscii($UnicodeHost) } catch { $UnicodeHost }
}

$script:DohEndpoints = @(
    @{ Url = 'https://dns.alidns.com/resolve?name={0}&type=A'; Header = @{} }
    @{ Url = 'https://doh.pub/dns-query?name={0}&type=A';    Header = @{ 'Accept' = 'application/dns-json' } }
    @{ Url = 'https://cloudflare-dns.com/dns-query?name={0}&type=A'; Header = @{ 'Accept' = 'application/dns-json' } }
    @{ Url = 'https://dns.google/resolve?name={0}&type=A';   Header = @{} }
)

function Resolve-ByDoh {
    <# 返回 @{ Ip = 'x.x.x.x'; Via = 'dns.alidns.com'; Cname = '...' } 或 $null #>
    param([string]$HostName, [int]$Depth = 0)

    if ($Depth -gt 4) { return $null }

    foreach ($ep in $script:DohEndpoints) {
        $url = ($ep.Url -f $HostName)
        try {
            $resp = Invoke-RestMethod -Uri $url -Headers $ep.Header -TimeoutSec 8 `
                                      -UserAgent 'Mozilla/5.0 check-gying' -ErrorAction Stop
        } catch { continue }

        if (-not $resp.Answer) { continue }

        $a = $resp.Answer | Where-Object { $_.type -eq 1 } | Select-Object -First 1
        if ($a) {
            $via = ([uri]$ep.Url).Host
            return [pscustomobject]@{ Ip = $a.data; Via = $via; Cname = $null }
        }

        $c = $resp.Answer | Where-Object { $_.type -eq 5 } | Select-Object -First 1
        if ($c) {
            $next = Resolve-ByDoh -HostName $c.data.TrimEnd('.') -Depth ($Depth + 1)
            if ($next) {
                return [pscustomobject]@{ Ip = $next.Ip; Via = $next.Via; Cname = $c.data.TrimEnd('.') }
            }
        }
    }
    return $null
}

function Resolve-BySystemDns {
    param([string]$HostName)
    try {
        $addrs = [System.Net.Dns]::GetHostAddresses($HostName)
        $v4 = $addrs | Where-Object { $_.AddressFamily -eq 'InterNetwork' } | Select-Object -First 1
        if ($v4) { return $v4.IPAddressToString }
    } catch { }
    return $null
}

function Test-DnsPoisoned {
    <# GFW 污染特征：落在 28.0.0.0/8 或 2001:2::/32 这段保留/伪造地址 #>
    param([string]$Ip)
    if (-not $Ip) { return $false }
    return ($Ip -match '^28\.0\.0\.\d+$')
}

function Invoke-Probe {
    <# 用 curl --resolve 钉住真实 IP，彻底绕开被污染的系统 DNS #>
    param(
        [string]$HostName,
        [string]$Ip,
        [int]$Port
    )

    if (-not (Get-Command curl.exe -ErrorAction SilentlyContinue)) {
        return [pscustomobject]@{ Code = 'NOCURL'; Ms = 0; Note = '缺少 curl.exe' }
    }

    $scheme = if ($Port -eq 443) { 'https' } else { 'http' }
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $raw = & curl.exe -s -m $TimeoutSec -o NUL `
                      -w '%{http_code}' `
                      --resolve "${HostName}:${Port}:${Ip}" `
                      "${scheme}://${HostName}/" 2>&1
    $sw.Stop()

    $code = ($raw | Out-String).Trim()
    if (-not $code) { $code = '000' }

    $note = switch ($code) {
        '200' { '存活' }
        '301' { '存活(跳转 https)' }
        '302' { '存活(临时跳转)' }
        '403' { '存活(WAF 拦截)' }
        '419' { '存活(浏览器 PoW 验证)' }
        '000' { '握手/连接失败' }
        default { '' }
    }

    return [pscustomobject]@{ Code = $code; Ms = [int]$sw.ElapsedMilliseconds; Note = $note }
}

# ---------------------------------------------------------------- 主流程
$rows = @()

if ($DryRun) {
    Write-Host "`n=== DryRun：待检测地址清单（不发起网络请求） ===`n" -ForegroundColor Cyan
    foreach ($s in $Sites) {
        $ascii = ConvertTo-AsciiHost $s.Name
        Write-Host ("  {0,-16} {1,-22} {2}" -f $s.Name, $ascii, $s.Role)
    }
    Write-Host "`n=== 已失效的旧域名（预期解析被污染 / 无响应） ===`n" -ForegroundColor DarkYellow
    $Legacy | ForEach-Object { Write-Host "  $_" }
    Write-Host ""
    return
}

$curlOk = [bool](Get-Command curl.exe -ErrorAction SilentlyContinue)
if (-not $curlOk) {
    Write-Warning ' 未找到 curl.exe（Windows 10 1803+ 自带）。探测功能将不可用。'
}

Write-Host "`n[1/2] DoH 解析真实 IP（本机系统 DNS 若返回 28.0.0.x 即被污染）`n" -ForegroundColor Cyan

foreach ($s in $Sites) {
    $ascii = ConvertTo-AsciiHost $s.Name
    $www   = "www.$ascii"

    $doh    = Resolve-ByDoh -HostName $www
    $system = Resolve-BySystemDns -HostName $www
    $poison = Test-DnsPoisoned -Ip $system

    $ip = $null; $via = '-'; $cname = '-'
    if ($doh) { $ip = $doh.Ip; $via = $doh.Via; if ($doh.Cname) { $cname = $doh.Cname } }

    # DoH 不可用时的兜底：本机解析未被污染 -> 用本机结果；否则用 -OverrideIp
    if (-not $ip -and $system -and -not $poison) { $ip = $system; $via = '系统DNS' }
    if (-not $ip -and $OverrideIp)              { $ip = $OverrideIp; $via = 'OverrideIp' }

    $rows += [pscustomobject]@{
        Site      = $s.Name
        Host      = $www
        Role      = $s.Role
        DohIp     = if ($ip) { $ip } else { '解析失败' }
        Via       = $via
        Cname     = $cname
        SysIp     = if ($system) { $system } else { '无' }
        Poisoned  = $poison
        Http      = '-'
        Https     = '-'
        Ms        = '-'
        Verdict   = '未探测'
    }
}

Write-Host "[2/2] 端口探活（curl --resolve 钉真实 IP）`n" -ForegroundColor Cyan

# 环境自检：本终端连 baidu 的 443 都握不上手 => TLS 被沙箱/过滤驱动拦截，
# 此时 Https 列的 000 不代表站点问题，只用 Http 列的 301 判 CDN 存活。
$tlsBlocked = $false
if ($curlOk) {
    $ctrlIp = Resolve-BySystemDns -HostName 'www.baidu.com'
    if ($ctrlIp) {
        $ctrl = Invoke-Probe -HostName 'www.baidu.com' -Ip $ctrlIp -Port 443
        if ($ctrl.Code -eq '000') {
            $tlsBlocked = $true
            Write-Warning '本终端无法完成任何 TLS 握手（对 www.baidu.com 也是 000）：Https 列的 000 属于环境限制，不代表地址失效。'
        }
    }
}

foreach ($r in $rows) {
    if ($r.DohIp -eq '解析失败') {
        $r.Verdict = 'DoH 解析失败，无法探活'
        continue
    }
    if (-not $curlOk) { $r.Verdict = '缺 curl'; continue }

    $p80  = Invoke-Probe -HostName $r.Host -Ip $r.DohIp -Port 80
    $p443 = Invoke-Probe -HostName $r.Host -Ip $r.DohIp -Port 443

    $r.Http  = $p80.Code
    $r.Https = $p443.Code
    $r.Ms    = $p443.Ms

    $r.Verdict = if ($p443.Code -in @('200', '301', '302', '403', '419')) {
        '可用（浏览器打开）'
    } elseif ($p80.Code -in @('200', '301', '302')) {
        if ($tlsBlocked) { 'CDN 存活（HTTPS 本环境握不了手）' } else { 'CDN 存活，HTTPS 不通' }
    } else {
        '不通'
    }
}

Write-Host "`n=== 检测结果 ===`n" -ForegroundColor Green
$rows | Format-Table -AutoSize Site, Host, Role, DohIp, Cname, SysIp, Poisoned, Http, Https, Verdict

$alive = @($rows | Where-Object { $_.Verdict -like '可用*' })
Write-Host ("可用地址：{0} / {1}" -f $alive.Count, $rows.Count) -ForegroundColor Green
if ($alive.Count) {
    Write-Host "`n建议直接把这些中文域名敲进浏览器地址栏（会做浏览器 JS PoW 验证，别用 curl 判断）：" -ForegroundColor Yellow
    $alive | ForEach-Object { Write-Host ("  https://{0}/    [{1}]" -f $_.Site, $_.Role) }
}

$poisonedCount = @($rows | Where-Object { $_.Poisoned }).Count
if ($poisonedCount -gt 0) {
    Write-Host "`n[!] 本机系统 DNS 对 $poisonedCount 个域名返回 28.0.0.x（GFW 污染），" -ForegroundColor Red
    Write-Host "    浏览器里会表现为“打不开/网络错误”，与站点是否存活无关。" -ForegroundColor Red
    Write-Host "    解决：① 挂代理（本机 Clash 在 127.0.0.1:7897，系统代理当前未启用）" -ForegroundColor Red
    Write-Host "          ② 浏览器开 DoH（Chrome/Edge: 设置 -> 隐私 -> 使用安全 DNS -> https://dns.alidns.com/dns-query）" -ForegroundColor Red
    Write-Host "          ③ 用本脚本 -WriteHosts 写 hosts（管理员权限）" -ForegroundColor Red
}

if ($ShowHosts -or $WriteHosts) {
    $lines = $rows | Where-Object { $_.DohIp -ne '解析失败' } | ForEach-Object {
        $plainHost = $_.Host -replace '^www\.', ''
        "{0}`t{1}`t# 观影 {2}" -f $_.DohIp, $_.Host, $_.Site
        "{0}`t{1}`t# 观影 {2}" -f $_.DohIp, $plainHost, $_.Site
    }

    if ($ShowHosts -and -not $WriteHosts) {
        Write-Host "`n=== hosts 片段（手工粘贴到 C:\Windows\System32\drivers\etc\hosts）`n" -ForegroundColor Cyan
        $lines | ForEach-Object { Write-Host $_ }
        Write-Host "`n写入后执行： ipconfig /flushdns`n" -ForegroundColor Cyan
    }

    if ($WriteHosts) {
        $hostsPath = Join-Path $env:SystemRoot 'System32\drivers\etc\hosts'
        $isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
                   ).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
        if (-not $isAdmin) {
            Write-Warning "需要管理员权限才能写 hosts。请用管理员 PowerShell 重跑，或改用 -ShowHosts 手工粘贴。"
        } else {
            $stamp  = Get-Date -Format 'yyyyMMdd-HHmmss'
            $backup = "$hostsPath.bak-$stamp"
            Copy-Item $hostsPath $backup -Force
            Write-Host "已备份 hosts -> $backup" -ForegroundColor DarkGray

            $marker = '# >>> check-gying (auto) >>>'
            $content = Get-Content $hostsPath -Raw
            if ($content -match [regex]::Escape($marker)) {
                $content = [regex]::Replace($content, "(?s)$([regex]::Escape($marker)).*?# <<< check-gying \(auto\) <<<", '')
            }
            $block = @($marker) + $lines + @('# <<< check-gying (auto) <<<')
            ($content.TrimEnd() + "`r`n`r`n" + ($block -join "`r`n") + "`r`n") |
                Set-Content -Path $hostsPath -Encoding ASCII -NoNewline
            ipconfig /flushdns | Out-Null
            Write-Host "hosts 已更新并刷新 DNS 缓存。" -ForegroundColor Green
        }
    }
}

Write-Host ""
