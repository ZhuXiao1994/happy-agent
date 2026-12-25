//go:build windows

package notify

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// PowerShell 静态脚本：所有可变文本均从环境变量读取，彻底杜绝注入；
// 经 UTF-16LE Base64 (-EncodedCommand) 传递，避免 Windows 命令行解析吃掉双引号。
// 单次进程内三级渐进：
//  1. 优先尝试现代 WinRT Toast（若可写 HKCU AUMID 则直接以 happy-agent 名义显示，否则用内置 PowerShell AUMID）；
//  2. 若遇无 MSIX 包身份（0x80073D54）或权限策略限制，同进程内无缝降级为 WinForms NotifyIcon（同样进入 Win10/11 通知中心）。
const winToastScript = `
$ErrorActionPreference = 'Stop'
$rawTitle = if ($env:HAPPY_NOTIFY_TITLE) { $env:HAPPY_NOTIFY_TITLE } else { 'happy-agent' }
$rawBody  = if ($env:HAPPY_NOTIFY_BODY)  { $env:HAPPY_NOTIFY_BODY }  else { ' ' }
$silent   = $env:HAPPY_NOTIFY_SILENT -eq '1'

$toastOk = $false
try {
    $appId = '{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe'
    try {
        $regPath = 'HKCU:\Software\Classes\AppUserModelId\happy-agent'
        if (-not (Test-Path $regPath)) { New-Item -Path $regPath -Force | Out-Null }
        Set-ItemProperty -Path $regPath -Name 'DisplayName' -Value 'happy-agent' -ErrorAction Stop
        $appId = 'happy-agent'
    } catch {}
    $title = [System.Security.SecurityElement]::Escape($rawTitle)
    $body  = [System.Security.SecurityElement]::Escape($rawBody)
    [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
    [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
    $audio = if ($silent) { "<audio silent='true'/>" } else { '' }
    $xmlStr = "<toast><visual><binding template='ToastGeneric'><text>$title</text><text>$body</text></binding></visual>$audio</toast>"
    $xml = New-Object Windows.Data.Xml.Dom.XmlDocument
    $xml.LoadXml($xmlStr)
    $toast = New-Object Windows.UI.Notifications.ToastNotification $xml
    [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($appId).Show($toast)
    Write-Output 'CHANNEL=windows-toast'
    $toastOk = $true
} catch {}

if (-not $toastOk) {
    Add-Type -AssemblyName System.Windows.Forms
    Add-Type -AssemblyName System.Drawing
    $n = New-Object System.Windows.Forms.NotifyIcon
    $n.Icon = [System.Drawing.SystemIcons]::Information
    $n.BalloonTipTitle = $rawTitle
    $n.BalloonTipText  = $rawBody
    $n.Visible = $true
    $n.ShowBalloonTip(5000)
    Start-Sleep -Milliseconds 300
    $n.Dispose()
    Write-Output 'CHANNEL=windows-balloon'
}
`

var winToastEncoded = encodePSUTF16LE(winToastScript)

func encodePSUTF16LE(s string) string {
	u16 := utf16.Encode([]rune(s))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(buf[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func sendOS(ctx context.Context, ev Event, cfg Settings) (string, error) {
	if cfg.Channel == ChannelFlash {
		flashAndBeep(cfg.Sound)
		return "windows-flash", nil
	}
	if ch, err := sendWindowsToast(ctx, ev.Title, ev.Body, !cfg.Sound); err == nil {
		if ch == "windows-balloon" && cfg.Sound {
			// NotifyIcon 气泡在部分系统上默认静音，若开启声音补一次轻量系统提示音
			_, _, _ = procMessageBeep.Call(mbIconAsterisk)
		}
		return ch, nil
	} else if cfg.Channel == ChannelOS {
		// 显式要求 OS Toast 但失败时尝试 Win32 兜底，并如实返回
		flashAndBeep(cfg.Sound)
		return "windows-flash-fallback", fmt.Errorf("windows notification failed (fallback to flash): %w", err)
	}
	// auto 模式自动静默降级为纯 Win32 任务栏闪烁 + 提示音
	flashAndBeep(cfg.Sound)
	return "windows-flash", nil
}

func sendWindowsToast(ctx context.Context, title, body string, silent bool) (string, error) {
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, ps,
		"-NoProfile",
		"-NonInteractive",
		"-WindowStyle", "Hidden",
		"-EncodedCommand", winToastEncoded,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
	silentVal := "0"
	if silent {
		silentVal = "1"
	}
	cmd.Env = append(os.Environ(),
		"HAPPY_NOTIFY_TITLE="+title,
		"HAPPY_NOTIFY_BODY="+body,
		"HAPPY_NOTIFY_SILENT="+silentVal,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("toast exec: %w (%s)", err, clipText(string(out), 160))
	}
	s := string(out)
	if strings.Contains(s, "CHANNEL=windows-toast") {
		return "windows-toast", nil
	}
	if strings.Contains(s, "CHANNEL=windows-balloon") {
		return "windows-balloon", nil
	}
	return "windows-toast", nil
}

type flashWInfo struct {
	cbSize    uint32
	hwnd      uintptr
	dwFlags   uint32
	uCount    uint32
	dwTimeout uint32
}

var (
	kernel32DLL     = syscall.NewLazyDLL("kernel32.dll")
	user32DLL       = syscall.NewLazyDLL("user32.dll")
	procGetConsole  = kernel32DLL.NewProc("GetConsoleWindow")
	procFlashWindow = user32DLL.NewProc("FlashWindowEx")
	procMessageBeep = user32DLL.NewProc("MessageBeep")
)

const (
	flashwAll       = 0x00000003
	flashwTimerNoFG = 0x0000000C
	mbIconAsterisk  = 0x00000040
)

// flashAndBeep 纯 Win32 syscall 轻量提醒（0ms、零子进程、永不闪窗）。
func flashAndBeep(sound bool) {
	if hwnd, _, _ := procGetConsole.Call(); hwnd != 0 {
		info := flashWInfo{
			cbSize:  uint32(unsafe.Sizeof(flashWInfo{})),
			hwnd:    hwnd,
			dwFlags: flashwAll | flashwTimerNoFG,
			uCount:  3,
		}
		_, _, _ = procFlashWindow.Call(uintptr(unsafe.Pointer(&info)))
	}
	if sound {
		_, _, _ = procMessageBeep.Call(mbIconAsterisk)
	}
}
