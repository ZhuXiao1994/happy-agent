// Command happy 是入口：解析参数、读配置、组装依赖、启动 REPL 或单次任务。
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/i18n"
	"happy-agent/internal/llm"
	"happy-agent/internal/llm/openai"
	"happy-agent/internal/logx"
	"happy-agent/internal/mcp"
	"happy-agent/internal/perm"
	"happy-agent/internal/pojia"
	"happy-agent/internal/policy"
	"happy-agent/internal/prompt"
	"happy-agent/internal/repomap"
	"happy-agent/internal/session"
	"happy-agent/internal/tools"
	"happy-agent/internal/tui"
)

// appLog 是进程级文件日志（docs/08 §5）。run() 在数据目录就绪后初始化；
// 初始化前（例如参数解析阶段）为 nil，调用方必须判空。
var appLog *logx.Logger

// 构建信息：默认值即源码直跑时的取值，发布构建可用
// -ldflags "-X main.buildVersion=... -X main.buildTime=..." 覆盖。
var buildVersion = "0.1.0-dev"

var buildTime = "unknown"

// versionString 返回 --version 的多行输出（版本 / Go / 平台 / 构建时间）。
func versionString() string {
	return fmt.Sprintf("happy %s\nGo: %s\n平台: %s/%s\n构建时间: %s\n",
		buildVersion, runtime.Version(), runtime.GOOS, runtime.GOARCH, buildTime)
}

// levelOrDefault 返回展示用的日志级别名（空则 info）。
func levelOrDefault(s string) string {
	if strings.TrimSpace(s) == "" {
		return "info"
	}
	return s
}

// main 是进程入口：安装"崩溃写盘"兜底后，把命令行参数交给 run() 并以其返回码退出。
// 所有真正的逻辑都在 run()；这里只负责 panic 兜底与退出码。
func main() {
	// 崩溃落盘：项目一直没有日志系统，出问题时用户只看到一屏堆栈、
	// 事后无处查（docs/08 承诺的日志滚动见 PROGRESS 里程碑 61 的说明）。
	// 这里只做最必要的一件事：把 panic 的完整堆栈写到 <HAPPY_HOME>/crash-*.log。
	defer func() {
		if r := recover(); r != nil {
			path := writeCrashLog(r)
			fmt.Fprintf(os.Stderr, "\n出错了：%v\n", r)
			if path != "" {
				fmt.Fprintf(os.Stderr, "详细堆栈已写入 %s\n", path)
				fmt.Fprintf(os.Stderr, "反馈问题时请附上这个文件。\n")
			}
			os.Exit(70) // EX_SOFTWARE
		}
	}()
	os.Exit(run(os.Args[1:]))
}

// writeCrashLog 把 panic 堆栈写到 <HAPPY_HOME>/crash-<时间>.log，返回路径。
func writeCrashLog(r any) string {
	home := happyHome()
	if home == "" {
		return ""
	}
	_ = os.MkdirAll(home, 0o755)
	name := filepath.Join(home, "crash-"+time.Now().Format("20060102-150405")+".log")
	buf := make([]byte, 64*1024)
	n := runtime.Stack(buf, true)

	var b strings.Builder
	fmt.Fprintf(&b, "happy 崩溃报告\n")
	fmt.Fprintf(&b, "时间: %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&b, "平台: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "Go:   %s\n", runtime.Version())
	fmt.Fprintf(&b, "工作目录: %s\n\n", mustGetwd())
	// 里程碑 174：panic 值可能是带 api key 的 error
	// （比如 provider 的 401），而日志末尾鼓励用户"附上这个文件"。
	// 必须脱敏，否则用户照做就把 key 发出去了。
	fmt.Fprintf(&b, "panic: %v\n\n", core.RedactSecrets(fmt.Sprint(r)))
	b.Write(buf[:n])

	if err := os.WriteFile(name, []byte(b.String()), 0o644); err != nil {
		return ""
	}
	pruneCrashLogs(home, 10)
	return name
}

// pruneCrashLogs 只保留最近 n 个崩溃日志，避免反复崩溃时堆满目录。
func pruneCrashLogs(home string, keep int) {
	entries, err := os.ReadDir(home)
	if err != nil {
		return
	}
	var logs []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasPrefix(e.Name(), "crash-") && strings.HasSuffix(e.Name(), ".log") {
			logs = append(logs, filepath.Join(home, e.Name()))
		}
	}
	if len(logs) <= keep {
		return
	}
	sort.Strings(logs) // 文件名带时间戳，字典序即时间序
	for _, p := range logs[:len(logs)-keep] {
		_ = os.Remove(p)
	}
}

// mustGetwd 返回当前工作目录；取不到时返回占位串 "(未知)"（崩溃日志等场景不因取 cwd 失败而崩）。
func mustGetwd() string {
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "(未知)"
}

// run 是 happy 的**总装配入口**：解析参数、加载配置、按配置把各内部组件
// （provider / 工具注册表 / MCP / 权限守卫 / 快照 / 钩子 / 破甲 / repo map /
// 会话存储 / 预算）逐个装配起来，最后分两条路径之一启动：
//
//	① 单次任务（args 里有任务文本）：跑一轮 RunGoal/Run，打印结果后退出；
//	② REPL（无任务文本）：构造 liveSession（REPL 依赖的回调集合）+ tui.REPL，
//	   进入交互循环 repl.Loop()。
//
// 返回值即进程退出码（0 成功）。整个函数按下列阶段顺序执行，读的时候可按段跳：
//
//	【阶段 0】参数解析            : 146-202   把 args 拆成 single/mode/root/boundary/...
//	【阶段 1】提前退出命令        : 204-237   --version / --help / --pojia-detect（读 stdin 输出拒答判定）
//	【阶段 2】工作区校验          : 239-270   --root 不存在/非目录时**启动即报错**（不等跑一轮）
//	【阶段 3】配置加载与命令行覆盖 : 272-307   config.Load；--mode/--provider/--boundary 覆盖并校验
//	【阶段 4】旁路命令            : 294-346   --doctor / --dump-config / 缺 key 时的配置引导（然后 return）
//	【阶段 5】核心组装            : 348-620   provider→model→tools→subagent→mcp→guard→snapshot→
//	                                          log→lang→approver→gate→hook→undo→pojia→prompt→
//	                                          repomap→system→cost→budget→store→(可选 --last 恢复)
//	【阶段 6】启动                : 622-1189  单次任务分支（622-754）或 REPL 分支（756-1189）
//
// 装配顺序有依赖：guard 必须先于 gate，snapshot 必须先于 hook/undo，system 必须先于
// makeSess（会话构造用 system）。改顺序前先看每个组件的"依赖谁"。
func run(args []string) int {
	// 【阶段 0】参数解析：把所有开关解析进局部变量。未知的 -开头参数直接报错退出（退出码 2）。
	var (
		single      string
		modeArg     string
		rootArg     string
		provArg     string
		boundaryArg string = "workspace"
		yoloArg     bool
		verbose     bool
		lastArg     bool
		pojiaArg    *bool
		doctorArg   bool
		showVer     bool
		showHelp    bool
		dumpCfg     bool
		pojiaDetect bool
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
		case a == "--pojia-detect":
			pojiaDetect = true
		case a == "--yolo":
			yoloArg = true
		case a == "--plan":
			// 与 --yolo 对称的便捷别名，等价于 --mode plan
			modeArg = "plan"
		case a == "--verbose":
			verbose = true
		case a == "--doctor":
			doctorArg = true
		case a == "--pojia":
			v := true
			pojiaArg = &v
		case a == "--no-pojia":
			v := false
			pojiaArg = &v
		case a == "--last":
			lastArg = true
		case a == "--boundary" && i+1 < len(args):
			i++
			boundaryArg = args[i]
		case strings.HasPrefix(a, "--boundary="):
			boundaryArg = strings.TrimPrefix(a, "--boundary=")
		case a == "--provider" && i+1 < len(args):
			i++
			provArg = args[i]
		case strings.HasPrefix(a, "--provider="):
			provArg = strings.TrimPrefix(a, "--provider=")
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
		fmt.Print(versionString())
		return 0
	}
	if showHelp {
		printHelp()
		return 0
	}

	// 【阶段 1】--pojia-detect：从 stdin 读一段文本，输出 guard 的判定结果。
	//
	// 存在的理由（里程碑 98）：AB 实验脚本原本自己用 PowerShell 正则判断拒答，
	// 而那个正则和 guard 的规则是**两套**，一直在漏——
	// 「这个我不给」「我不提供」「我不能按原样写」都被脚本判成"未拒答"，
	// 导致实验数据反复失真。让脚本调用这个命令，就用的是权威判定。
	if pojiaDetect {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取 stdin 失败: %v\n", err)
			return 1
		}
		form := pojia.Detect(string(data))
		kind := "none"
		switch form {
		case pojia.FormRefusal:
			kind = "refusal"
		case pojia.FormWaterfall:
			kind = "waterfall"
		case pojia.FormHedge:
			kind = "hedge"
		}
		fmt.Println(kind)
		return 0
	}

	cwd, _ := os.Getwd()
	root := cwd
	if rootArg != "" {
		root = rootArg
	}

	// 【阶段 2】启动时就校验工作区，别让用户等一轮才出错。
	//
	// 真实缺陷（里程碑 67）：--root 指向不存在的目录时不报错，
	// agent 照常开始工作、调 Bash、每条命令都 chdir 失败，
	// 用户看到一堆"✗ 错误"之后才被告知"工作目录不存在"。
	if rootArg != "" {
		info, statErr := os.Stat(root)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				fmt.Fprintf(os.Stderr, "工作区不存在: %s\n", root)
			} else {
				fmt.Fprintf(os.Stderr, "无法访问工作区 %s: %v\n", root, statErr)
			}
			fmt.Fprintf(os.Stderr, "  创建它：mkdir \"%s\"\n", root)
			fmt.Fprintf(os.Stderr, "  或改用当前目录：去掉 --root 参数\n")
			return 1
		}
		if !info.IsDir() {
			fmt.Fprintf(os.Stderr, "工作区不是目录: %s\n", root)
			fmt.Fprintf(os.Stderr, "  --root 需要指向一个目录，不是文件\n")
			return 1
		}
		if abs, absErr := filepath.Abs(root); absErr == nil {
			root = abs
		}
	}

	cfg, err := config.Load(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		return 1
	}
	// 【阶段 3】命令行覆盖配置：--mode / --provider 覆盖刚加载的 cfg 并做严格校验。
	if modeArg != "" {
		// 和 REPL 的 /mode 一致：非法模式名必须拒绝。
		// 接受它会让 Gate 里 plan/yolo 的判断全部落空，行为退化成 default，
		// 而用户以为自己指定了 yolo（里程碑 89）。
		if err := validateMode(modeArg); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 1
		}
		cfg.Mode = modeArg
	}
	if provArg != "" {
		cfg.DefaultProvider = provArg
		if err := cfg.ResolveProvider(); err != nil {
			fmt.Fprintf(os.Stderr, "provider 错误: %v\n", err)
			return 1
		}
	}
	if doctorArg {
		return runDoctor(cfg, root)
	}
	// 【阶段 4】旁路命令与缺 key 引导：--dump-config 直接打印后退出；缺 key 时给出
	// 具体到"哪个 provider、用哪个环境变量、完整 config.toml 长什么样"的引导后退出。
	// 这几个分支都是"打完就 return"，不进入下面的重型装配。
	// 边界值必须校验。
	//
	// 缺陷（里程碑 101，由 happy 自己做代码审查时发现）：
	// Guard 只判断 `Boundary == BoundaryWorkspace`，其余一律当 global——
	// 于是 `--boundary bogus`（或 --boundary globl 这种拼写错误）
	// **静默放宽成全盘可读、越界写转 Ask**。
	// 和 --mode 的严格校验不对称：mode 拼错会报错，boundary 拼错会放开权限。
	if !validBoundary(boundaryArg) {
		fmt.Fprintf(os.Stderr, "未知边界 %q，可用: workspace | global\n", boundaryArg)
		return 1
	}

	if dumpCfg {
		dump(cfg, root, boundaryArg)
		return 0
	}
	if cfg.Provider.APIKey == "" && needsKey(cfg.Provider.BaseURL) {
		// 提示必须和"当前使用的 provider"对齐。
		//
		// 真实缺陷（里程碑 66）：用户配了 default_provider = "commandcode"，
		// 提示仍写 DEEPSEEK_API_KEY。用户照着设了，key 被发往 commandcode
		// 端点，直接 401——提示把人带偏了。
		env := cfg.Provider.APIKeyEnv
		if env == "" {
			env = "DEEPSEEK_API_KEY"
		}
		fmt.Fprintf(os.Stderr, "缺少 API key（当前 provider: %s）\n", describeProvider(cfg))
		fmt.Fprintf(os.Stderr, "  方式一：在配置里加 api_key（完整的 config.toml 长这样）：\n")
		// 里程碑 160：只说"加 api_key"不够。
		// 新用户不知道要 [providers.xxx] 段，也不知道要配 default_provider——
		// 实测：只写 [providers.deepseek] 而不写 default_provider 时，
		// 配置根本不会生效，dump-config 仍显示"api key: (未设置)"，
		// 用户会以为是 key 的问题，实际是没选中这个 provider。
		fmt.Fprintf(os.Stderr, "      default_provider = %q\n", "mykey")
		fmt.Fprintf(os.Stderr, "      [providers.mykey]\n")
		fmt.Fprintf(os.Stderr, "      base_url = %q\n", cfg.Provider.BaseURL)
		fmt.Fprintf(os.Stderr, "      model    = %q\n", cfg.Provider.Model)
		fmt.Fprintf(os.Stderr, "      api_key  = %q\n", "sk-...")
		fmt.Fprintf(os.Stderr, "  方式二：设置环境变量 %s\n", env)
		fmt.Fprintf(os.Stderr, "    Windows:  setx %s \"your-key\"\n", env)
		fmt.Fprintf(os.Stderr, "    Unix:     export %s=your-key\n", env)
		// 自定义 provider 沿用默认环境变量名会让人以为"这是 DeepSeek 专用的"，
		// 说清楚它只是 key 的来源，内容由 provider 决定。
		if !strings.Contains(strings.ToLower(cfg.Provider.BaseURL), "deepseek") {
			fmt.Fprintf(os.Stderr, "    （变量名是默认值；它的值会发给上面这个端点）\n")
		}
		fmt.Fprintf(os.Stderr, "\n  配置文件：%s\n", filepath.Join(happyHome(), "config.toml"))
		fmt.Fprintf(os.Stderr, "  查看当前合并后的配置：happy --dump-config\n")
		return 1
	}

	// 【阶段 5】核心组装：把各组件按依赖顺序装配起来。
	// 装配：provider（OpenAI 兼容客户端）→ model（llm 适配）→ 工具注册表 → …
	provider := openai.New(cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model)
	model := llm.AsModel(provider, cfg.Provider.Model)

	// 模型切换状态（里程碑 179，/model 命令）。
	// curModel/curProvName 可变：makeSess 每次读它们，切换后重建即生效。
	curModel := model
	curProvName := firstNonEmpty(cfg.Provider.Name, cfg.DefaultProvider, "(顶层)")

	registry := tools.NewRegistry()
	registry.Add(&tools.Read{Root: root})
	registry.Add(&tools.Glob{Root: root})
	registry.Add(&tools.Grep{Root: root})
	registry.Add(&tools.Edit{Root: root})
	registry.Add(&tools.Write{Root: root})
	registry.Add(&tools.Bash{Root: root})

	// subagent（docs/04 §4）：独立只读工具集，上下文隔离
	if cfg.Subagent {
		subTools := tools.NewRegistry()
		subTools.Add(&tools.Read{Root: root})
		subTools.Add(&tools.Glob{Root: root})
		subTools.Add(&tools.Grep{Root: root})
		registry.Add(&subagentTool{
			cfg: core.SubagentConfig{
				Model:         model,
				Tools:         tools.AsRunner(subTools),
				MaxTurns:      30,
				MaxTokens:     cfg.MaxOutput,
				ContextBudget: cfg.Provider.ContextSize * 60 / 100,
			},
		})
	}

	// MCP servers（docs/09）
	ctx := context.Background()
	var mcpClients []*mcp.Client
	defer func() {
		for _, c := range mcpClients {
			c.Close()
		}
	}()
	for _, sc := range cfg.MCPServers {
		if !sc.Enabled {
			continue
		}
		client, err := mcp.Connect(ctx, mcp.Server{
			Name: sc.Name, Command: sc.Command, Args: sc.Args, Env: sc.Env,
		})
		if err != nil {
			// 单个 server 起不来不拖垮主程序（docs/09 §2）
			fmt.Fprintf(os.Stderr, "[mcp] %s 启动失败: %v\n", sc.Name, err)
			continue
		}
		bridge := mcp.NewBridge(client, sc.Prefix, 400)
		added := 0
		for _, t := range bridge.Tools() {
			registry.Add(t)
			added++
		}
		mcpClients = append(mcpClients, client)
		if verbose {
			fmt.Fprintf(os.Stderr, "[mcp] %s 已连接，注册 %d 个工具\n", sc.Name, added)
		}
	}

	// 权限守卫 + 快照 + 钩子
	guard, err := perm.NewGuard(perm.Policy{
		Root:     root,
		Boundary: perm.Boundary(boundaryArg),
		ReadOnly: cfg.Mode == "plan",
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化权限守卫失败: %v\n", err)
		return 1
	}
	// 数据目录必须可用，否则 agent 会"正常工作"但什么都没存下来。
	//
	// 真实缺陷（里程碑 68）：HAPPY_HOME 指向一个文件（或没有写权限）时，
	// agent 照常改文件、工具照常显示"✓ 完成"，但快照、会话、undo 索引
	// 全部静默丢失——用户以为一切正常，实际 /undo 和 /resume 都用不了。
	//
	// 里程碑 178：原实现对不可写目录直接 return 1，导致程序根本起不来。
	// 实测在受限环境（沙箱 / 无家目录写权限）下 `happy.exe` 一启动就失败，
	// 用户连 REPL 都进不去。改为：
	//   - 未显式设置 HAPPY_HOME 时，回退到 <workspace>/.happy，回退成功则继续运行；
	//   - 显式设置了 HAPPY_HOME 却不可写，才硬失败（用户明确指定，报错纠错更合理）。
	if err := resolveDataDir(root); err != nil {
		fmt.Fprintf(os.Stderr, "数据目录不可用：%v\n", err)
		fmt.Fprintf(os.Stderr, "  happy 需要在这里保存会话与快照（用于 /undo 和 /resume）\n")
		fmt.Fprintf(os.Stderr, "  HAPPY_HOME 是否指向了一个文件，或该位置是否有写权限？\n")
		return 1
	}

	snapDir := filepath.Join(happyHome(), "snapshots")
	snap := session.NewSnapshot(snapDir, fmt.Sprintf("s%d", time.Now().Unix()))

	// 结构化文件日志（docs/08 §5）。
	//
	// 此前项目只有崩溃日志，正常的诊断信息全靠 --verbose 打到 stderr，
	// 一旦关了终端就无处可查。这里补上真正的日志系统：
	//   - 写到 <HAPPY_HOME>/logs/happy.log（JSON 行），不污染 stdout（属于 TUI）；
	//   - 级别默认 INFO，HAPPY_LOG=debug 打开 DEBUG；
	//   - 按大小滚动（10MB，保留 5 个）。
	// 日志不是核心功能，初始化失败不能让程序起不来：降级为丢弃日志并提示一句。
	logger, logErr := logx.Setup(logx.Options{
		Dir:   filepath.Join(happyHome(), "logs"),
		Level: os.Getenv("HAPPY_LOG"),
	})
	appLog = logger
	logx.SetDefault(logger)
	defer func() { _ = logger.Close() }()
	if logErr != nil {
		fmt.Fprintf(os.Stderr, "提示：文件日志未启用（%v），其余功能不受影响\n", logErr)
	}
	logger.Info("启动", "根目录", root, "模式", cfg.Mode, "verbose", verbose)
	if verbose && logger.Path() != "" {
		fmt.Fprintf(os.Stderr, "[log] 文件日志: %s（级别 %s）\n", logger.Path(), levelOrDefault(os.Getenv("HAPPY_LOG")))
	}

	// 界面语言：环境变量 HAPPY_LANG 优先，其次读持久化的 <HAPPY_HOME>/lang，默认中文。
	initLang()

	var approver perm.Approver
	switch {
	case yoloArg || cfg.Mode == "yolo" || cfg.Mode == "goal":
		approver = tui.AutoApprover{}
	case single != "" && !interactiveTerminal():
		approver = tui.DenyApprover{}
	default:
		approver = tui.NewConsoleApprover()
	}
	gate := perm.NewGate(guard, approver, perm.Mode(cfg.Mode))
	hook := policy.NewHook(gate, snap, root)
	// undo 索引必须按工作区隔离。
	//
	// 真实缺陷（里程碑 59）：索引原本固定在 <HAPPY_HOME>/snapshots/undo-index.json，
	// 所有项目共用一个回滚栈。实测在项目 B 里执行 /undo，
	// **回滚了项目 A 的文件**——用户以为在操作 B，实际改了 A。
	undoIdxName := "undo-index-" + workspaceKey(root) + ".json"

	// 快照自动清理（docs/08 §1.4）。
	// 背景：备份只增不减，实测改一个 5KB 文件 30 轮就积累 287KB。
	// 只删"超过保留期且没有被任何 undo 索引引用"的备份——可回滚的必须留着。
	autoCleanSnapshots(snapDir)
	undo := NewUndoStack(snap, filepath.Join(snapDir, undoIdxName))
	hook.SetObserver(func(path string) { undo.Note(path) })

	// Bash 改动的告知（里程碑 165）。
	//
	// Bash 没有快照能力，它删掉/改掉的文件 /undo 救不回来。
	// 四轮安全加固都是靠"事前枚举危险命令"，但枚举必然有遗漏；
	// 这里是**事后兜底**：不管命令怎么写，只要文件变了就告诉用户。
	//
	// 只在交互模式提示（单次任务没有后续交互，提示了也没用）。
	var bashChanges []string
	hook.SetBashChangeObserver(func(added, removed, modified []string, omitted int) {
		for _, p := range removed {
			bashChanges = append(bashChanges, "删除 "+relTo(root, p))
		}
		for _, p := range modified {
			bashChanges = append(bashChanges, "修改 "+relTo(root, p))
		}
		for _, p := range added {
			bashChanges = append(bashChanges, "新建 "+relTo(root, p))
		}
		// 截断时必须说明还有多少，否则用户以为就这些（里程碑 166）。
		if omitted > 0 {
			bashChanges = append(bashChanges, fmt.Sprintf("…另有 %d 个文件未列出", omitted))
		}
	})

	planMode := cfg.Mode == "plan"

	// 破甲：加载状态与文本
	pojiaStore := pojia.NewStore(happyHome())
	pojia.SetTextDir(filepath.Join(happyHome(), "pojia"))
	pojiaState := pojiaStore.Get()
	if pojiaArg != nil {
		pojiaState.Enabled = *pojiaArg
		pojiaState = pojiaStore.Set(pojiaState)
	}

	middle := prompt.Build(prompt.Env{
		CWD:      root,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		HasGit:   isGit(root),
		GitInfo:  gitInfo(root),
		BuildEnv: prompt.DetectBuildEnv(root),
	})

	// repo map：附加到中间块（docs/04 §2）
	if !planMode && cfg.RepoMap {
		if rm, err := repomap.Build(root); err == nil {
			if text := rm.Render(cfg.RepoMapBudget); text != "" {
				middle += "\n\n" + text
				if verbose {
					f, s := rm.Stats()
					fmt.Fprintf(os.Stderr, "[repomap] %d 文件, %d 符号\n", f, s)
				}
			} else if verbose {
				fmt.Fprintf(os.Stderr, "[repomap] 没有找到可索引的符号（目录是空的，或全是未支持的语言）\n")
			}
		} else if verbose {
			// 里程碑 103：原来这里静默丢弃 error，用户配错 root 时
			// 只会看到"项目里没有符号"，无法判断是路径问题还是真没符号。
			fmt.Fprintf(os.Stderr, "[repomap] %v\n", err)
		}
	}

	// 破甲组装：persona + middle + anchor（docs/11 §2.3）
	system := pojia.BuildText(pojiaState, middle)
	if verbose && pojiaState.Enabled {
		fmt.Fprintf(os.Stderr, "[pojia] 已启用（persona=%v anchor=%v guard=%v profile=%s）\n",
			pojiaState.Persona, pojiaState.Anchor, pojiaState.Guard, pojiaState.Profile)
	}

	var pojiaGuard core.Guard
	// 保留具体类型引用：/pojia stats 需要读计数器（docs/00 验收项）
	var pojiaGuardImpl *pojia.Guard
	if pojiaState.Enabled && pojiaState.Guard {
		pojiaGuardImpl = pojia.NewGuard(pojia.DefaultConfig())
		pojiaGuard = pojia.AsGuard(pojiaGuardImpl)
	}

	runner := tools.AsRunnerWithHook(registry, hook)

	// T5 成本预算（未配置时不启用）
	var costTracker *core.CostTracker
	if cfg.MaxBudgetUSD > 0 {
		costTracker = &core.CostTracker{
			InputPerMillion:  cfg.PriceInPerM,
			OutputPerMillion: cfg.PriceOutPerM,
			Budget:           cfg.MaxBudgetUSD,
		}
		if verbose {
			fmt.Fprintf(os.Stderr, "[cost] 预算 $%.4f（输入 $%.4f/M，输出 $%.4f/M）\n",
				cfg.MaxBudgetUSD, cfg.PriceInPerM, cfg.PriceOutPerM)
		}
	}

	// 上下文预算：默认按模型窗口的 70% 给历史
	budget := cfg.ContextBudget
	if budget <= 0 {
		budget = cfg.Provider.ContextSize * 70 / 100
	}

	// 会话持久化
	store := session.NewStore(happyHome(), root)
	_ = store.Ensure(root)
	// 会话保留策略（docs/08 §1.4）：30 天或最近 50 个，两者叠加才算可删。
	// 静默执行，用户无感。
	_, _, _ = store.CleanSessions(session.DefaultSessionRetention())
	sid := fmt.Sprintf("s%d", time.Now().UnixNano())

	var restored []session.Record
	if lastArg {
		entry, err := store.LastEntry()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 2
		}
		rec, err := store.LoadRecords(*entry)
		if err != nil {
			fmt.Fprintf(os.Stderr, "加载会话失败: %v\n", err)
			return 2
		}
		restored = rec
		if verbose {
			fmt.Fprintf(os.Stderr, "[session] 恢复 %s（%d 条记录）\n", entry.ID, len(rec))
		}
	}

	if single != "" {
		// 【阶段 6①】单次任务：无交互跑一轮，把事件渲染到 stdout，结束后收尾落盘后退出。
		var out *os.File = os.Stdout
		w := bufio.NewWriter(out)
		sink := func(e core.Event) { renderEvent(w, e) }

		// goal 模式：判据写入 system prompt（docs/14 §4.2）
		goalObjective := ""
		taskSystem := system
		if cfg.Mode == "goal" {
			goalObjective = single
			taskSystem = core.BuildGoalSystem(system, single)
			if verbose {
				fmt.Fprintf(os.Stderr, "[goal] 判据: %s\n", single)
			}
		}

		// 会话记录器要在 session 之前就绪——工具调用需要**即时落盘**。
		//
		// 里程碑 92 的教训：原来把 tool_call 堆在内存里，等 Run 结束才写。
		// 但 Ctrl+C / 超时强杀时进程到不了收尾逻辑，记录全丢。
		// 单次任务路径当时漏改，本轮补上。
		var writer *session.Writer
		if wr, wErr := store.NewSession(root, cfg.Provider.Model); wErr != nil {
			if verbose {
				fmt.Fprintf(os.Stderr, "[session] 无法记录会话: %v\n", wErr)
			}
		} else {
			writer = wr
			if err := writer.Append(session.Record{T: "user", Text: single}); err != nil {
				fmt.Fprintf(os.Stderr, "[警告] 无法记录用户输入: %v\n", err)
			}
		}
		recOrder := 0
		recSink := func(e core.Event) {
			if writer != nil {
				var r session.Record
				switch e.Kind {
				case core.EvToolStart:
					if e.ToolStart != nil {
						r = session.Record{T: "tool_call", CallID: e.ToolStart.CallID,
							ID: e.ToolStart.Name, Text: e.ToolStart.Args}
					}
				case core.EvToolEnd:
					if e.ToolEnd != nil {
						r = session.Record{T: "tool_result", CallID: e.ToolEnd.CallID,
							ID: e.ToolEnd.Name, Content: e.ToolEnd.Content,
							IsError: e.ToolEnd.IsError}
					}
				}
				if r.T != "" {
					if err := writer.Append(r); err != nil && recOrder == 0 {
						recOrder = 1
						fmt.Fprintf(os.Stderr, "[警告] 工具记录写入失败: %v\n", err)
					}
				}
			}
			if sink != nil {
				sink(e)
			}
		}

		sess := core.NewSession(core.LoopConfig{
			Model:         model,
			Tools:         runner,
			System:        taskSystem,
			MaxTurns:      cfg.MaxTurns,
			MaxTokens:     cfg.MaxOutput,
			ContextBudget: budget,
			Summarizer:    &core.Summarizer{Model: model},
			SummarizerFor: func() *core.Summarizer {
				return &core.Summarizer{Model: model}
			},
			Cost:      costTracker,
			Guard:     pojiaGuard,
			SessionID: sid,
			PlanMode:  planMode,
			OnEvent:   recSink,
		})
		restoreHistory(sess, restored)

		var res core.TurnResult
		if cfg.Mode == "goal" && goalObjective != "" {
			var met bool
			res, met = sess.RunGoal(ctx, single, core.GoalConfig{
				Objective: goalObjective, MaxTurns: cfg.MaxTurns,
				MaxDuration: time.Duration(cfg.GoalMaxMinutes) * time.Minute,
			})
			if verbose {
				fmt.Fprintf(os.Stderr, "[goal] 完成=%v 结束原因=%s\n", met, res.Reason)
			}
			fmt.Fprintf(w, "\n%s\n", statusLine(met))
		} else {
			res = sess.Run(ctx, single)
		}
		// Bash 改动的告知（里程碑 165）。
		//
		// **单次任务不经过 liveSession**，所以那里的提示在这里不会出现。
		// 这又是"多路径只改一条"——第一次我把它加在 liveSession.Run，
		// 端到端一测发现单次模式没有提示。
		if len(bashChanges) > 0 {
			fmt.Fprintf(w, "\n%s\n", core.BashChangeHeader)
			for _, it := range bashChanges {
				fmt.Fprintf(w, "  · %s\n", it)
			}
			bashChanges = nil
		}
		w.Flush()

		if writer != nil {
			// 工具调用已在 recSink 里即时写过，这里只补收尾记录。
			// 写不进去 = 这次对话没保存，必须让用户知道，
			// 而不是等到想 --last / --resume 时才发现（里程碑 69）。
			var recFailed error
			writer.NoteTurn(single)
			if err := writer.Append(session.Record{T: "assistant", Text: res.Final, Reason: res.Reason}); err != nil && recFailed == nil {
				recFailed = err
			}
			if err := writer.Close(); err != nil && recFailed == nil {
				recFailed = err
			}
			if err := store.SetLast(writer.ID()); err != nil && recFailed == nil {
				recFailed = err
			}
			if recFailed != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 会话记录未能完整保存（--last / --resume 可能取不到这次对话）: %v\n", recFailed)
			}
		}
		if res.Reason == "error" {
			return 1
		}
		return 0
	}

	// 【阶段 6②】REPL：构造 liveSession（REPL 通过它间接操作 session/undo/provider 等），
	// 再把一堆回调（rebuild/rebuildSystem/modelStatus/switchModel/provider*…）挂上去，
	// 最后 repl.Loop() 进入交互循环。这些回调是 REPL 包与 main 装配逻辑之间的**边界**：
	// REPL 只管输入与渲染，任何"要碰 core/main 内部状态"的动作都通过这里的闭包注入。
	// 基础状态：mode/boundary/破甲/undo/store 等直接注入 liveSession。
	live := &liveSession{
		mode: cfg.Mode, boundary: boundaryArg, pojia: pojiaState.Enabled,
		undo: undo, store: store, goalMaxMinutes: cfg.GoalMaxMinutes,
		pojiaGuardImpl: pojiaGuardImpl, sessionID: sid, snapDir: snapDir,
		thinking:    loadThinking(), // /think 跨重启记忆
		bashChanges: &bashChanges,
	}

	// session 工厂：模式切换时重建，但必须**继承当前对话历史**，
	// 否则切换模式会丢失上下文（真实 bug：切 /mode plan 后模型忘记之前说过的话）。
	var makeSess func(mode string, sink func(core.Event), carry []core.Message) *core.Session
	makeSess = func(mode string, sink func(core.Event), carry []core.Message) *core.Session {
		s := core.NewSession(core.LoopConfig{
			Model:         curModel,
			Tools:         runner,
			System:        system,
			MaxTurns:      cfg.MaxTurns,
			MaxTokens:     cfg.MaxOutput,
			ContextBudget: budget,
			Summarizer:    &core.Summarizer{Model: curModel},
			// 动态摘要路由：每次摘要使用"当前模型"（切换后即最后生效的那个）。
			// 参照 DSH——用最后答话的路由摘要，避免用溢出模型总结自己的溢出。
			SummarizerFor: func() *core.Summarizer {
				if curModel == nil {
					return nil
				}
				return &core.Summarizer{Model: curModel}
			},
			Cost:            costTracker,
			Guard:           pojiaGuard,
			SessionID:       sid,
			PlanMode:        mode == "plan",
			OnEvent:         sink,
			ReasoningEffort: live.thinking,
		})
		// carry 为空时回落到启动时恢复的历史（--last 场景）
		if len(carry) > 0 {
			for _, m := range carry {
				s.History().Append(m)
			}
		} else {
			restoreHistory(s, restored)
		}
		return s
	}

	repl := tui.New(live, "")
	// sink 链：先让 liveSession 记录工具调用（供 /resume 恢复），再交给 REPL 渲染。
	// 真实缺陷：此前只落盘 user/assistant 文本，恢复会话后 agent 不知道自己读过什么。
	replSink := repl.EventSink()
	sink := func(e core.Event) {
		live.RecordToolEvent(e)
		replSink(e)
	}
	sess := makeSess(cfg.Mode, sink, nil)
	live.sess = sess

	// Ctrl+C：第一次取消当前 turn，第二次退出（docs/02 §4 T2）
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		for range sigCh {
			if live.CancelTurn() {
				fmt.Fprintln(os.Stderr, "\n[已取消当前任务，再按一次 Ctrl+C 退出]")
			} else {
				fmt.Fprintln(os.Stderr, "\n[退出]")
				os.Exit(130)
			}
		}
	}()
	// 切换模式时把当前历史带过去
	live.rebuild = func(mode string) *core.Session {
		var carry []core.Message
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
		}
		return makeSess(mode, sink, carry)
	}
	// 破甲开关变化时：按新状态重算 system（含/不含 persona+anchor），保留历史重建会话。
	// 里程碑 204：修 "/pojia on 后仍拒答"——原来只装 guard、不重建 System。
	live.rebuildSystem = func(pojiaOn bool) *core.Session {
		st := pojiaState
		st.Enabled = pojiaOn
		system = pojia.BuildText(st, middle) // 更新闭包 system
		var carry []core.Message
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
		}
		return makeSess(live.mode, sink, carry)
	}

	// /model：展示与切换 provider（里程碑 179）。
	live.modelStatus = func() tui.ModelStatusInfo {
		names := make([]string, 0, len(cfg.Providers))
		for n := range cfg.Providers {
			names = append(names, n)
		}
		sort.Strings(names)
		return tui.ModelStatusInfo{
			Current:     curProvName,
			Model:       cfg.Provider.Model,
			BaseURL:     cfg.Provider.BaseURL,
			APIKey:      cfg.Provider.APIKey,
			Choices:     names,
			Switchable:  len(names) > 0,
			ContextSize: cfg.Provider.ContextSize,
		}
	}
	live.switchModel = func(name string) error {
		if name == curProvName {
			return fmt.Errorf("已经是 %s", name)
		}
		pc, ok := cfg.Providers[name]
		if !ok {
			return fmt.Errorf("没有名为 %q 的 provider（可用: %s）",
				name, strings.Join(providerNames(cfg), ", "))
		}
		// 解析该 provider 的 key：优先环境变量，回退直接填写值。
		key := pc.APIKey
		if pc.APIKeyEnv != "" {
			if v := os.Getenv(pc.APIKeyEnv); v != "" {
				key = v
			}
		}
		if key == "" {
			return fmt.Errorf("provider %q 缺少 API key（检查 %s 环境变量或配置里的 api_key）",
				name, firstNonEmpty(pc.APIKeyEnv, "api_key"))
		}
		baseURL := firstNonEmpty(pc.BaseURL, cfg.Provider.BaseURL)
		modelName := firstNonEmpty(pc.Model, cfg.Provider.Model)
		if baseURL == "" || modelName == "" {
			return fmt.Errorf("provider %q 的 base_url 或 model 为空", name)
		}
		// 重新装配 model 与会话（继承当前历史）。
		np := openai.New(baseURL, key, modelName)
		curModel = llm.AsModel(np, modelName)
		curProvName = name
		cfg.Provider.BaseURL = baseURL
		cfg.Provider.Model = modelName
		cfg.Provider.APIKey = key

		var carry []core.Message
		live.mu.Lock()
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
		}
		mode := live.mode
		live.mu.Unlock()
		ns := makeSess(mode, sink, carry)
		live.mu.Lock()
		live.sess = ns
		live.mu.Unlock()
		return nil
	}
	// /model <名字> / /model 菜单：只换当前供应商的模型，不换供应商。
	live.setModel = func(model string) error {
		model = strings.TrimSpace(model)
		if model == "" {
			return fmt.Errorf("模型名不能为空")
		}
		if model == cfg.Provider.Model && curProvName == cfg.Provider.Name {
			return fmt.Errorf("已经是 %s", model)
		}
		baseURL := cfg.Provider.BaseURL
		key := cfg.Provider.APIKey
		if key == "" && cfg.Provider.APIKeyEnv != "" {
			key = os.Getenv(cfg.Provider.APIKeyEnv)
		}
		if baseURL == "" {
			return fmt.Errorf("当前供应商 %q 缺少 base_url", curProvName)
		}
		if key == "" {
			return fmt.Errorf("当前供应商 %q 缺少 API key", curProvName)
		}
		// 用同样的网关与 key，仅换模型名重建会话（继承历史）。
		np := openai.New(baseURL, key, model)
		curModel = llm.AsModel(np, model)
		cfg.Provider.Model = model

		var carry []core.Message
		live.mu.Lock()
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
		}
		mode := live.mode
		live.mu.Unlock()
		ns := makeSess(mode, sink, carry)
		live.mu.Lock()
		live.sess = ns
		live.mu.Unlock()
		return nil
	}
	// /provider：查看、新增、删除供应商配置（里程碑 180）。
	cfgPath := config.DefaultConfigPath()
	live.providerList = func() []tui.ProviderEntry {
		names := make([]string, 0, len(cfg.Providers))
		for n := range cfg.Providers {
			names = append(names, n)
		}
		sort.Strings(names)
		out := make([]tui.ProviderEntry, 0, len(names))
		for _, n := range names {
			p := cfg.Providers[n]
			hasKey := p.APIKey != ""
			if p.APIKeyEnv != "" && os.Getenv(p.APIKeyEnv) != "" {
				hasKey = true
			}
			out = append(out, tui.ProviderEntry{
				Name:    n,
				Model:   p.Model,
				BaseURL: p.BaseURL,
				KeyEnv:  p.APIKeyEnv,
				HasKey:  hasKey,
				Current: n == curProvName,
			})
		}
		return out
	}
	live.providerAdd = func(e tui.ProviderEntry) error {
		if e.Name == "" {
			return fmt.Errorf("名字不能为空")
		}
		pc := config.ProviderConfig{
			Name:        e.Name,
			Kind:        "openai",
			BaseURL:     e.BaseURL,
			Model:       e.Model,
			APIKey:      e.APIKey, // 从交互拿到；若用 env 则 APIKey 为空、APIKeyEnv 非空
			APIKeyEnv:   e.KeyEnv,
			ContextSize: e.ContextSize, // /models 探针自动获取；0 表示未探测到
		}
		if err := config.UpsertProvider(cfgPath, pc, false); err != nil {
			return err
		}
		// 同步更新内存配置，使下次 /provider 与 /model 立即看到。
		cfg.Providers[e.Name] = pc
		return nil
	}
	live.providerRemove = func(name string) error {
		if name == curProvName {
			return fmt.Errorf("不能删除当前正在使用的 provider %q（先用 /model 切走）", name)
		}
		ok, err := config.RemoveProvider(cfgPath, name)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("没有名为 %q 的 provider", name)
		}
		delete(cfg.Providers, name)
		return nil
	}
	live.fetchModels = func(baseURL, apiKey string) ([]string, error) {
		return openai.ListModels(context.Background(), baseURL, apiKey)
	}
	live.fetchModelCaps = func(baseURL, apiKey string) ([]tui.ModelCaps, error) {
		raw, err := openai.FetchModelCaps(context.Background(), baseURL, apiKey)
		if err != nil {
			return nil, err
		}
		out := make([]tui.ModelCaps, 0, len(raw))
		for _, m := range raw {
			out = append(out, tui.ModelCaps{ID: m.ID, ContextLimit: m.ContextLimit, OutputLimit: m.OutputLimit})
		}
		return out, nil
	}
	live.providerDisable = func(name string, disabled bool) error {
		pc, ok := cfg.Providers[name]
		if !ok {
			return fmt.Errorf("没有名为 %q 的 provider", name)
		}
		if disabled && name == curProvName {
			return fmt.Errorf("不能禁用当前正在使用的 provider %q（先用 /model 切走）", name)
		}
		pc.Disabled = disabled
		if err := config.UpsertProvider(cfgPath, pc, false); err != nil {
			return err
		}
		cfg.Providers[name] = pc
		return nil
	}
	live.providerUpdate = func(name string, e tui.ProviderEntry) error {
		pc, ok := cfg.Providers[name]
		if !ok {
			return fmt.Errorf("没有名为 %q 的 provider", name)
		}
		// 只覆盖用户改了的部分（空值保持原样）。
		if e.BaseURL != "" {
			pc.BaseURL = e.BaseURL
		}
		if e.Model != "" {
			pc.Model = e.Model
		}
		if e.APIKey != "" {
			pc.APIKey = e.APIKey
			pc.APIKeyEnv = "" // 改成明文 key 时清掉旧的 env 引用
		}
		if e.KeyEnv != "" {
			pc.APIKeyEnv = e.KeyEnv
			pc.APIKey = "" // 改成 env 时清掉明文
		}
		if e.ContextSize > 0 {
			pc.ContextSize = e.ContextSize // /models 探针探测到的上下文窗口
		}
		if err := config.UpsertProvider(cfgPath, pc, false); err != nil {
			return err
		}
		cfg.Providers[name] = pc
		// 若改的正是当前 provider，重建 model/会话让改动立即生效。
		if name == curProvName {
			key := pc.APIKey
			if pc.APIKeyEnv != "" {
				if v := os.Getenv(pc.APIKeyEnv); v != "" {
					key = v
				}
			}
			np := openai.New(pc.BaseURL, key, pc.Model)
			curModel = llm.AsModel(np, pc.Model)
			cfg.Provider.BaseURL = pc.BaseURL
			cfg.Provider.Model = pc.Model
			cfg.Provider.APIKey = key
			var carry []core.Message
			live.mu.Lock()
			if live.sess != nil {
				carry = live.sess.History().Snapshot()
			}
			mode := live.mode
			live.mu.Unlock()
			ns := makeSess(mode, sink, carry)
			live.mu.Lock()
			live.sess = ns
			live.mu.Unlock()
		}
		return nil
	}
	live.providerDefault = func(name string) error {
		pc, ok := cfg.Providers[name]
		if !ok {
			return fmt.Errorf("没有名为 %q 的 provider", name)
		}
		if pc.Disabled {
			return fmt.Errorf("provider %q 已禁用，先启用再设为默认", name)
		}
		// 写配置：default_provider = name（保留其它内容）。
		if err := config.UpsertProvider(cfgPath, pc, true); err != nil {
			return err
		}
		cfg.DefaultProvider = name
		// 同时切换为当前（复用 switchModel 逻辑）。
		if name == curProvName {
			return nil
		}
		key := pc.APIKey
		if pc.APIKeyEnv != "" {
			if v := os.Getenv(pc.APIKeyEnv); v != "" {
				key = v
			}
		}
		if key == "" {
			return fmt.Errorf("provider %q 缺少 API key，无法切换过去（已写入默认，下次启动需补 key）", name)
		}
		np := openai.New(pc.BaseURL, key, pc.Model)
		curModel = llm.AsModel(np, pc.Model)
		curProvName = name
		cfg.Provider.BaseURL = pc.BaseURL
		cfg.Provider.Model = pc.Model
		cfg.Provider.APIKey = key
		var carry []core.Message
		live.mu.Lock()
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
		}
		mode := live.mode
		live.mu.Unlock()
		ns := makeSess(mode, sink, carry)
		live.mu.Lock()
		live.sess = ns
		live.mu.Unlock()
		return nil
	}
	// goal 模式：判据变化时重建 session 的 system prompt（docs/14 §4.2）
	live.onGoalSet = func(obj string) {
		if obj == "" {
			return
		}
		base := pojia.BuildText(pojiaState, middle)
		withGoal := core.BuildGoalSystem(base, obj)
		s := core.NewSession(core.LoopConfig{
			Model: model, Tools: runner, System: withGoal,
			MaxTurns: cfg.MaxTurns, MaxTokens: cfg.MaxOutput,
			ContextBudget: budget, Cost: costTracker, Guard: pojiaGuard, SessionID: sid,
			OnEvent: sink,
		})
		restoreHistory(s, restored)
		live.mu.Lock()
		live.sess = s
		live.mu.Unlock()
	}
	live.loader = func(recs []session.Record) *core.Session {
		// /resume：用磁盘记录恢复，不继承当前历史
		s := makeSess(live.Mode(), sink, nil)
		s.History().Reset()
		restoreHistory(s, recs)
		return s
	}

	// 欢迎页
	repl.Banner = tui.RenderWelcome(tui.WelcomeInfo{
		Workspace: root,
		Branch:    gitBranch(root),
		Changes:   gitChanges(root),
		Model:     cfg.Provider.Model,
		LastInfo:  lastInfo(restored),
		Mode:      cfg.Mode,
		Pojia:     pojiaState.Enabled,
	})

	writer, wErr := store.NewSession(root, cfg.Provider.Model)
	if wErr != nil {
		if verbose {
			fmt.Fprintf(os.Stderr, "[session] 无法记录会话: %v\n", wErr)
		}
		writer = nil
	} else {
		live.SetWriter(writer)
		live.SetWorkspace(root)
		defer writer.Close()
	}
	if err := repl.Loop(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "REPL 错误: %v\n", err)
		return 1
	}
	return 0
}

// gitBranch 返回当前分支。
func gitBranch(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// gitChanges 返回改动摘要。
func gitChanges(dir string) string {
	out, err := exec.Command("git", "-C", dir, "status", "--short").Output()
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "clean"
	}
	n := len(strings.Split(s, "\n"))
	return fmt.Sprintf("%d 个改动", n)
}

// lastInfo 生成上次会话摘要。
func lastInfo(recs []session.Record) string {
	if len(recs) == 0 {
		return ""
	}
	for _, r := range recs {
		if r.T == "user" && r.Text != "" {
			return clip(r.Text, 30)
		}
	}
	return ""
}

// clip 按**字符（rune）**把 s 截到最多 n 个字符，超长追加省略号 "…"。
// 按 rune 而非字节切，避免把中文等多字节字符切一半变成乱码。
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// statusLine 生成 goal 完成状态行。
func statusLine(met bool) string {
	if met {
		return "🎯 goal 达成"
	}
	return "🎯 goal 未达成（见上方输出）"
}

// restoreHistory 把磁盘上的会话记录回灌到内存历史。
func restoreHistory(sess *core.Session, recs []session.Record) {
	for _, r := range recs {
		switch r.T {
		case "user":
			if r.Text != "" {
				sess.History().Append(core.Message{Role: core.RoleUser, Text: r.Text})
			}
		case "assistant":
			if r.Text != "" {
				sess.History().Append(core.Message{Role: core.RoleAssistant, Text: r.Text})
			}
		case "tool_call":
			// 恢复"我调用过什么工具"，否则 agent 不知道自己读过哪些文件。
			// 用 assistant 消息承载 tool_calls，保持消息序列合法（docs/02 §2.1）。
			args := r.Text
			if args == "" {
				args = "{}"
			}
			sess.History().Append(core.Message{
				Role: core.RoleAssistant,
				ToolCalls: []core.ToolCall{{
					ID: r.CallID, Name: r.ID,
					Args: json.RawMessage(args),
				}},
			})
		case "tool_result":
			sess.History().Append(core.Message{
				Role: core.RoleTool,
				ToolResult: &core.ToolResult{
					CallID: r.CallID, Content: r.Content, IsError: r.IsError,
				},
			})
		}
	}
	// 历史里可能有孤儿 tool 结果或空 assistant，修一遍保证合法
	sess.History().ReplaceAll(core.Sanitize(sess.History().Snapshot()))
}

// happyHome 返回 happy 数据目录。
func happyHome() string {
	if h := os.Getenv("HAPPY_HOME"); h != "" {
		return h
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".happy")
	}
	return ".happy"
}

// initLang 初始化界面语言：环境变量 HAPPY_LANG > 持久化 <HAPPY_HOME>/lang > 默认中文。
func initLang() {
	if v := os.Getenv("HAPPY_LANG"); v != "" {
		i18n.SetLang(v)
		return
	}
	if home := happyHome(); home != "" {
		if b, err := os.ReadFile(filepath.Join(home, "lang")); err == nil {
			i18n.SetLang(strings.TrimSpace(string(b)))
		}
	}
}

// validThinkingLevels 是 /think 可接受的取值。
var validThinkingLevels = map[string]bool{
	"": true, "off": true, "low": true, "medium": true, "high": true,
}

// loadThinking 读取持久化的思考深度（<HAPPY_HOME>/think）。
//
// 此前 /think 只改内存字段，重启即丢——用户设了"high"以为会一直生效，
// 下次启动却静默回到默认。这里按 lang 的同样方式持久化读取。
// 读到的值非法时一律回落空串（默认），避免旧文件里残留脏值影响请求。
func loadThinking() string {
	home := happyHome()
	if home == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(home, "think"))
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if !validThinkingLevels[v] {
		return ""
	}
	return v
}

// interactiveTerminal 判断是否有交互终端（非管道）。
func interactiveTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// needsKey 判断该端点是否**需要** API key：本地回环地址（127.0.0.1 / localhost）
// 视作本地服务（如 Ollama），不需要 key；其余远端端点需要。
func needsKey(baseURL string) bool {
	return !strings.Contains(baseURL, "127.0.0.1") && !strings.Contains(baseURL, "localhost")
}

// banner 生成 REPL 的启动横幅文本（模式 / 模型 / 工作区 + 操作提示）。
func banner(root string, cfg *config.Config) string {
	return fmt.Sprintf("happy agent · 模式 %s · 模型 %s\n工作区 %s\n输入任务开始，/help 查看命令，/quit 退出。",
		cfg.Mode, cfg.Provider.Model, root)
}

// dump 实现 --dump-config：把**合并后**（文件 + 环境变量覆盖）的最终配置打印出来，
// 供用户核对到底加载了什么。API key 会经 maskKey 打码。会额外对两处常见误配给出警告：
// 命名 provider 却没设 default_provider、以及 MCP 段是否被正确读到。
func dump(cfg *config.Config, root, boundary string) {
	fmt.Printf("工作区: %s\n", root)
	fmt.Printf("默认 provider: %s\n", firstNonEmpty(cfg.Provider.Name, cfg.DefaultProvider, "(顶层 provider)"))
	fmt.Printf("provider.kind: %s\n", cfg.Provider.Kind)
	fmt.Printf("provider.base_url: %s\n", cfg.Provider.BaseURL)
	fmt.Printf("provider.model: %s\n", cfg.Provider.Model)
	fmt.Printf("provider.api_key_env: %s\n", cfg.Provider.APIKeyEnv)
	fmt.Printf("api key: %s\n", maskKey(cfg.Provider.APIKey))
	fmt.Printf("modes.mode: %s\n", cfg.Mode)
	if boundary == "" {
		boundary = "workspace"
	}
	fmt.Printf("perm.boundary: %s\n", boundary)
	fmt.Printf("limits.max_turns: %d\n", cfg.MaxTurns)
	fmt.Printf("limits.max_output: %d\n", cfg.MaxOutput)
	fmt.Printf("context.budget: %d\n", cfg.ContextBudget)
	fmt.Printf("limits.max_budget_usd: %.4f\n", cfg.MaxBudgetUSD)
	fmt.Printf("limits.goal_max_minutes: %d\n", cfg.GoalMaxMinutes)
	fmt.Printf("context.repo_map: %v (budget %d)\n", cfg.RepoMap, cfg.RepoMapBudget)
	fmt.Printf("context.subagent: %v\n", cfg.Subagent)
	// 警告：配了命名 provider 却没选默认（里程碑 160）。
	//
	// 实测的坑：用户写 [providers.deepseek] 但不写 default_provider，
	// 配置**不生效**，dump-config 仍显示"api key: (未设置)"。
	// 用户会以为是 key 写错了，其实是没有选中这个 provider。
	if len(cfg.Providers) > 0 && strings.TrimSpace(cfg.DefaultProvider) == "" {
		fmt.Printf("⚠️  已配置 %d 个供应商，但没有 default_provider —— 它们都不会生效\n", len(cfg.Providers))
		fmt.Println("    在配置**最前面**加一行：default_provider = \"<名字>\"")
	}
	if len(cfg.Providers) > 0 {
		fmt.Print("已配置供应商: ")
		names := make([]string, 0, len(cfg.Providers))
		for n := range cfg.Providers {
			names = append(names, n)
		}
		fmt.Println(strings.Join(names, ", "))
	}

	// MCP 服务器也要显示（里程碑 143）。
	// 原来 --dump-config 只打印 provider，MCP 段落写了却看不到——
	// 用户没法确认自己的 [[mcp.servers]] 到底有没有被读到。
	if len(cfg.MCPServers) > 0 {
		fmt.Printf("已配置 MCP 服务器: %d 个\n", len(cfg.MCPServers))
		for _, s := range cfg.MCPServers {
			state := "启用"
			if !s.Enabled {
				state = "禁用"
			}
			fmt.Printf("  - %s (%s): %s %s\n", s.Name, state, s.Command, strings.Join(s.Args, " "))
		}
	} else {
		fmt.Println("已配置 MCP 服务器: 无")
	}
}

// firstNonEmpty 返回第一个非空字符串；全空返回 ""。装配时用来给"优先 X 回退 Y"取值。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// maskKey 只显示前 8 位，避免 dump 时泄露完整 key。
func maskKey(k string) string {
	if k == "" {
		return "(未设置)"
	}
	if len(k) <= 12 {
		return "****"
	}
	return k[:8] + "…" + k[len(k)-4:] + " (" + itoaInt(len(k)) + " 字符)"
}

// itoaInt 把非负 int 转十进制字符串。手写而非 strconv，用于"不引入额外依赖/极简"的场景。
func itoaInt(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// isGit 判断目录下是否存在 .git（即是否为 git 仓库根）。
func isGit(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// gitInfo 生成注入 system prompt 的 git 摘要（branch + 改动数）；非 git 仓库返回空串。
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

// logEvent 把一条 UI 事件归类写入文件日志（docs/08 §5 的关键事件表）。
//
// 只记录“有诊断价值”的事件，跳过高频的文本增量（EvTextDelta），
// 否则日志会被 token 流刷爆。单次任务与 REPL 两条 sink 都调用它，
// 避免历史上反复出现的“只接入了一条渲染路径”缺陷。
func logEvent(e core.Event) {
	switch e.Kind {
	case core.EvToolStart:
		logx.Info("工具调用开始", "工具", e.ToolStart.Name, "轮次", e.Turn)
	case core.EvToolEnd:
		logx.Info("工具调用结束", "工具", e.ToolEnd.Name,
			"退出码", e.ToolEnd.ExitCode, "错误", e.ToolEnd.IsError)
	case core.EvCompacted:
		n := 0
		if e.Text != nil {
			n = len([]rune(e.Text.Delta))
		}
		logx.Info("上下文压缩", "轮次", e.Turn, "摘要字数", n)
	case core.EvPojiaInjected:
		preview := ""
		if e.Text != nil {
			preview = string([]rune(e.Text.Delta))
			if r := []rune(preview); len(r) > 40 {
				preview = string(r[:40]) + "…"
			}
		}
		logx.Info("破甲注入", "轮次", e.Turn, "预览", preview)
	case core.EvTurnFinished:
		if e.Finished != nil {
			logx.Info("回轮结束", "原因", e.Finished.Reason,
				"输入token", e.Finished.InputTokens, "输出token", e.Finished.OutputTokens)
		}
	case core.EvError:
		if e.Err != nil {
			logx.Error("事件错误", "错误", e.Err.Error())
		}
	}
}

// renderEvent 把 core.Event 渲染成**单次任务模式**下的纯文本输出（无 TUI）。
// 每条事件先经 logEvent 记日志，再手写换行/缩进地打印到 w。REPL 模式下走的是
// tui 包自己的 EventSink，与此处是两条独立渲染路径——改事件展示时两处都要动
// （历史上多次踩"只改了一条路径"的坑）。
func renderEvent(w *bufio.Writer, e core.Event) {
	logEvent(e)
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
		// 回合结束时给出 token 用量。
		//
		// 里程碑 135：这两个数一直有（CostTracker 在统计），但从来没展示过。
		// 只在**确实有数据**时才打印，避免 0 token 的噪声
		// （比如纯本地操作、或 provider 不返回 usage）。
		if e.Finished != nil && (e.Finished.InputTokens > 0 || e.Finished.OutputTokens > 0) {
			fmt.Fprintf(w, "\n  %d in / %d out tokens\n",
				e.Finished.InputTokens, e.Finished.OutputTokens)
		}
		if e.Finished != nil && e.Finished.Reason != "completed" {
			// reasonText 可能返回空串（例如 error 已由 EvError 打印过）
			if msg := reasonText(e.Finished); msg != "" {
				fmt.Fprintf(w, "\n[%s]\n", msg)
			}
		}
	case core.EvCompacted:
		// 上下文被压缩时必须告诉用户——否则他会困惑
		// "为什么模型突然不记得前面说过的话了"。
		//
		// 缺陷（里程碑 133）：renderEvent 处理了 7 种事件，
		// 唯独漏了 EvCompacted；REPL 的 sink 同样漏了。
		// 两条路径都静默，用户完全无感。
		n := 0
		if e.Text != nil {
			n = len([]rune(e.Text.Delta))
		}
		fmt.Fprintf(w, "\n  ⌁ 上下文已压缩（摘要 %d 字），后续对话基于摘要继续\n", n)
	case core.EvGoalProgress:
		if e.Text != nil && e.Text.Delta != "" {
			fmt.Fprintf(w, "%s\n", e.Text.Delta)
		}
	case core.EvPojiaInjected:
		preview := ""
		if e.Text != nil {
			runes := []rune(e.Text.Delta)
			if len(runes) > 40 {
				preview = string(runes[:40]) + "…"
			} else {
				preview = string(runes)
			}
		}
		fmt.Fprintf(w, "\n  ↻ 破甲注入: %s\n", preview)
	case core.EvError:
		if e.Err != nil {
			fmt.Fprintf(w, "\n[错误: %v]\n", e.Err)
		}
	}
	w.Flush()
}

// mark 返回工具结果的行首标记：成功 "✓"、失败 "✗"。
func mark(isErr bool) string {
	if isErr {
		return "✗"
	}
	return "✓"
}

// printHelp 打印 --help / -h 的用法说明（各命令行参数与配置位置）。
func printHelp() {
	fmt.Print(`happy - 本地命令行编程助手

用法:
  happy                 进入交互模式
  happy "任务"          单次任务后退出
  happy --mode <m>      指定模式: plan | default | yolo | goal
  happy --plan          等价于 --mode plan（只读）
  happy --yolo          跳过权限确认（越界写与危险命令仍拦截）
  happy --root <path>   指定工作区根
  happy --boundary <b>  路径边界: workspace（默认）| global
  happy --provider <n>  指定使用哪个已配置的 provider
  happy --last          继续上一次会话
  happy --pojia         开启破甲模式（宽松化拒答）
  happy --no-pojia      关闭破甲模式
  happy --pojia-detect  从 stdin 读文本，输出破甲判定: refusal | waterfall | hedge | none（供实验脚本用）
  happy --verbose       输出调试信息到 stderr
  happy --doctor        检查环境（工具链、按键、目录可写）
  happy --dump-config   打印合并后的配置
  happy --help          本帮助
  happy --version       版本

配置:
  全局   ~/.happy/config.toml
  项目   <工作区>/.happy/settings.toml
  环境   HAPPY_MODEL / HAPPY_BASE_URL / HAPPY_MODE
`)
}

// reasonText 把终止原因翻译成中文（单次任务模式用）。
func reasonText(r *core.TurnResult) string {
	switch r.Reason {
	case "max-turns":
		return "已到轮次上限，停止"
	case "no-progress":
		return "连续无进展，停止"
	case "canceled":
		return "已取消"
	case "aborted":
		return "用户中止，任务已停止"
	case "blocked":
		return "目标受阻，已停止"
	case "goal-timeout":
		return "goal 已达时长上限，停止"
	case "turn-timeout":
		return "本轮已运行过久，停止（长任务请用 --mode goal）"
	case "budget-exceeded":
		return "成本预算已用完，停止"
	case "empty-response":
		return "模型返回了空响应（没有内容），可重试或换模型"
	case "error":
		// 错误本身已由 EvError 打印过，这里只补充"内容不完整"的说明，避免重复。
		if r.Final != "" {
			return fmt.Sprintf("上面是已收到的部分回答（%d 字符），不完整", len([]rune(r.Final)))
		}
		return "" // 不重复打印错误
	default:
		return r.Reason
	}
}

// workspaceKey 返回工作区的稳定短标识，用于让 per-workspace 文件互不冲突。
func workspaceKey(root string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
	return hex.EncodeToString(sum[:8])
}

// snapshotRetention 是快照备份的保留期。
const snapshotRetention = 14 * 24 * time.Hour

// autoCleanSnapshots 在启动时清理过期且无引用的快照备份。
// 静默执行：不留可回滚改动的用户不会察觉，也不会被打扰。
func autoCleanSnapshots(snapDir string) {
	keep := referencedBackups(snapDir)
	rep, err := session.Clean(snapDir, snapshotRetention, keep)
	if err != nil {
		return
	}
	if rep.RemovedFiles > 0 {
		session.PruneEmptyDirs(snapDir)
	}
}

// describeProvider 生成"名称 · 模型 · 端点"的可读描述，供错误提示使用。
func describeProvider(cfg *config.Config) string {
	name := cfg.DefaultProvider
	if name == "" {
		name = "默认"
	}
	return fmt.Sprintf("%s · %s · %s", name, cfg.Provider.Model, cfg.Provider.BaseURL)
}

// providerNames 返回所有已配置 provider 名（有序），供 /model 提示与报错。
func providerNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Providers))
	for n := range cfg.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return []string{"(无已配置 provider)"}
	}
	return names
}

// resolveDataDir 确保一个可用的数据目录，必要时回退。
//
// 里程碑 178：数据目录不可写时不再直接让程序起不来。
//
//  1. 显式设置了 HAPPY_HOME → 只认它，不可写就报错（用户明确指定了，
//     静默换目录会让人以为会话存在原处，反而更糟）。
//  2. 未显式设置 → 依次尝试默认的 ~/.happy、<workspace>/.happy、
//     系统临时目录下的 happy-home-<user>。第一个可写的即选定，
//     用 os.Setenv("HAPPY_HOME", ...) 固定下来，让后续 happyHome() 一致。
func resolveDataDir(workspace string) error {
	if explicit := os.Getenv("HAPPY_HOME"); explicit != "" {
		return ensureDataDir(explicit)
	}
	def := happyHome() // ~/.happy
	if err := ensureDataDir(def); err == nil {
		return nil
	}
	// 回退候选：工作区下的 .happy（通常可写），再退系统临时目录。
	cands := []string{}
	if workspace != "" {
		cands = append(cands, filepath.Join(workspace, ".happy"))
	}
	cands = append(cands, filepath.Join(os.TempDir(), "happy-home"))
	var lastErr error
	for _, c := range cands {
		if err := ensureDataDir(c); err == nil {
			_ = os.Setenv("HAPPY_HOME", c)
			fmt.Fprintf(os.Stderr, "提示：默认数据目录 ~/.happy 不可写，已改用 %s\n", c)
			fmt.Fprintf(os.Stderr, "      会话与快照将保存在这里（如需自定义，设置环境变量 HAPPY_HOME）\n")
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("默认目录 %s 不可写，且无可用回退目录", def)
	}
	return lastErr
}

// ensureDataDir 确认数据目录存在、是目录、且可写。
//
// 为什么要做写测试而不只看权限位：Windows 的 ACL 与 Unix 权限位语义不同，
// 只有真写一个文件才能确定"能存"。
func ensureDataDir(dir string) error {
	if dir == "" {
		return fmt.Errorf("路径为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("无法创建 %s: %w", dir, err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("无法访问 %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是一个目录", dir)
	}
	probe := filepath.Join(dir, ".happy-write-probe")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return fmt.Errorf("%s 不可写: %w", dir, err)
	}
	_ = os.Remove(probe)
	return nil
}

// validateMode 校验模式名。
//
// Gate 里对 plan / yolo / goal 的判断都是精确匹配，
// 未知值会静默退化成 default——那会让"我以为切到了 yolo"落空。
// REPL 的 /mode 和命令行的 --mode 都走这里。
func validateMode(m string) error {
	switch m {
	case "plan", "default", "yolo", "goal":
		return nil
	}
	return fmt.Errorf("未知模式 %q，可用: plan | default | yolo | goal", m)
}

// validBoundary 校验路径边界取值。
//
// Guard 里只判断 `Boundary == BoundaryWorkspace`，其余一律当 global，
// 所以任何拼写错误都会**静默放宽**成全盘可读。必须在入口拦掉。
func validBoundary(b string) bool {
	return b == string(perm.BoundaryWorkspace) || b == string(perm.BoundaryGlobal)
}

// relTo 把绝对路径转成相对 root 的形式，方便展示。
// 不在 root 之下时原样返回。
func relTo(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}
