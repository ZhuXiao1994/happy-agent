// Package tui 实现极简流式 REPL（docs/07 §7 的最小可用版本）。
// 第 2 周里程碑：逐行流式输出 + 输入框，不做 viewport/卡片/弹窗。
package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"happy-agent/internal/core"
)

// Runner 是 REPL 依赖的会话能力。
type Runner interface {
	Run(ctx context.Context, userText string) core.TurnResult
	History() any // 预留
}

// REPL 是极简交互终端。
type REPL struct {
	Run     func(ctx context.Context, text string) core.TurnResult
	Banner  string
	out     *bufio.Writer
	in      *bufio.Reader
}

// New 创建 REPL。
func New(run func(context.Context, string) core.TurnResult, banner string) *REPL {
	return &REPL{
		Run:    run,
		Banner: banner,
		out:    bufio.NewWriter(os.Stdout),
		in:     bufio.NewReader(os.Stdin),
	}
}

// EventSink 返回一个事件处理器，把 core.Event 渲染到终端。
func (r *REPL) EventSink() func(core.Event) {
	streaming := false
	return func(e core.Event) {
		switch e.Kind {
		case core.EvTextDelta:
			if e.Text != nil && e.Text.Delta != "" {
				if !streaming {
					streaming = true
				}
				fmt.Fprint(r.out, e.Text.Delta)
				r.out.Flush()
			}
		case core.EvToolStart:
			if streaming {
				fmt.Fprintln(r.out)
				streaming = false
			}
			fmt.Fprintf(r.out, "● %s\n", e.ToolStart.Name)
			r.out.Flush()
		case core.EvToolEnd:
			mark := "✓"
			if e.ToolEnd.IsError {
				mark = "✗"
			}
			fmt.Fprintf(r.out, "  %s %s\n", mark, e.ToolEnd.Summary)
			r.out.Flush()
		case core.EvUsage:
			if e.Usage != nil {
				fmt.Fprintf(r.out, "\n[cache %d in / %d out]\n", e.Usage.InputTokens, e.Usage.OutputTokens)
				r.out.Flush()
			}
		case core.EvTextDone:
			if streaming {
				streaming = false
			}
			fmt.Fprintln(r.out)
			r.out.Flush()
		case core.EvTurnFinished:
			if e.Finished != nil {
				switch e.Finished.Reason {
				case "completed":
					// 正常结束，无额外输出
				case "max-turns":
					fmt.Fprintln(r.out, "\n[已到轮次上限，停止]")
				case "no-progress":
					fmt.Fprintln(r.out, "\n[连续无进展，停止]")
				case "canceled":
					fmt.Fprintln(r.out, "\n[已取消]")
				case "error":
					fmt.Fprintf(r.out, "\n[结束: 错误 %v]\n", e.Finished.Err)
				}
				r.out.Flush()
			}
		case core.EvPojiaInjected:
			if streaming {
				fmt.Fprintln(r.out)
				streaming = false
			}
			preview := ""
			if e.Text != nil {
				runes := []rune(e.Text.Delta)
				if len(runes) > 40 {
					preview = string(runes[:40]) + "…"
				} else {
					preview = string(runes)
				}
			}
			fmt.Fprintf(r.out, "  ↻ 破甲注入: %s\n", preview)
			r.out.Flush()
		case core.EvError:
			if e.Err != nil {
				fmt.Fprintf(r.out, "\n[错误: %v]\n", e.Err)
				r.out.Flush()
			}
		}
	}
}

// Loop 进入交互循环，直到 EOF 或 /quit。
func (r *REPL) Loop(ctx context.Context) error {
	if r.Banner != "" {
		fmt.Fprintln(r.out, r.Banner)
		r.out.Flush()
	}
	for {
		fmt.Fprint(r.out, "\n> ")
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
		switch strings.ToLower(text) {
		case "/quit", "/exit", "/q":
			return nil
		case "/help", "/h":
			fmt.Fprintln(r.out, "命令: /quit 退出, /help 帮助。其它输入作为任务发给 agent。")
			continue
		}
		res := r.Run(ctx, text)
		_ = res
	}
}
