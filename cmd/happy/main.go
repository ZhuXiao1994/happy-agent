// Command happy 是入口：解析参数、读配置、组装依赖、启动 REPL 或单次任务。
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/llm"
	"happy-agent/internal/llm/openai"
	"happy-agent/internal/prompt"
	"happy-agent/internal/tools"
	"happy-agent/internal/tui"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	var (
		single   string
		modeArg  string
		rootArg  string
		showVer  bool
		showHelp bool
		dumpCfg  bool
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--version" || a == "-v":
			showVer = true
		case a == "--help" || a == "-h":
			showHelp = true
		case a == "--dump-config":
			dumpCfg = true
		case a == "--mode" && i+1 < len(args):
			i++
			modeArg = args[i]
		case strings.HasPrefix(a, "--mode="):
			modeArg = strings.TrimPrefix(a, "--mode=")
		case a == "--root" && i+1 < len(args):
			i++
			rootArg = args[i]
		case strings.HasPrefix(a, "--root="):
			rootArg = strings.TrimPrefix(a, "--root=")
		case a == "--last":
			// 会话持久化在后续里程碑实现；此处提示
			fmt.Fprintln(os.Stderr, "--last: 会话持久化尚未实现（后续里程碑）")
			return 2
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "未知参数: %s\n", a)
			return 2
		default:
			if single == "" {
				single = a
			}
		}
	}

	if showVer {
		fmt.Println("happy 0.1.0 (dev)")
		return 0
	}
	if showHelp {
		printHelp()
		return 0
	}

	cwd, _ := os.Getwd()
	root := cwd
	if rootArg != "" {
		root = rootArg
	}

	cfg, err := config.Load(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		return 1
	}
	if modeArg != "" {
		cfg.Mode = modeArg
	}
	if dumpCfg {
		dump(cfg, root)
		return 0
	}

	if cfg.Provider.APIKey == "" && needsKey(cfg.Provider.BaseURL) {
		fmt.Fprintf(os.Stderr, "缺少 API key：请设置环境变量 %s\n", cfg.Provider.APIKeyEnv)
		fmt.Fprintf(os.Stderr, "  Windows:  setx %s \"your-key\"\n", cfg.Provider.APIKeyEnv)
		fmt.Fprintf(os.Stderr, "  Unix:     export %s=your-key\n", cfg.Provider.APIKeyEnv)
		return 1
	}

	// 组装
	provider := openai.New(cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model)
	model := llm.AsModel(provider, cfg.Provider.Model)

	registry := tools.NewRegistry()
	registry.Add(&tools.Read{Root: root})
	registry.Add(&tools.Glob{Root: root})
	registry.Add(&tools.Grep{Root: root})

	system := prompt.Build(prompt.Env{
		CWD:     root,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		HasGit:  isGit(root),
		GitInfo: gitInfo(root),
	})

	planMode := cfg.Mode == "plan"

	ctx := context.Background()

	if single != "" {
		// 单次任务
		var out *os.File = os.Stdout
		w := bufio.NewWriter(out)
		sink := func(e core.Event) { renderEvent(w, e) }
		sess := core.NewSession(core.LoopConfig{
			Model:     model,
			Tools:     tools.AsRunner(registry),
			System:    system,
			MaxTurns:  cfg.MaxTurns,
			MaxTokens: cfg.MaxOutput,
			PlanMode:  planMode,
			OnEvent:   sink,
		})
		res := sess.Run(ctx, single)
		w.Flush()
		if res.Reason == "error" {
			return 1
		}
		return 0
	}

	// REPL
	repl := tui.New(nil, banner(root, cfg))
	sink := repl.EventSink()
	sess := core.NewSession(core.LoopConfig{
		Model:     model,
		Tools:     tools.AsRunner(registry),
		System:    system,
		MaxTurns:  cfg.MaxTurns,
		MaxTokens: cfg.MaxOutput,
		PlanMode:  planMode,
		OnEvent:   sink,
	})
	repl.Run = func(c context.Context, text string) core.TurnResult { return sess.Run(c, text) }
	if err := repl.Loop(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "REPL 错误: %v\n", err)
		return 1
	}
	return 0
}

func needsKey(baseURL string) bool {
	return !strings.Contains(baseURL, "127.0.0.1") && !strings.Contains(baseURL, "localhost")
}

func banner(root string, cfg *config.Config) string {
	return fmt.Sprintf("happy agent · 模式 %s · 模型 %s\n工作区 %s\n输入任务开始，/help 查看命令，/quit 退出。",
		cfg.Mode, cfg.Provider.Model, root)
}

func dump(cfg *config.Config, root string) {
	fmt.Printf("工作区: %s\n", root)
	fmt.Printf("provider.kind: %s\n", cfg.Provider.Kind)
	fmt.Printf("provider.base_url: %s\n", cfg.Provider.BaseURL)
	fmt.Printf("provider.model: %s\n", cfg.Provider.Model)
	fmt.Printf("provider.api_key_env: %s (已设置: %v)\n", cfg.Provider.APIKeyEnv, cfg.Provider.APIKey != "")
	fmt.Printf("modes.mode: %s\n", cfg.Mode)
	fmt.Printf("limits.max_turns: %d\n", cfg.MaxTurns)
	fmt.Printf("limits.max_output: %d\n", cfg.MaxOutput)
}

func isGit(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func gitInfo(dir string) string {
	if !isGit(dir) {
		return ""
	}
	var b strings.Builder
	if out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		b.WriteString("branch: " + strings.TrimSpace(string(out)) + "\n")
	}
	if out, err := exec.Command("git", "-C", dir, "status", "--short").Output(); err == nil {
		s := strings.TrimSpace(string(out))
		if s == "" {
			b.WriteString("status: clean\n")
		} else {
			n := len(strings.Split(s, "\n"))
			b.WriteString(fmt.Sprintf("status: %d changed\n", n))
		}
	}
	return b.String()
}

func renderEvent(w *bufio.Writer, e core.Event) {
	switch e.Kind {
	case core.EvTextDelta:
		if e.Text != nil {
			fmt.Fprint(w, e.Text.Delta)
		}
	case core.EvToolStart:
		fmt.Fprintf(w, "\n● %s\n", e.ToolStart.Name)
	case core.EvToolEnd:
		fmt.Fprintf(w, "  %s %s\n", mark(e.ToolEnd.IsError), e.ToolEnd.Summary)
	case core.EvTextDone:
		fmt.Fprintln(w)
	case core.EvTurnFinished:
		if e.Finished != nil && e.Finished.Reason != "completed" {
			fmt.Fprintf(w, "\n[%s]\n", e.Finished.Reason)
		}
	case core.EvError:
		if e.Err != nil {
			fmt.Fprintf(w, "\n[错误: %v]\n", e.Err)
		}
	}
	w.Flush()
}

func mark(isErr bool) string {
	if isErr {
		return "✗"
	}
	return "✓"
}

func printHelp() {
	fmt.Print(`happy - 本地命令行编程助手

用法:
  happy                 进入交互模式
  happy "任务"          单次任务后退出
  happy --mode <m>      指定模式: plan | default | yolo | goal
  happy --root <path>   指定工作区根
  happy --dump-config   打印合并后的配置
  happy --help          本帮助
  happy --version       版本

配置:
  全局   ~/.happy/config.toml
  项目   <工作区>/.happy/settings.toml
  环境   HAPPY_MODEL / HAPPY_BASE_URL / HAPPY_MODE
`)
}
