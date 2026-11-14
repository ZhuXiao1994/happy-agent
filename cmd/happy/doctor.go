package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"happy-agent/internal/config"
	"happy-agent/internal/tui"
	"happy-agent/internal/tui/style"
)

// runDoctor 检查环境（docs/10 §2 第 6 周）。
func runDoctor(cfg *config.Config, root string) int {
	// 尊重 NO_COLOR / TERM=dumb（no-color.org 标准）。
	// 原实现硬编码 false，导致在任何环境下都输出 ANSI 转义码。
	style.Init(!tui.ColorEnabled())
	ok := 0
	warn := 0
	fail := 0

	line := func(status, name, detail string) {
		var mark string
		switch status {
		case "ok":
			mark = style.FG(style.Accent, "  ok  ")
			ok++
		case "warn":
			mark = style.FG(style.Warn, " warn ")
			warn++
		default:
			mark = style.FG(style.Error, " fail ")
			fail++
		}
		fmt.Printf("%s %-22s %s\n", mark, name, style.FG(style.Muted, detail))
	}

	fmt.Println(style.FG(style.Accent, style.Bold("\nhappy doctor")) + "\n")

	// Go 运行时
	line("ok", "go", runtime.Version()+" "+runtime.GOOS+"/"+runtime.GOARCH)

	// ripgrep（Grep 工具优先用）
	if p, err := exec.LookPath("rg"); err == nil {
		line("ok", "ripgrep", p)
	} else {
		line("warn", "ripgrep", "未找到，Grep 将使用内置实现（较慢）")
	}

	// git
	if p, err := exec.LookPath("git"); err == nil {
		line("ok", "git", p)
	} else {
		line("warn", "git", "未找到，git 信息不可用")
	}

	// shell
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			line("ok", "shell", "pwsh: "+p)
		} else if p, err := exec.LookPath("powershell.exe"); err == nil {
			line("ok", "shell", "powershell: "+p)
		} else {
			line("warn", "shell", "未找到 pwsh，将回退到 cmd.exe")
		}
	} else {
		if p, err := exec.LookPath("bash"); err == nil {
			line("ok", "shell", p)
		} else {
			line("fail", "shell", "未找到 bash")
		}
	}

	// 配置
	home := happyHome()
	cfgPath := filepath.Join(home, "config.toml")
	if _, err := os.Stat(cfgPath); err == nil {
		line("ok", "config", cfgPath)
	} else {
		line("warn", "config", cfgPath+" 不存在，使用内置默认值")
	}

	// provider / key
	if cfg.Provider.APIKey != "" {
		line("ok", "api key", fmt.Sprintf("%s (%s)", cfg.Provider.Name, maskKey(cfg.Provider.APIKey)))
	} else if needsKey(cfg.Provider.BaseURL) {
		line("fail", "api key", "未设置；请配置 api_key 或环境变量 "+cfg.Provider.APIKeyEnv)
	} else {
		line("ok", "api key", "本地端点不需要")
	}
	line("ok", "provider", cfg.Provider.BaseURL+" · "+cfg.Provider.Model)

	// 代理检测：域名是否被 TUN 代理接管。
	//
	// 意义（里程碑 85）：TUN 模式代理会把所有域名劫持到 198.18.0.0/15。
	// 一旦代理不认某个域名，请求会得到裸 EOF——用户在 doctor 阶段
	// 就能看到"原来是代理在中间"，不用等到跑任务时才发现。
	if u, err := url.Parse(cfg.Provider.BaseURL); err == nil {
		if host := u.Hostname(); host != "" && net.ParseIP(host) == nil {
			if ips, err := net.LookupHost(host); err == nil {
				tunneled := false
				for _, ip := range ips {
					if strings.HasPrefix(ip, "198.18.") || strings.HasPrefix(ip, "198.19.") {
						tunneled = true
						break
					}
				}
				if tunneled {
					line("warn", "network",
						fmt.Sprintf("%s 解析到 %s —— 由 TUN 代理接管，连不上时先查代理规则",
							host, strings.Join(ips, ", ")))
				} else {
					line("ok", "network", fmt.Sprintf("%s → %s", host, strings.Join(ips, ", ")))
				}
			} else {
				line("warn", "network", fmt.Sprintf("%s 解析失败: %v", host, err))
			}
		}
	}

	// 数据目录可写
	probe := filepath.Join(home, ".doctor-probe")
	if err := os.MkdirAll(probe, 0o755); err != nil {
		line("fail", "data dir", home+" 不可写: "+err.Error())
	} else {
		os.RemoveAll(probe)
		line("ok", "data dir", home)
	}

	// 日志（docs/08 §5）：确认 <HAPPY_HOME>/logs 可写，并显示级别与路径。
	logDir := filepath.Join(home, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		line("warn", "log", logDir+" 不可写: "+err.Error()+"（日志将降级为丢弃）")
	} else {
		lv := os.Getenv("HAPPY_LOG")
		if lv == "" {
			lv = "info"
		}
		line("ok", "log", filepath.Join(logDir, "happy.log")+" · 级别 "+lv+" · 10MB×5 滚动")
	}

	// 工作区
	if _, err := os.Stat(root); err != nil {
		line("fail", "workspace", root+" 不存在")
	} else {
		line("ok", "workspace", root)
	}
	// 终端
	// 颜色关闭有多种原因：NO_COLOR / TERM=dumb（用户主动选择，正常状态），
	// 或 Windows 传统控制台不支持 ANSI / 输出被重定向（里程碑 178）。
	// 都不是错误，不该报 warn（warn 的语义是"可能有问题，建议处理"）。
	if noColor() {
		line("ok", "terminal", "纯文本输出（NO_COLOR/TERM=dumb，或终端不支持 ANSI、输出被重定向）")
	} else {
		line("ok", "terminal", "支持颜色")
	}
	// 逐键联想可用性（里程碑 181）：用户反馈"候选不能选"时，
	// 先看这一行判断到底走的是逐键还是整行回退。
	line("ok", "联想/逐键", tui.KeystrokeDiagnostic())

	// 终端尺寸探测（里程碑 193）：底栏锁行依赖这个东西，拿不到就走降级路径。
	if h, w, ok := tui.ConsoleSizeDiag(); ok {
		line("ok", "终端尺寸", fmt.Sprintf("%d 行 x %d 列（底栏可锁底行）", h, w))
	} else {
		line("fail", "终端尺寸", "GetConsoleScreenBufferInfo 失败——底栏无法锁定最底行（会走降级定位）")
	}

	fmt.Printf("\n%d ok, %d warn, %d fail\n\n", ok, warn, fail)
	if fail > 0 {
		return 1
	}
	return 0
}

func noColor() bool { return tui.ColorEnabled() == false }

var _ = strings.TrimSpace
