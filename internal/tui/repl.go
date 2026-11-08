// Package tui 实现终端交互层（docs/07）。
package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"happy-agent/internal/core"
	"happy-agent/internal/tui/style"
)

// Session 是 REPL 依赖的会话能力。
type Session interface {
	Run(ctx context.Context, text string) core.TurnResult
	SetMode(mode string)
	Mode() string
	SetBoundary(b string)
	Boundary() string
	SetPojia(on bool) bool
	Pojia() bool
}

// REPL 是交互式终端。
type REPL struct {
	Sess   Session
	Banner string
	Model  string

	out *bufio.Writer
	in  *bufio.Reader
}

// New 创建 REPL。
func New(sess Session, banner string) *REPL {
	style.Init(noColorEnv())
	return &REPL{
		Sess:   sess,
		Banner: banner,
		out:    bufio.NewWriter(os.Stdout),
		in:     bufio.NewReader(os.Stdin),
	}
}

// EventSink 返回事件处理器。
func (r *REPL) EventSink() func(core.Event) {
	streaming := false
	lastTool := ""

	return func(e core.Event) {
		switch e.Kind {
		case core.EvTextDelta:
			if e.Text != nil && e.Text.Delta != "" {
				streaming = true
				fmt.Fprint(r.out, style.FG(style.Assistant, e.Text.Delta))
				r.out.Flush()
			}

		case core.EvToolStart:
			if streaming {
				fmt.Fprintln(r.out)
				streaming = false
			}
			lastTool = e.ToolStart.Name
			fmt.Fprintf(r.out, "%s %s\n",
				style.FG(style.Tool, "●"), style.FG(style.Tool, e.ToolStart.Name))
			r.out.Flush()

		case core.EvToolEnd:
			mark := style.FG(style.Accent, "✓")
			if e.ToolEnd.IsError {
				mark = style.FG(style.Error, "✗")
			}
			summary := e.ToolEnd.Summary
			if e.ToolEnd.IsError {
				summary = style.FG(style.Error, summary)
			} else {
				summary = style.FG(style.ToolDone, summary)
			}
			_ = lastTool
			fmt.Fprintf(r.out, "  %s %s\n", mark, summary)
			r.out.Flush()

		case core.EvPojiaInjected:
			if streaming {
				fmt.Fprintln(r.out)
				streaming = false
			}
			preview := ""
			if e.Text != nil {
				preview = clipRunes(e.Text.Delta, 40)
			}
			fmt.Fprintf(r.out, "  %s 破甲注入: %s\n",
				style.FG(style.Pojia, "↻"), style.FG(style.Pojia, preview))
			r.out.Flush()

		case core.EvTurnFinished:
			if streaming {
				streaming = false
			}
			if e.Finished != nil {
				switch e.Finished.Reason {
				case "completed":
					// 正常结束
				case "max-turns":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[已到轮次上限，停止]"))
				case "no-progress":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[连续无进展，停止]"))
				case "canceled":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[已取消]"))
				case "error":
					fmt.Fprintf(r.out, "\n%s\n", style.FG(style.Error, fmt.Sprintf("[错误: %v]", e.Finished.Err)))
				}
			}
			r.out.Flush()

		case core.EvError:
			if e.Err != nil {
				fmt.Fprintf(r.out, "\n%s\n", style.FG(style.Error, fmt.Sprintf("[错误: %v]", e.Err)))
				r.out.Flush()
			}
		}
	}
}

// Loop 进入交互循环。
func (r *REPL) Loop(ctx context.Context) error {
	if r.Banner != "" {
		fmt.Fprint(r.out, r.Banner)
		r.out.Flush()
	}
	for {
		r.printStatusBar()
		fmt.Fprint(r.out, style.FG(style.User, "> "))
		r.out.Flush()

		line, err := r.in.ReadString('\n')
		if err != nil {
			fmt.Fprintln(r.out)
			return nil
		}
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "/") {
			if quit := r.handleCommand(text); quit {
				return nil
			}
			continue
		}
		r.Sess.Run(ctx, text)
	}
}

func (r *REPL) printStatusBar() {
	if r.Sess == nil {
		return
	}
	s := RenderStatus(r.Sess.Mode(), r.Sess.Boundary(),
		boolToOnOff(r.Sess.Pojia()), r.Model, 0, 200)
	if s != "" {
		fmt.Fprint(r.out, s)
	}
}

// handleCommand 处理 / 命令。返回 true 表示退出。
func (r *REPL) handleCommand(cmd string) bool {
	parts := strings.Fields(cmd)
	name := strings.ToLower(parts[0])
	arg := ""
	if len(parts) > 1 {
		arg = strings.ToLower(parts[1])
	}

	switch name {
	case "/quit", "/exit", "/q":
		return true

	case "/help", "/h":
		fmt.Fprint(r.out, helpText())
		r.out.Flush()

	case "/mode":
		if arg == "" {
			fmt.Fprintf(r.out, "当前模式: %s\n可用: plan | default | yolo | goal\n",
				style.FG(style.Accent, r.Sess.Mode()))
		} else {
			r.Sess.SetMode(arg)
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, "模式已切换为 "+arg))
		}
		r.out.Flush()

	case "/perm":
		switch arg {
		case "":
			fmt.Fprintf(r.out, "边界: %s\n", r.Sess.Boundary())
		case "global", "ws", "workspace":
			if arg == "ws" {
				arg = "workspace"
			}
			r.Sess.SetBoundary(arg)
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Warn, "边界已设为 "+arg))
		default:
			fmt.Fprintln(r.out, "用法: /perm [global|workspace]")
		}
		r.out.Flush()

	case "/pojia":
		switch arg {
		case "":
			on := r.Sess.SetPojia(!r.Sess.Pojia())
			fmt.Fprintf(r.out, "破甲: %s\n", onOff(on))
		case "on":
			r.Sess.SetPojia(true)
			fmt.Fprintln(r.out, "破甲: 开")
		case "off":
			r.Sess.SetPojia(false)
			fmt.Fprintln(r.out, "破甲: 关")
		default:
			fmt.Fprintln(r.out, "用法: /pojia [on|off]")
		}
		r.out.Flush()

	default:
		fmt.Fprintf(r.out, "未知命令 %s，/help 查看可用命令\n", name)
		r.out.Flush()
	}
	return false
}

func helpText() string {
	return `可用命令:
  /mode [plan|default|yolo|goal]   切换运行模式（默认 default）
  /perm [global|workspace]         切换文件边界
  /pojia [on|off]                  切换破甲
  /help                            本帮助
  /quit                            退出
`
}

func onOff(b bool) string {
	if b {
		return "开"
	}
	return "关"
}

func boolToOnOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
