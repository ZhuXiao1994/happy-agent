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
	"sync"
	"time"

	"happy-agent/internal/config"
	"happy-agent/internal/core"
	"happy-agent/internal/homedir"
	"happy-agent/internal/i18n"
	"happy-agent/internal/llm"
	"happy-agent/internal/llm/openai"
	"happy-agent/internal/logx"
	"happy-agent/internal/notify"
	"happy-agent/internal/perm"
	"happy-agent/internal/pojia"
	"happy-agent/internal/prompt"
	"happy-agent/internal/repomap"
	"happy-agent/internal/session"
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

// applyPermMode 把运行模式同步到权限判定器与守卫（里程碑 206）。
//
// 为什么需要单独一步：core.Session 只看创建时传入的 PlanMode（决定模型能看见
// 哪些工具），而**真正的拦截**发生在 perm.Gate / perm.Guard。两者必须一起切，
// 否则出现"工具集是只读的、判定器却是 default"（plan 里弹权限框）或反过来
// （切回 default 后写操作仍被 plan 规则拒绝）。
//
// gate/guard 允许为 nil：早期启动阶段或测试里没有装配权限层时按无操作处理。
func applyPermMode(gate *perm.Gate, guard *perm.Guard, mode string) {
	if gate != nil {
		gate.SetMode(perm.Mode(mode))
	}
	if guard != nil {
		guard.SetReadOnly(mode == "plan")
	}
}

// applyPermModePreservingApproval 切换模式但保留已显式保存的批准档位：
// 进入 plan 时强制 Guard.ReadOnly=true；退出 plan 后恢复保存的批准档位。
func applyPermModePreservingApproval(gate *perm.Gate, guard *perm.Guard, mode string) {
	if gate != nil {
		gate.SetModePreservingApproval(perm.Mode(mode))
		return
	}
	if guard != nil {
		guard.SetReadOnly(mode == "plan")
	}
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
//	【阶段 2】工作区校验          : 239-270   --workspace 不存在/非目录时**启动即报错**（不等跑一轮）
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
		single           string
		modeArg          string
		approvalArg      string // --approval read-only|ask|auto（阶段四：显式批准档位覆盖）
		checkCmdArg      string // --check "<cmd>"（阶段四：程序化验证命令）
		checkRetryArg    string // --check-retry repeatable|manual-confirm（V113.2）
		resumeTaskArg    string // --resume-task [id|path]（V113-I01：恢复未完成任务检查点，区分于 --last）
		hasResumeTask    bool
		allowDriftArg    bool   // --allow-drift：显式确认忽略工作区漂移继续恢复
		forceResumeArg   bool   // --force-resume：显式确认重跑半完成写入阶段
		confirmCheckArg  bool   // --confirm-check-retry：显式确认重跑中断的 manual-confirm check
		confirmBudgetArg bool   // --confirm-budget：显式确认覆盖/上调检查点预算上限
		rootArg          string // --workspace 指定的初始工作区（T5：--root 已删除）
		provArg          string
		boundaryArg      string = "workspace"
		yoloArg          bool
		verbose          bool
		lastArg          bool
		pojiaArg         *bool
		doctorArg        bool
		showVer          bool
		showHelp         bool
		dumpCfg          bool
		pojiaDetect      bool
		webArg           bool   // --web：启动浏览器前端（docs/design/20 阶段1）
		webPortArg       string // --web=PORT
		noBrowser        bool   // --no-browser：--web 时不自动打开浏览器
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
		case a == "--web" || a == "-web" || a == "--gui=web":
			webArg = true
			if a != "--gui=web" && i+1 < len(args) && isPortLiteral(args[i+1]) {
				i++
				webPortArg = args[i]
			}
		case strings.HasPrefix(a, "--web="):
			webArg = true
			webPortArg = strings.TrimPrefix(a, "--web=")
		case strings.HasPrefix(a, "-web="):
			webArg = true
			webPortArg = strings.TrimPrefix(a, "-web=")
		case a == "--no-browser":
			noBrowser = true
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
		case a == "--approval" && i+1 < len(args):
			i++
			approvalArg = args[i]
		case strings.HasPrefix(a, "--approval="):
			approvalArg = strings.TrimPrefix(a, "--approval=")
		case a == "--check" && i+1 < len(args):
			i++
			checkCmdArg = args[i]
		case strings.HasPrefix(a, "--check="):
			checkCmdArg = strings.TrimPrefix(a, "--check=")
		case a == "--check-retry" && i+1 < len(args):
			i++
			checkRetryArg = args[i]
		case strings.HasPrefix(a, "--check-retry="):
			checkRetryArg = strings.TrimPrefix(a, "--check-retry=")
		case a == "--confirm-check-retry":
			confirmCheckArg = true
		case a == "--resume-task":
			hasResumeTask = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				resumeTaskArg = args[i]
			}
		case strings.HasPrefix(a, "--resume-task="):
			hasResumeTask = true
			resumeTaskArg = strings.TrimPrefix(a, "--resume-task=")
		case a == "--allow-drift":
			allowDriftArg = true
		case a == "--force-resume":
			forceResumeArg = true
		case a == "--confirm-budget":
			confirmBudgetArg = true
		case a == "--workspace" && i+1 < len(args):
			i++
			rootArg = args[i]
		case strings.HasPrefix(a, "--workspace="):
			rootArg = strings.TrimPrefix(a, "--workspace=")
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "未知参数: %s\n", a)
			return 2
		default:
			if a == "web" && single == "" && !webArg {
				webArg = true
				if i+1 < len(args) && isPortLiteral(args[i+1]) {
					i++
					webPortArg = args[i]
				}
				continue
			}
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
	webPort, webPortErr := parseWebPort(webPortArg)
	if webPortErr != nil {
		fmt.Fprintln(os.Stderr, webPortErr)
		return 2
	}
	if webArg && single != "" {
		fmt.Fprintln(os.Stderr, "--web 不能与单次任务同时使用：请去掉任务文本，在网页里输入")
		return 2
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
	// 真实缺陷（里程碑 67）：工作区指向不存在的目录时不报错，
	// agent 照常开始工作、调 Bash、每条命令都 chdir 失败，
	// 用户看到一堆"✗ 错误"之后才被告知"工作目录不存在"。
	//
	// T5：--root 已删除，改为 --workspace（可选，不指定则默认当前目录）。
	if rootArg != "" {
		info, statErr := os.Stat(root)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				fmt.Fprintf(os.Stderr, "工作区不存在: %s\n", root)
			} else {
				fmt.Fprintf(os.Stderr, "无法访问工作区 %s: %v\n", root, statErr)
			}
			fmt.Fprintf(os.Stderr, "  创建它：mkdir \"%s\"\n", root)
			fmt.Fprintf(os.Stderr, "  或改用当前目录：去掉 --workspace 参数\n")
			return 1
		}
		if !info.IsDir() {
			fmt.Fprintf(os.Stderr, "工作区不是目录: %s\n", root)
			fmt.Fprintf(os.Stderr, "  --workspace 需要指向一个目录，不是文件\n")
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
	// 【阶段 3】命令行覆盖配置：--yolo / --mode / --provider 覆盖刚加载的 cfg 并做严格校验。
	if yoloArg && modeArg == "" {
		// 与 --plan 对称：--yolo 等价于 --mode yolo，确保 CLI / TUI / Web 启动态一致（R-01）。
		modeArg = "yolo"
	}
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
	var approvalOverride core.PermissionLevel
	rawApproval := approvalArg
	if rawApproval == "" && strings.TrimSpace(cfg.Approval) != "" {
		rawApproval = cfg.Approval
	}
	if rawApproval != "" {
		lvl, ok := core.ParsePermissionLevel(rawApproval)
		if !ok {
			fmt.Fprintf(os.Stderr, "未知批准档位 %q，可用: read-only | ask | auto\n", rawApproval)
			return 1
		}
		approvalOverride = lvl
	}

	// 记录用户/持久配置/环境是否显式指定了权限/模式约束（区分系统默认值与用户明确选择）
	explicitPermSpec := modeArg != "" || yoloArg || approvalArg != "" || cfg.ModeExplicit || cfg.ApprovalExplicit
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

	// 供应商模型列表本地缓存（~/.happy/models-cache.json）：Web 与 TUI 共用，
	// 设置/拉取/探针时落盘，打开模型选择器或点供应商时零延迟读缓存。
	modelCachePath := config.DefaultModelCachePath()
	var modelCacheMu sync.Mutex
	modelCache := config.LoadModelCache(modelCachePath)
	saveCachedModels := func(provName, baseURL string, models []string) {
		if len(models) == 0 {
			return
		}
		modelCacheMu.Lock()
		if provName != "" {
			modelCache.Set(provName, baseURL, models)
		}
		normTarget := strings.TrimRight(strings.TrimSpace(strings.ToLower(baseURL)), "/")
		if normTarget != "" {
			for n, p := range cfg.Providers {
				if strings.TrimRight(strings.TrimSpace(strings.ToLower(p.BaseURL)), "/") == normTarget {
					modelCache.Set(n, p.BaseURL, models)
				}
			}
			if provName == "" {
				modelCache.Set("", baseURL, models)
			}
		}
		_ = config.SaveModelCache(modelCachePath, modelCache)
		modelCacheMu.Unlock()
	}

	// 上下文窗口探针（里程碑 222）：配置里没写 context_window 时，启动时用
	// 网关 /models 元数据取真实上限，而不是沿用写死的 64000。
	// 探不到就保持 0（底栏只显示已用量，压缩预算用保守兜底，见 contextBudgetFor）。
	if cfg.Provider.ContextSize <= 0 {
		cs, probedModels := probeContextWindowWithModels(cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model)
		if len(probedModels) > 0 {
			saveCachedModels(curProvName, cfg.Provider.BaseURL, probedModels)
		}
		if cs > 0 {
			cfg.Provider.ContextSize = cs
			if pc, ok := cfg.Providers[curProvName]; ok {
				pc.ContextSize = cs
				cfg.Providers[curProvName] = pc
			}
			if verbose {
				fmt.Fprintf(os.Stderr, "[context] 探针: %s 的上下文窗口 = %d tokens\n", cfg.Provider.Model, cs)
			}
		} else if verbose {
			fmt.Fprintf(os.Stderr, "[context] 未能探测到 %s 的上下文窗口（可在配置里写 context_window）\n", cfg.Provider.Model)
		}
	}

	// T5：工作区相关组件（工具注册表/权限守卫/钩子/undo/prompt/system/store）
	// 全部由 buildWorkspace 按"当前工作区"构建。启动时先建一次；运行时 /cd、/workspace
	// 切换则重建并把结果回写到下列可变变量，供 makeSess 等闭包读取最新值。
	//
	// 设计要点：这些变量在 REPL 闭包里被**动态读取**（每次 makeSess 都读当前值），
	// 所以切换工作区后重建一次即可全部生效，不用改闭包本身。
	var (
		runner       core.ToolRunner
		undo         *undoStack
		middle       string // prompt 中间块（含 repo map）
		system       string // 完整 system prompt（破甲组装后）
		store        *session.Store
		wsPath       string // 当前工作区绝对路径（对外叫 workspace）
		criticTools  core.ToolRunner
		activeLedger func() *core.EvidenceLedger
	)

	// T5 成本预算（未配置时不启用）；提前初始化以便初始 buildWorkspace 的 Explore 子代理共享同一预算控制器（V113-P1-02）。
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
	sid := fmt.Sprintf("s%d", time.Now().UnixNano())
	// bashChanges 在 builder 之前声明：hook 的 bash 变更观察者要往它追加，
	// 而 builder 会重新挂钩子（切换工作区时），所以要用指针共享同一个切片。
	var bashChanges []string

	// MCP servers（docs/09）：交给 mcpManager 统一管理（T4 /mcp 运行时开关）。
	// 启动时连接所有 enabled server；连接失败只记录、不拖垮主程序（docs/09 §2）。
	ctx := context.Background()
	mgr := newMCPManager(cfg.MCPServers, 400, cfg.MCPToolBudget, verbose)
	mgr.ConnectEnabled(ctx)
	defer mgr.Close()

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
	// 数据目录固定为 ~/.happy（internal/homedir）；不可用时 resolveDataDir 已给出
	// 明确的"路径 + 原因 + 怎么办"，这里不再重复打印旧文案。
	if err := resolveDataDir(root); err != nil {
		fmt.Fprintf(os.Stderr, "数据目录不可用：%v\n", err)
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

	// 启动审批器仅由运行载体决定，不再按 --yolo / --mode 偷偷替换成 AutoApprover（R-01）：
	// 权限档位统一由 perm.Gate 控制，确保 CLI 单次、TUI、Web 在启动与运行时切换下
	// 对硬拒绝、必须批准（confirmPatterns / EnvVarPaths / MCP）、可自动批准三类决策完全一致。
	approver := selectStartupApprover(single != "", interactiveTerminal())

	// 快照自动清理（docs/08 §1.4）。
	// 背景：备份只增不减，实测改一个 5KB 文件 30 轮就积累 287KB。
	// 只删"超过保留期且没有被任何 undo 索引引用"的备份——可回滚的必须留着。
	autoCleanSnapshots(snapDir)

	// curMode 是"当前运行模式"的唯一可变副本（里程碑 206）。
	//
	// 之前这里只有启动时算一次的 planMode，buildWorkspace 里的 Gate 更是直接
	// 用 cfg.Mode 构造——/mode 切换只重建了 core.Session（工具集过滤生效），
	// 权限判定却一直停留在启动模式。真实症状：plan 模式下写命令仍弹权限框；
	// 从 plan 切回 default 后写操作反而一直被拒。
	//
	// 现在：/mode 切换 → applyPermMode 同步 Gate/Guard；工作区重启用 curMode。
	curMode := cfg.Mode
	var curGate *perm.Gate
	var curGuard *perm.Guard
	syncPermMode := func(mode string) {
		curMode = mode
		if approvalOverride != "" {
			applyPermModePreservingApproval(curGate, curGuard, mode)
			return
		}
		applyPermMode(curGate, curGuard, mode)
	}
	syncPermApproval := func(level core.PermissionLevel) {
		approvalOverride = level
		if curGate != nil {
			if level == "" {
				applyPermMode(curGate, curGuard, curMode)
			} else {
				curGate.SetApprovalLevel(perm.ApprovalLevel(level))
			}
		} else if curGuard != nil {
			curGuard.SetReadOnly(curMode == "plan" || level == core.PermReadOnly)
		}
	}
	// 边界同样要能在运行时切（里程碑 220）：/perm global|workspace 之前只改了
	// liveSession 的展示字段，Guard 一直用启动时的 --boundary。这里与 curMode 对称，
	// 由 /perm 触发的 SetBoundary 调用，并且 buildWorkspace 重建时也读 curBoundary。
	curBoundary := boundaryArg
	syncPermBoundary := func(b string) {
		curBoundary = b
		if curGuard != nil {
			curGuard.SetBoundary(perm.Boundary(b))
		}
	}

	// 破甲：加载状态与文本
	pojiaStore := pojia.NewStore(happyHome())
	pojia.SetTextDir(filepath.Join(happyHome(), "pojia"))
	pojiaState := pojiaStore.Get()
	if pojiaArg != nil {
		pojiaState.Enabled = *pojiaArg
		pojiaState = pojiaStore.Set(pojiaState)
	}

	// 阶段三：统一用量账本、按供应商独立费率查表与四角色模型路由（均可选，未配回落主模型）
	usageLedger := core.NewUsageLedger()
	pricingFn := pricingForConfig(cfg)
	var (
		exploreRole    = resolveRoleModel(cfg, "explore", curModel)
		summarizerRole = resolveRoleModel(cfg, "summarizer", nil)
		judgeRole      = resolveRoleModel(cfg, "judge", nil)
	)
	refreshRoleModels := func() {
		exploreRole = resolveRoleModel(cfg, "explore", curModel)
		summarizerRole = resolveRoleModel(cfg, "summarizer", nil)
		judgeRole = resolveRoleModel(cfg, "judge", nil)
	}

	// buildWorkspace 构建/重建"与当前工作区绑定"的全部组件（T5 的核心）：
	// 工具注册表（含 subagent、把不依赖工作区的 MCP 工具重新挂上）、权限守卫、
	// 权限闸门、策略钩子、undo 栈、prompt 中间块（含 repo map）、system prompt、会话存储。
	// 返回 error 表示该工作区不可用（守卫/存储初始化失败）。
	//
	// 它把结果写入外层的可变变量（registry/guard/hook/runner/undo/middle/system/store/wsPath），
	// 这些变量被 makeSess 等 REPL 闭包动态读取，因此切换后无需重写闭包即生效。
	buildWorkspace := func(ws string) error {
		abs := ws
		if a, e := filepath.Abs(ws); e == nil {
			abs = a
		}
		wsBundle, gerr := assembleWorkspaceTools(workspaceToolsConfig{
			Root:                  abs,
			Boundary:              perm.Boundary(curBoundary),
			Mode:                  perm.Mode(curMode),
			Approver:              approver,
			Snap:                  snap,
			EnableSubagent:        cfg.Subagent,
			Model:                 exploreRole.Model,
			SubagentThinking:      exploreRole.Thinking,
			UsageLedger:           usageLedger,
			Cost:                  costTracker,
			PricingFor:            pricingFn,
			SessionID:             sid,
			TaskID:                sid,
			MaxOutputTokens:       cfg.MaxOutput,
			SubagentContextBudget: effectiveContextSize(cfg.Provider.ContextSize) * 60 / 100,
			ExternalTools:         mgr.Tools(),
		})
		if gerr != nil {
			return fmt.Errorf("初始化权限守卫失败: %w", gerr)
		}
		g, gate, h := wsBundle.Guard, wsBundle.Gate, wsBundle.Hook
		criticTools = wsBundle.CriticTools
		// 记下当前工作区的判定器，供 /mode 切换时同步模式（里程碑 206）。
		curGate, curGuard = gate, g
		if approvalOverride != "" {
			gate.SetApprovalLevel(perm.ApprovalLevel(approvalOverride))
		}
		// undo 索引按工作区隔离，避免在 B 里 /undo 回滚了 A 的改动（里程碑 59）。
		undoIdxName := "undo-index-" + workspaceKey(abs) + ".json"
		u := NewUndoStack(snap, filepath.Join(snapDir, undoIdxName))
		h.SetObserver(func(path string) { u.Note(path) })
		u.SetOnBeginTurn(h.ResetTurn)
		// Bash 变更告知（里程碑 165）：闭包用当前工作区 abs 做相对化。
		h.SetBashChangeObserver(func(added, removed, modified []string, omitted int) {
			for _, p := range removed {
				bashChanges = append(bashChanges, "删除 "+relTo(abs, p))
			}
			for _, p := range modified {
				bashChanges = append(bashChanges, "修改 "+relTo(abs, p))
			}
			for _, p := range added {
				bashChanges = append(bashChanges, "新建 "+relTo(abs, p))
			}
			if omitted > 0 {
				bashChanges = append(bashChanges, fmt.Sprintf("…另有 %d 个文件未列出", omitted))
			}
		})
		// 将 Hook 观测到的 Bash 变更或扫描超限 UNKNOWN 同步至当前证据账本（V113-P1-01）。
		h.SetWorkspaceChangeSink(func(added, removed, modified []string, unknown bool, why string) {
			if activeLedger == nil {
				return
			}
			led := activeLedger()
			if led == nil {
				return
			}
			relAll := func(paths []string) []string {
				out := make([]string, 0, len(paths))
				for _, p := range paths {
					out = append(out, filepath.ToSlash(relTo(abs, p)))
				}
				return out
			}
			led.RecordWorkspaceChanges(0, "bash", relAll(added), relAll(removed), relAll(modified), unknown, why)
		})

		m := prompt.Build(prompt.Env{
			CWD:      abs,
			OS:       runtime.GOOS,
			Arch:     runtime.GOARCH,
			HasGit:   isGit(abs),
			GitInfo:  gitInfo(abs),
			BuildEnv: prompt.DetectBuildEnv(abs),
		})
		// repo map：附加到中间块（docs/04 §2）
		if curMode != "plan" && cfg.RepoMap {
			if rm, rerr := repomap.Build(abs); rerr == nil {
				if rm.Truncated {
					// 里程碑 215：主目录/超大目录下 Build 会提前停止，必须让用户看见，
					// 而不是以为程序卡住了。
					appLog.Info("repo map 已截断", "根目录", abs)
					fmt.Fprintf(os.Stderr, "[repomap] 目录过大，只索引了一部分（超时或超文件数即停）；在项目目录里启动可获完整地图\n")
				}
				if text := rm.Render(cfg.RepoMapBudget); text != "" {
					m += "\n\n" + text
					if verbose {
						f, s := rm.Stats()
						fmt.Fprintf(os.Stderr, "[repomap] %d 文件, %d 符号\n", f, s)
					}
				} else if verbose {
					fmt.Fprintf(os.Stderr, "[repomap] 没有找到可索引的符号（目录是空的，或全是未支持的语言）\n")
				}
			} else if verbose {
				fmt.Fprintf(os.Stderr, "[repomap] %v\n", rerr)
			}
		}
		sys := pojia.BuildText(pojiaState, m)

		st := session.NewStore(happyHome(), abs)
		if eerr := st.Ensure(abs); eerr != nil {
			return fmt.Errorf("初始化会话存储失败: %w", eerr)
		}

		// 回写可变变量（供 makeSess 等闭包读取最新值）。
		// 注：registry/guard/hook 只在构建期本地使用（reg/g/h），不保留为包级变量——
		// 运行时真正被闭包读取的是 runner（=registry+hook 的适配）、system、store、middle。
		undo = u
		middle = m
		system = sys
		store = st
		runner = wsBundle.Runner
		wsPath = abs
		return nil
	}

	// 启动时按初始工作区构建一次。
	if err := buildWorkspace(root); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}

	var pojiaGuard core.Guard
	// 保留具体类型引用：/pojia stats 需要读计数器（docs/00 验收项）
	var pojiaGuardImpl *pojia.Guard
	if pojiaState.Enabled && pojiaState.Guard {
		pojiaGuardImpl = pojia.NewGuard(pojia.DefaultConfig())
		pojiaGuard = pojia.AsGuard(pojiaGuardImpl)
	}
	if verbose && pojiaState.Enabled {
		fmt.Fprintf(os.Stderr, "[pojia] 已启用（persona=%v anchor=%v guard=%v profile=%s）\n",
			pojiaState.Persona, pojiaState.Anchor, pojiaState.Guard, pojiaState.Profile)
	}

	// contextBudgetFor 计算历史可用的 token 预算。
	//
	// 有显式 context.budget 用它；否则取当前模型上下文窗口的 70%。
	// 窗口未知（探针失败）时用 fallbackContextSize 兜底——只给自动压缩用，
	// **不写回 cfg.Provider.ContextSize**，底栏不会显示编造的上限。
	contextBudgetFor := func() int {
		if cfg.ContextBudget > 0 {
			return cfg.ContextBudget
		}
		return effectiveContextSize(cfg.Provider.ContextSize) * 70 / 100
	}
	// 上下文预算：默认按模型窗口的 70% 给历史
	budget := contextBudgetFor()

	// applyProviderContext 在切换 provider / 编辑当前 provider 后设定上下文窗口：
	// 优先用该 provider 配置里已有的 context_window（或本进程之前探到的值）；
	// 为 0（未知）时现场探针。切到另一个 provider 时必须重置，不能沿用上一个窗口。
	applyProviderContext := func(pname, baseURL, apiKey, model string, configured int) {
		cs := configured
		if cs <= 0 {
			var probed []string
			cs, probed = probeContextWindowWithModels(baseURL, apiKey, model)
			if len(probed) > 0 {
				saveCachedModels(pname, baseURL, probed)
			}
		}
		cfg.Provider.ContextSize = cs
		if cs > 0 && cs != configured {
			if pc, ok := cfg.Providers[pname]; ok {
				pc.ContextSize = cs
				cfg.Providers[pname] = pc
			}
		}
		budget = contextBudgetFor()
	}

	// 会话保留策略（docs/08 §1.4）：30 天或最近 50 个，两者叠加才算可删。静默执行。
	_, _, _ = store.CleanSessions(session.DefaultSessionRetention())
	// 回收站自动清理：删除超过 30 天（约一个月）的会话彻底清除。静默执行。
	_, _, _ = session.PurgeAllExpiredTrash(happyHome(), time.Now())

	var restored []session.Record
	var restoredEvidence *core.EvidenceLedger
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
		if urecs, uerr := loadSessionUsage(store.Dir, entry.ID); uerr != nil {
			fmt.Fprintf(os.Stderr, "[警告] 加载会话用量失败: %v\n", uerr)
		} else if len(urecs) > 0 {
			usageLedger.ReplaceRecords(urecs)
		}
		if led, warn, evErr := loadSessionEvidence(store.Dir, entry.ID, wsPath); evErr != nil {
			fmt.Fprintf(os.Stderr, "[警告] %v（已拒绝采用损坏证据）\n", evErr)
		} else if led != nil {
			restoredEvidence = led
			if warn != "" {
				fmt.Fprintf(os.Stderr, "[警告] %s\n", warn)
			}
		}
		if verbose {
			fmt.Fprintf(os.Stderr, "[session] 恢复 %s（%d 条记录）\n", entry.ID, len(rec))
		}
	}

	// V113.2：解析并提前校验 --check-retry 参数
	checkRetryPolicy, crErr := core.ParseCheckRetryPolicy(checkRetryArg)
	if crErr != nil {
		fmt.Fprintf(os.Stderr, "错误：%v\n", crErr)
		return 2
	}

	// V113-I03：用户指定 --check 时不得静默忽略；非迭代模式明确限制。
	if strings.TrimSpace(checkCmdArg) != "" && single != "" && cfg.Mode != "loop" && cfg.Mode != "goal" {
		fmt.Fprintf(os.Stderr, "错误：--check 仅支持 --mode loop 或 --mode goal（当前模式为 %s），不静默忽略校验命令\n", cfg.Mode)
		return 2
	}

	if hasResumeTask {
		// V113-I01：正式 CLI 未完成任务恢复入口（严格区分于 --last 对话历史恢复）。
		cpPath, ferr := findCheckpointFile(store.Dir, resumeTaskArg)
		if ferr != nil {
			fmt.Fprintf(os.Stderr, "恢复任务失败: %v\n", ferr)
			return 2
		}
		cp, lerr := core.LoadCheckpoint(cpPath)
		if lerr != nil {
			fmt.Fprintf(os.Stderr, "加载任务检查点失败: %v\n", lerr)
			return 2
		}
		if cp.SessionID != "" {
			if urecs, uerr := loadSessionUsage(store.Dir, cp.SessionID); uerr != nil {
				fmt.Fprintf(os.Stderr, "[警告] 加载会话用量失败: %v\n", uerr)
			} else if len(urecs) > 0 {
				usageLedger.ReplaceRecords(urecs)
			}
		}
		var out *os.File = os.Stdout
		w := bufio.NewWriter(out)
		taskSystem := system
		if cp.Objective != "" && (cp.Profile.Verifier == core.VerifierSelf || cp.Profile.Verifier == core.VerifierCheck) {
			taskSystem = core.BuildGoalSystem(system, cp.Objective)
		}
		// 权限与边界交集：未显式指定 CLI 权限/模式时保留检查点原授权（防止 default 回落误降级 auto）；
		// 显式指定了权限/模式（或配置强制 plan）时取更严格交集，绝不提权。
		// 边界始终与当前启动边界（默认 workspace）取交集。
		effPerm := resolveResumePermission(cp.Profile.Permission, explicitPermSpec, curMode, approvalOverride)
		effBoundary := intersectBoundary(cp.Profile.Boundary, curBoundary)
		cp.Profile.Permission = effPerm
		cp.Profile.Boundary = effBoundary
		applyPermMode(curGate, curGuard, modeForPerm(effPerm))
		if curGate != nil {
			curGate.SetApprovalLevel(perm.ApprovalLevel(effPerm))
		}
		if curGuard != nil {
			curGuard.SetBoundary(perm.Boundary(effBoundary))
		}

		sess := core.NewSession(core.LoopConfig{
			Model:         wrapProviderModel(model, cfg.Provider.Name),
			Tools:         runner,
			System:        taskSystem,
			MaxTurns:      cfg.MaxTurns,
			MaxTokens:     cfg.MaxOutput,
			ContextBudget: budget,
			Summarizer:    &core.Summarizer{Model: model},
			SummarizerFor: func() *core.Summarizer {
				if summarizerRole.Configured && summarizerRole.Model != nil {
					return &core.Summarizer{Model: summarizerRole.Model}
				}
				return &core.Summarizer{Model: wrapProviderModel(model, cfg.Provider.Name)}
			},
			Cost:                 costTracker,
			UsageLedger:          usageLedger,
			PricingFor:           pricingFn,
			JudgeModel:           judgeRole.Model,
			JudgeReasoningEffort: judgeRole.Thinking,
			WorkspaceRoot:        wsPath,
			Guard:                pojiaGuard,
			SessionID:            cp.SessionID,
			TaskID:               cp.TaskID,
			PlanMode:             effPerm == core.PermReadOnly,
			OnEvent:              func(e core.Event) { renderEvent(w, e) },
		})
		usageLedger.SetOnRecord(func(rec core.UsageRecord) {
			if berr := appendBillingRecord(happyHome(), rec); berr != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 独立历史消费账单写入失败: %v\n", berr)
				if costTracker != nil {
					costTracker.MarkBudgetUncertain("独立历史消费账单写入失败: " + berr.Error())
				}
			}
		})
		billingRecs, billingErr := loadTaskBillingRecords(happyHome(), cp.TaskID, cp.SessionID)
		if billingErr != nil {
			fmt.Fprintf(os.Stderr, "\n[警告] 加载历史消费账单失败: %v\n", billingErr)
		}
		activeLedger = func() *core.EvidenceLedger { return sess.Ledger() }
		var maxDur time.Duration
		if cfg.LoopMaxMinutes > 0 {
			maxDur = time.Duration(cfg.LoopMaxMinutes) * time.Minute
		} else if cfg.GoalMaxMinutes > 0 {
			maxDur = time.Duration(cfg.GoalMaxMinutes) * time.Minute
		}
		res, _, rerr := runIterativeTask(ctx, sess, iterativeTaskOptions{
			TaskID:                cp.TaskID,
			SessionID:             cp.SessionID,
			Check:                 cp.Check,
			CriticTools:           criticTools,
			MaxRounds:             cp.MaxRounds,
			MaxDuration:           maxDur,
			WorkspaceRoot:         wsPath,
			CheckpointPath:        cpPath,
			ResumeFrom:            &cp,
			AllowWorkspaceDrift:   allowDriftArg,
			ConfirmPartialRetry:   forceResumeArg,
			ConfirmCheckRetry:     confirmCheckArg,
			ConfirmBudgetOverride: confirmBudgetArg,
			RecoveredUsageRecords: billingRecs,
			BillingLoadErr:        billingErr,
		})
		w.Flush()
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "\n[任务恢复中止] %v\n", rerr)
			return 2
		}
		if res.Reason != "completed" {
			if msg := reasonText(&res); msg != "" {
				fmt.Fprintf(w, "\n[%s]\n", msg)
				w.Flush()
			}
		}
		if cp.SessionID != "" {
			if serr := saveSessionEvidence(store.Dir, cp.SessionID, sess.Ledger()); serr != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 保存证据账本失败: %v\n", serr)
			}
			if uerr := saveSessionUsage(store.Dir, cp.SessionID, usageLedger); uerr != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 保存会话用量失败: %v\n", uerr)
			}
		}
		if res.Reason == "error" || res.Reason == "checkpoint-persist-failed" {
			return 1
		}
		return 0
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
		if wr, wErr := store.NewSession(wsPath, cfg.Provider.Model); wErr != nil {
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

		sessID := sid
		cpPath := ""
		if writer != nil {
			sessID = writer.ID()
			cpPath = checkpointFilePath(store.Dir, writer.ID())
		}

		sess := core.NewSession(core.LoopConfig{
			Model:         wrapProviderModel(model, cfg.Provider.Name),
			Tools:         runner,
			System:        taskSystem,
			MaxTurns:      cfg.MaxTurns,
			MaxTokens:     cfg.MaxOutput,
			ContextBudget: budget,
			Summarizer:    &core.Summarizer{Model: model},
			SummarizerFor: func() *core.Summarizer {
				if summarizerRole.Configured && summarizerRole.Model != nil {
					return &core.Summarizer{Model: summarizerRole.Model}
				}
				return &core.Summarizer{Model: wrapProviderModel(model, cfg.Provider.Name)}
			},
			Cost:                 costTracker,
			UsageLedger:          usageLedger,
			PricingFor:           pricingFn,
			JudgeModel:           judgeRole.Model,
			JudgeReasoningEffort: judgeRole.Thinking,
			WorkspaceRoot:        wsPath,
			Guard:                pojiaGuard,
			SessionID:            sessID,
			PlanMode:             curMode == "plan" || approvalOverride == core.PermReadOnly,
			OnEvent:              recSink,
		})
		usageLedger.SetOnRecord(func(rec core.UsageRecord) {
			if berr := appendBillingRecord(happyHome(), rec); berr != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 独立历史消费账单写入失败: %v\n", berr)
				if costTracker != nil {
					costTracker.MarkBudgetUncertain("独立历史消费账单写入失败: " + berr.Error())
				}
			}
		})
		activeLedger = func() *core.EvidenceLedger { return sess.Ledger() }
		restoreHistory(sess, restored)
		if restoredEvidence != nil {
			sess.SetLedger(restoredEvidence)
		}

		var checkSpec *core.CheckSpec
		if strings.TrimSpace(checkCmdArg) != "" {
			checkSpec = &core.CheckSpec{
				Command:     strings.TrimSpace(checkCmdArg),
				CWD:         wsPath,
				RetryPolicy: checkRetryPolicy,
			}
		}

		var res core.TurnResult
		if cfg.Mode == "goal" && goalObjective != "" {
			var cpErr error
			res, _, cpErr = runIterativeTask(ctx, sess, iterativeTaskOptions{
				TaskID:           fmt.Sprintf("goal-%d", time.Now().UnixNano()),
				SessionID:        sessID,
				Mode:             "goal",
				Boundary:         boundaryArg,
				ApprovalOverride: approvalOverride,
				UserPrompt:       single,
				Objective:        goalObjective,
				Check:            checkSpec,
				CriticTools:      criticTools,
				MaxRounds:        cfg.MaxTurns,
				MaxDuration:      time.Duration(cfg.GoalMaxMinutes) * time.Minute,
				WorkspaceRoot:    wsPath,
				CheckpointPath:   cpPath,
			})
			if cpErr != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 检查点写入失败: %v\n", cpErr)
			}
			met := res.VerifyStatus == core.VerifyPass
			if verbose {
				fmt.Fprintf(os.Stderr, "[goal] 完成=%v 结束原因=%s 验证状态=%s\n", met, res.Reason, res.VerifyStatus)
			}
			fmt.Fprintf(w, "\n%s\n", statusLine(met))
		} else if cfg.Mode == "loop" {
			var cp core.DurableCheckpoint
			var cpErr error
			res, cp, cpErr = runIterativeTask(ctx, sess, iterativeTaskOptions{
				TaskID:           fmt.Sprintf("loop-%d", time.Now().UnixNano()),
				SessionID:        sessID,
				Mode:             "loop",
				Boundary:         boundaryArg,
				ApprovalOverride: approvalOverride,
				UserPrompt:       single,
				Objective:        single,
				Check:            checkSpec,
				CriticTools:      criticTools,
				MaxRounds:        cfg.LoopMaxRounds,
				MaxDuration:      time.Duration(cfg.LoopMaxMinutes) * time.Minute,
				WorkspaceRoot:    wsPath,
				CheckpointPath:   cpPath,
			})
			if cpErr != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 检查点写入失败: %v\n", cpErr)
			}
			refined := cp.Round - 1
			if refined < 0 {
				refined = 0
			}
			if verbose {
				fmt.Fprintf(os.Stderr, "[loop] 优化轮数=%d 结束原因=%s 验证状态=%s\n", refined, res.Reason, res.VerifyStatus)
			}
			if res.Reason != "completed" {
				if msg := reasonText(&res); msg != "" {
					fmt.Fprintf(w, "\n[%s]\n", msg)
				}
			}
		} else {
			restoreChat := sess.BindTaskContext(sessID, fmt.Sprintf("chat-%d", time.Now().UnixNano()))
			res = sess.Run(ctx, single)
			restoreChat()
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
			if err := saveSessionEvidence(store.Dir, writer.ID(), sess.Ledger()); err != nil && recFailed == nil {
				recFailed = fmt.Errorf("保存证据账本失败: %w", err)
			}
			if err := saveSessionUsage(store.Dir, writer.ID(), usageLedger); err != nil && recFailed == nil {
				recFailed = fmt.Errorf("保存会话用量失败: %w", err)
			}
			if err := store.SetLast(writer.ID()); err != nil && recFailed == nil {
				recFailed = err
			}
			if recFailed != nil {
				fmt.Fprintf(os.Stderr, "\n[警告] 会话记录未能完整保存（--last / --resume 可能取不到这次对话）: %v\n", recFailed)
			}
		}
		if res.Reason == "error" || res.Reason == "checkpoint-persist-failed" {
			return 1
		}
		return 0
	}

	// 【阶段 6②】REPL：构造 liveSession（REPL 通过它间接操作 session/undo/provider 等），
	// 再把一堆回调（rebuild/rebuildSystem/modelStatus/switchModel/provider*…）挂上去，
	// 最后 repl.Loop() 进入交互循环。这些回调是 REPL 包与 main 装配逻辑之间的**边界**：
	// REPL 只管输入与渲染，任何"要碰 core/main 内部状态"的动作都通过这里的闭包注入。
	// 基础状态：mode/boundary/破甲/undo/store 等直接注入 liveSession。
	// 初始非 plan 保存的批准策略：显式 approval 优先，其次兼容旧模式 presets（yolo/goal/loop -> auto），其余默认 ask。
	initSavedApproval := core.PermAsk
	switch approvalOverride {
	case core.PermFull, core.PermAuto, core.PermAsk:
		initSavedApproval = approvalOverride
	case "":
		switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
		case "yolo", "goal", "loop":
			initSavedApproval = core.PermAuto
		}
	}
	live := &liveSession{
		mode: cfg.Mode, boundary: boundaryArg, pojia: pojiaState.Enabled,
		undo: undo, store: store, goalMaxMinutes: cfg.GoalMaxMinutes,
		loopMaxRounds: cfg.LoopMaxRounds, loopMaxMinutes: cfg.LoopMaxMinutes,
		loopCheckCmd:   strings.TrimSpace(checkCmdArg),
		pojiaGuardImpl: pojiaGuardImpl, sessionID: sid, snapDir: snapDir,
		usageLedger:      usageLedger,
		costTracker:      costTracker,
		criticTools:      criticTools,
		approvalOverride: approvalOverride,
		savedApproval:    initSavedApproval,
		thinking:         loadThinking(), // /think 跨重启记忆
		bashChanges:      &bashChanges,
		wsRoot:           wsPath,
		// `--last` 恢复的历史不在本次新建的会话文件里：/export 要从内存历史取。
		restoredHistory: len(restored) > 0,
	}
	live.attachBillingHook(happyHome())
	activeLedger = func() *core.EvidenceLedger {
		live.mu.Lock()
		defer live.mu.Unlock()
		if live.sess != nil {
			return live.sess.Ledger()
		}
		return nil
	}

	// session 工厂：模式切换时重建，但必须**继承当前对话历史**，
	// 否则切换模式会丢失上下文（真实 bug：切 /mode plan 后模型忘记之前说过的话）。
	var makeSess func(mode string, sink func(core.Event), carry []core.Message) *core.Session
	makeSess = func(mode string, sink func(core.Event), carry []core.Message) *core.Session {
		activeModel := wrapProviderModel(curModel, cfg.Provider.Name)
		s := core.NewSession(core.LoopConfig{
			Model:         activeModel,
			Tools:         runner,
			System:        system,
			MaxTurns:      cfg.MaxTurns,
			MaxTokens:     cfg.MaxOutput,
			ContextBudget: budget,
			Summarizer:    &core.Summarizer{Model: activeModel},
			// 动态摘要路由：显式配置了 [roles.summarizer] 时优先使用摘要角色模型，
			// 否则沿用"当前模型"（切换后即最后生效的那个）。
			SummarizerFor: func() *core.Summarizer {
				if summarizerRole.Configured && summarizerRole.Model != nil {
					return &core.Summarizer{Model: summarizerRole.Model}
				}
				if curModel == nil {
					return nil
				}
				return &core.Summarizer{Model: wrapProviderModel(curModel, cfg.Provider.Name)}
			},
			Cost:                 costTracker,
			UsageLedger:          usageLedger,
			PricingFor:           pricingFn,
			JudgeModel:           judgeRole.Model,
			JudgeReasoningEffort: judgeRole.Thinking,
			WorkspaceRoot:        wsPath,
			Guard:                pojiaGuard,
			SessionID:            sid,
			PlanMode:             mode == "plan" || approvalOverride == core.PermReadOnly,
			OnEvent:              sink,
			ReasoningEffort:      live.thinking,
			// 每轮请求前刷新"用户最近一条消息"：MCP 工具描述总量预算（T3）用它判定
			// "被提及过的工具"并优先保留。只在注册表里存在 MCP 工具时有意义——
			// 纯内置工具时 SetUserText 是廉价赋值，不影响性能。
			RequestHook: func(req core.ModelRequest) {
				mgr.SetUserText(lastUserText(req.Messages))
			},
		})
		// carry 为空时回落到启动时恢复的历史（--last 场景）
		if len(carry) > 0 {
			for _, m := range carry {
				s.History().Append(m)
			}
		} else {
			restoreHistory(s, restored)
			if restoredEvidence != nil {
				s.SetLedger(restoredEvidence)
			}
		}
		return s
	}

	repl := tui.New(live, "")
	// --web：Web 宿主取代 REPL 成为审批者与事件消费者（第三条渲染路径，web.go）。
	var web *webHost
	if webArg {
		web = newWebHost(live)
	}
	// 交互式 REPL 接管权限审批（里程碑 207）：备用屏模式下确认框画在屏幕里，
	// 答完立即清除；非备用屏/管道场景自动回退到 ConsoleApprover 直写。
	// 同时更新 buildWorkspace 闭包读到的那份 approver，工作区重建后仍然生效。
	notifier := notify.New(notifyFromConfig(cfg.Notify))
	if web == nil && interactiveTerminal() {
		notifier.SetTerminalWriter(os.Stderr)
	}
	live.notifier = notifier
	live.saveNotify = func(s notify.Settings) error {
		return config.SaveNotify(config.DefaultConfigPath(), configFromNotify(s))
	}
	if web != nil {
		notifier.SetWebSuppressed(web.isWebNotifySuppressed)
		approver = &notifyApprover{inner: web, live: live}
	} else {
		approver = &notifyApprover{inner: repl, live: live}
	}
	if curGate != nil {
		curGate.SetApprover(approver)
	}
	// sink 链：先让 liveSession 记录工具调用（供 /resume 恢复），再交给 REPL 渲染。
	// 真实缺陷：此前只落盘 user/assistant 文本，恢复会话后 agent 不知道自己读过什么。
	replSink := repl.EventSink()
	if web != nil {
		replSink = web.eventSink
	}
	sink := func(e core.Event) {
		live.RecordToolEvent(e)
		replSink(e)
	}
	sess := makeSess(cfg.Mode, sink, nil)
	live.sess = sess

	// 工作区切换（T5）：/cd、/workspace 共用。放在 sink/makeSess 定义之后，
	// 因为闭包会调用它们重建会话。
	//
	// switchWorkspace 是本项工程量最大的地方：切换后必须按新工作区重建
	// guard/config/store/repomap/undo，并清空当前对话、置空 writer（等真正发言再落盘新会话）。
	live.switchWorkspace = func(path string) error {
		// 1) 解析目标：相对当前工作区 + 绝对路径。
		lv := live.WorkspaceInfo()
		abs, aerr := resolveWorkspaceTarget(lv.Root, path)
		if aerr != nil {
			return aerr
		}
		if abs == wsPath {
			return fmt.Errorf("已经在该工作区: %s", abs)
		}
		// 2) 校验存在且是目录。
		info, serr := os.Stat(abs)
		if serr != nil {
			if os.IsNotExist(serr) {
				return fmt.Errorf("路径不存在: %s\n  创建它：mkdir \"%s\"", abs, abs)
			}
			return fmt.Errorf("无法访问 %s: %w", abs, serr)
		}
		if !info.IsDir() {
			return fmt.Errorf("不是目录: %s", abs)
		}
		// 3) 按新工作区重建组件（失败则保持原工作区不变）。
		if berr := buildWorkspace(abs); berr != nil {
			return berr
		}
		// 4) 关闭旧会话写入器，新工作区仅登记目录元信息（不提前创建空会话，等真正交流再落盘）。
		if store != nil {
			_ = store.Ensure(abs)
		}
		live.mu.Lock()
		oldW := live.writer
		live.writer = nil
		live.mu.Unlock()
		if oldW != nil {
			_ = oldW.Close()
		}
		// 5) 重建底层会话（清空历史）。makeSess 的 carry 传 nil = 不带旧上下文。
		ns := makeSess(live.Mode(), sink, nil)
		ns.History().Reset() // 明确清空：新工作区从零开始（决策 3）
		// 6) 更新 liveSession 持有的可变状态。
		live.mu.Lock()
		live.sess = ns
		live.store = store
		live.undo = undo
		live.writer = nil
		live.wsRoot = abs
		live.criticTools = criticTools
		live.recErr = nil
		live.evidenceErr = nil
		live.checkpointErr = nil
		live.goalObjective = ""
		live.restoredHistory = false // 新工作区从零开始，writer 与新历史一致
		live.mu.Unlock()
		usageLedger.Reset()
		// 7) 记日志便于确认切换。
		logger.Info("切换工作区", "新", abs)
		return nil
	}
	// workspaceChildren 列出当前工作区一级子目录（排除隐藏/.git/.happy）。
	live.workspaceChildren = func() ([]tui.WorkspaceEntry, error) {
		out, err := listWorkspaceChildren(live.WorkspaceInfo().Root)
		if err != nil {
			return nil, err
		}
		return out, nil
	}

	// ---- /last：跨工作区切到最近会话（里程碑 215）----
	//
	// recentSessions 只读磁盘：<home>/projects/*/meta.json + sessions/（见
	// session.RecentSessions）。它不依赖当前工作区，所以能列出别的项目。
	live.recentSessions = func(limit int) ([]tui.RecentSessionInfo, error) {
		recs, rerr := session.RecentSessions(happyHome(), limit)
		if rerr != nil {
			return nil, rerr
		}
		out := make([]tui.RecentSessionInfo, 0, len(recs))
		for _, r := range recs {
			out = append(out, tui.RecentSessionInfo{
				ID:        r.ID,
				Title:     r.Title,
				Workspace: r.Workspace,
				Updated:   shortTime(r.UpdatedAt),
				Turns:     r.Turns,
			})
		}
		return out, nil
	}
	// switchSession 才是"真的切过去"：追加打开目标会话文件 → 用它回灌历史 →
	// （工作区不同时）重建工作区绑定组件。**不新开会话文件**，所以切回去之后的
	// 对话仍写进同一条记录（/export、/resume 看到的是连续的，不会被劈成两半）。
	//
	// 顺序刻意是"先把能失败的事做完，最后才改状态"：早期版本先 buildWorkspace
	// 再查会话，一旦会话文件刚好被删，工作区已经换了、会话却没换——状态劈叉。
	live.switchSession = func(workspace, id string) error {
		abs := workspace
		if a, aerr := filepath.Abs(workspace); aerr == nil {
			abs = a
		}
		info, serr := os.Stat(abs)
		if serr != nil {
			return fmt.Errorf("工作区不存在: %s", abs)
		}
		if !info.IsDir() {
			return fmt.Errorf("不是目录: %s", abs)
		}
		live.mu.Lock()
		load := live.loader
		live.mu.Unlock()
		if load == nil {
			return fmt.Errorf("会话恢复不可用")
		}

		// 1) 预检：定位会话 + 读记录 + 打开追加句柄，全在改状态之前。
		//    工作区不同时用一个临时 store（与 buildWorkspace 建的指向同一目录）。
		ts := store
		sameWS := pathsEqual(abs, wsPath)
		if !sameWS {
			ts = session.NewStore(happyHome(), abs)
			if eerr := ts.Ensure(abs); eerr != nil {
				return fmt.Errorf("初始化会话存储失败: %w", eerr)
			}
		}
		entry, ferr := ts.FindByPrefix(id)
		if ferr != nil {
			return ferr
		}
		recs, lerr := ts.LoadRecords(*entry)
		if lerr != nil {
			return lerr
		}
		nw, oerr := ts.OpenSession(*entry)
		if oerr != nil {
			return oerr
		}

		// 2) 工作区不同 → 重建 guard/config/store/repo map/undo（失败则原样退回）。
		if !sameWS {
			if berr := buildWorkspace(abs); berr != nil {
				_ = nw.Close()
				return berr
			}
		}

		// 3) 换人：用记录回灌历史（保留当前模式/工具/系统提示）。
		ns := load(recs)
		live.mu.Lock()
		oldW := live.writer
		live.sess = ns
		live.store = store
		live.undo = undo
		live.writer = nw
		live.wsRoot = abs
		live.criticTools = criticTools
		// writer 就是这个会话文件本身，历史与文件一致 → /export 直接读文件即可。
		live.restoredHistory = false
		live.recErr = nil
		live.goalObjective = ""
		live.mu.Unlock()
		if oldW != nil && oldW != nw {
			_ = oldW.Close()
		}
		live.loadUsageLedgerFor(store.Dir, entry.ID)
		live.loadEvidenceLedgerFor(store.Dir, entry.ID)
		_ = store.SetLast(nw.ID())
		logger.Info("切换到会话", "会话", entry.ID, "工作区", abs)
		return nil
	}

	// MCP 运行时管理（T4）：/mcp 命令用。
	live.mcpStatuses = func() []tui.MCPStatus { return mgr.Status() }
	live.mcpTools = func(server string) []tui.MCPToolInfo { return mgr.ToolInfos(server) }
	live.mcpSetEnabled = func(server string, enabled bool) error {
		if enabled {
			if err := mgr.Connect(ctx, server); err != nil {
				return err
			}
		} else {
			if err := mgr.Disconnect(server); err != nil {
				return err
			}
		}
		// 工具集变了：按当前工作区重建注册表/runner（保留历史，重建会话）。
		if err := buildWorkspace(wsPath); err != nil {
			return err
		}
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

	// Ctrl+C：第一次取消当前 turn，第二次退出（docs/02 §4 T2）
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		for range sigCh {
			if live.CancelTurn() {
				fmt.Fprintln(os.Stderr, "\n[已取消当前任务，再按一次 Ctrl+C 退出]")
			} else if web != nil {
				// Web 模式：走正常退出路径，让 defer 关闭会话 writer（刷新索引）。
				fmt.Fprintln(os.Stderr, "\n[退出]")
				web.Shutdown()
			} else {
				fmt.Fprintln(os.Stderr, "\n[退出]")
				// 强制退出前恢复终端：否则 os.Exit 会跳过 REPL 的
				// defer exitAltScreen，终端停在备用屏/无回显模式，
				// 用户回到 shell 后看起来像"终端坏了"。
				repl.CleanupTerminal()
				os.Exit(130)
			}
		}
	}()
	// 切换模式时把当前历史带过去。
	//
	// 权限层（Gate/Guard）的同步由 liveSession.SetMode → live.permMode 负责，
	// 在重建会话之前完成（里程碑 206）。
	live.rebuild = func(mode string) *core.Session {
		var carry []core.Message
		var carryLedger *core.EvidenceLedger
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
			carryLedger = live.sess.Ledger()
		}
		ns := makeSess(mode, sink, carry)
		if carryLedger != nil {
			ns.SetLedger(carryLedger)
		}
		return ns
	}
	// 模式切换时把新模式推给权限层，并记住它供工作区重建使用。
	live.permMode = syncPermMode
	live.permApproval = syncPermApproval
	live.grantedDirs = func() []string {
		if curGuard == nil {
			return nil
		}
		return curGuard.GrantedDirs()
	}
	// 边界切换同样立刻生效（里程碑 220），并记住它供工作区重建使用。
	live.permBoundary = syncPermBoundary
	// 破甲开关变化时：按新状态重算 system（含/不含 persona+anchor），保留历史重建会话。
	// 里程碑 204：修 "/pojia on 后仍拒答"——原来只装 guard、不重建 System。
	live.rebuildSystem = func(pojiaOn bool) *core.Session {
		st := pojiaState
		st.Enabled = pojiaOn
		system = pojia.BuildText(st, middle) // 更新闭包 system
		var carry []core.Message
		var carryLedger *core.EvidenceLedger
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
			carryLedger = live.sess.Ledger()
		}
		ns := makeSess(live.mode, sink, carry)
		if carryLedger != nil {
			ns.SetLedger(carryLedger)
		}
		return ns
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
		cfg.Provider.Name = name
		cfg.Provider.BaseURL = baseURL
		cfg.Provider.Model = modelName
		cfg.Provider.APIKey = key
		cfg.Provider.PriceInPerM = pc.PriceInPerM
		cfg.Provider.PriceOutPerM = pc.PriceOutPerM
		cfg.Provider.PriceCacheReadPerM = pc.PriceCacheReadPerM
		refreshRoleModels()
		// 上下文窗口跟着 provider 走（里程碑 222）：用目标 provider 配置里的值，
		// 为 0 时现场探针；绝不能沿用上一个 provider 的窗口。
		applyProviderContext(name, baseURL, key, modelName, pc.ContextSize)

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
		// 探针：不同模型的上下文窗口不一样（里程碑 222）。拿到就覆盖；
		// 没拿到保持现有值（可能是用户手写的 context_window）。
		// 同一模型也照常走一遍：重选当前模型常见动机就是想刷新这个数。
		if cs, probed := probeContextWindowWithModels(baseURL, key, model); cs > 0 || len(probed) > 0 {
			if len(probed) > 0 {
				saveCachedModels(curProvName, baseURL, probed)
			}
			if cs > 0 {
				cfg.Provider.ContextSize = cs
				if pc, ok := cfg.Providers[curProvName]; ok {
					pc.ContextSize = cs
					cfg.Providers[curProvName] = pc
				}
			}
		}
		budget = contextBudgetFor()

		// 用同样的网关与 key，仅换模型名重建会话（继承历史）。
		np := openai.New(baseURL, key, model)
		curModel = llm.AsModel(np, model)
		cfg.Provider.Model = model
		if pc, ok := cfg.Providers[curProvName]; ok {
			pc.Model = model
			cfg.Providers[curProvName] = pc
		}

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
			modelCacheMu.Lock()
			cached, _ := modelCache.Get(n, p.BaseURL)
			modelCacheMu.Unlock()
			out = append(out, tui.ProviderEntry{
				Name:               n,
				Model:              p.Model,
				BaseURL:            p.BaseURL,
				KeyEnv:             p.APIKeyEnv,
				HasKey:             hasKey,
				Current:            n == curProvName,
				Disabled:           p.Disabled,
				ContextSize:        p.ContextSize,
				PriceInPerM:        p.PriceInPerM,
				PriceOutPerM:       p.PriceOutPerM,
				PriceCacheReadPerM: p.PriceCacheReadPerM,
				Models:             cached,
			})
		}
		return out
	}
	live.providerAdd = func(e tui.ProviderEntry) error {
		if e.Name == "" {
			return fmt.Errorf("名字不能为空")
		}
		pc := config.ProviderConfig{
			Name:               e.Name,
			Kind:               "openai",
			BaseURL:            e.BaseURL,
			Model:              e.Model,
			APIKey:             e.APIKey, // 从交互拿到；若用 env 则 APIKey 为空、APIKeyEnv 非空
			APIKeyEnv:          e.KeyEnv,
			ContextSize:        e.ContextSize, // /models 探针自动获取；0 表示未探测到
			PriceInPerM:        e.PriceInPerM,
			PriceOutPerM:       e.PriceOutPerM,
			PriceCacheReadPerM: e.PriceCacheReadPerM,
		}
		if err := config.UpsertProvider(cfgPath, pc, false); err != nil {
			return err
		}
		// 同步更新内存配置，使下次 /provider 与 /model 立即看到。
		cfg.Providers[e.Name] = pc
		if len(e.Models) > 0 {
			ms := append([]string(nil), e.Models...)
			if e.Model != "" {
				ms = append(ms, e.Model)
			}
			saveCachedModels(e.Name, pc.BaseURL, ms)
		}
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
		modelCacheMu.Lock()
		modelCache.Delete(name)
		_ = config.SaveModelCache(modelCachePath, modelCache)
		modelCacheMu.Unlock()
		return nil
	}
	live.fetchModels = func(baseURL, apiKey string) ([]string, error) {
		models, err := openai.ListModels(context.Background(), baseURL, apiKey)
		if err == nil && len(models) > 0 {
			saveCachedModels("", baseURL, models)
		}
		return models, err
	}
	live.cachedModels = func(provName string) ([]string, bool) {
		baseURL := ""
		if pc, ok := cfg.Providers[provName]; ok {
			baseURL = pc.BaseURL
		} else if provName == "" || provName == curProvName {
			baseURL = cfg.Provider.BaseURL
		}
		modelCacheMu.Lock()
		defer modelCacheMu.Unlock()
		return modelCache.Get(provName, baseURL)
	}
	live.refreshModels = func(provName string) ([]string, error) {
		var baseURL, key string
		if provName != "" {
			if pc, ok := cfg.Providers[provName]; ok {
				baseURL = pc.BaseURL
				key = pc.APIKey
				if pc.APIKeyEnv != "" {
					if v := os.Getenv(pc.APIKeyEnv); v != "" {
						key = v
					}
				}
			}
		}
		if baseURL == "" && (provName == "" || provName == curProvName) {
			baseURL = cfg.Provider.BaseURL
			key = cfg.Provider.APIKey
		}
		if strings.TrimSpace(baseURL) == "" {
			return nil, fmt.Errorf("供应商 %q 缺少接口地址 (Base URL)", provName)
		}
		models, err := openai.ListModels(context.Background(), baseURL, key)
		if err != nil {
			return nil, err
		}
		if len(models) > 0 {
			saveCachedModels(provName, baseURL, models)
		}
		return models, nil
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
		if e.PricesExplicit {
			pc.PriceInPerM = e.PriceInPerM
			pc.PriceOutPerM = e.PriceOutPerM
			pc.PriceCacheReadPerM = e.PriceCacheReadPerM
		} else {
			if e.PriceInPerM > 0 {
				pc.PriceInPerM = e.PriceInPerM
			}
			if e.PriceOutPerM > 0 {
				pc.PriceOutPerM = e.PriceOutPerM
			}
			if e.PriceCacheReadPerM > 0 {
				pc.PriceCacheReadPerM = e.PriceCacheReadPerM
			}
		}
		if err := config.UpsertProvider(cfgPath, pc, false); err != nil {
			return err
		}
		cfg.Providers[name] = pc
		if name == curProvName {
			cfg.Provider.PriceInPerM = pc.PriceInPerM
			cfg.Provider.PriceOutPerM = pc.PriceOutPerM
			cfg.Provider.PriceCacheReadPerM = pc.PriceCacheReadPerM
		}
		if len(e.Models) > 0 {
			ms := append([]string(nil), e.Models...)
			if pc.Model != "" {
				ms = append(ms, pc.Model)
			}
			saveCachedModels(name, pc.BaseURL, ms)
		}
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
			// 探针/配置里的上下文窗口也要落到当前 provider（里程碑 222）。
			applyProviderContext(name, pc.BaseURL, key, pc.Model, pc.ContextSize)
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
			// 已是当前：只确保上下文窗口有值（缺省时探一次）。
			applyProviderContext(name, cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model, pc.ContextSize)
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
		cfg.Provider.Name = name
		cfg.Provider.BaseURL = pc.BaseURL
		cfg.Provider.Model = pc.Model
		cfg.Provider.APIKey = key
		cfg.Provider.PriceInPerM = pc.PriceInPerM
		cfg.Provider.PriceOutPerM = pc.PriceOutPerM
		cfg.Provider.PriceCacheReadPerM = pc.PriceCacheReadPerM
		refreshRoleModels()
		// 上下文窗口跟着目标 provider 走（里程碑 222）。
		applyProviderContext(name, pc.BaseURL, key, pc.Model, pc.ContextSize)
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
	live.rolesGet = func() map[string]config.RoleConfig {
		out := map[string]config.RoleConfig{}
		for k, v := range cfg.Roles {
			out[k] = v
		}
		return out
	}
	live.rolesSet = func(role string, rc config.RoleConfig) error {
		role = strings.ToLower(strings.TrimSpace(role))
		switch role {
		case "main", "explore", "summarizer", "judge":
		default:
			return fmt.Errorf("未知角色 %q（可用: explore | summarizer | judge）", role)
		}
		rc.Provider = strings.TrimSpace(rc.Provider)
		rc.Model = strings.TrimSpace(rc.Model)
		rc.Thinking = strings.TrimSpace(rc.Thinking)
		if rc.Thinking != "" {
			norm := core.NormalizeThinkingLevel(rc.Thinking)
			if norm == "" {
				return fmt.Errorf("无效思考深度 %q（可用: off | low | medium | high | max）", rc.Thinking)
			}
			rc.Thinking = norm
		}
		if rc.Provider != "" {
			if _, ok := cfg.Providers[rc.Provider]; !ok {
				return fmt.Errorf("未知供应商 %q", rc.Provider)
			}
		}
		if err := config.SaveRole(cfgPath, role, rc); err != nil {
			return err
		}
		if cfg.Roles == nil {
			cfg.Roles = map[string]config.RoleConfig{}
		}
		if rc.Provider == "" && rc.Model == "" && rc.Thinking == "" {
			delete(cfg.Roles, role)
		} else {
			cfg.Roles[role] = rc
		}
		refreshRoleModels()
		if role == "explore" {
			if err := buildWorkspace(wsPath); err != nil {
				return err
			}
		}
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
	live.usageSummary = func() core.TaskUsageSummary {
		return usageLedger.TaskSummary("")
	}
	// goal 模式：判据变化（设定/更改/清空）时基于当前历史重建 session 并更新 system prompt（R-05）。
	// 关键修复：此前用启动时的 restored 恢复历史，导致切换/设置 goal 丢掉当前对话上下文，
	// 且未沿用当前模型 curModel、Summarizer、ReasoningEffort 与 RequestHook。
	live.onGoalSet = func(obj string) {
		live.mu.Lock()
		var carry []core.Message
		if live.sess != nil {
			carry = live.sess.History().Snapshot()
		}
		live.mu.Unlock()

		s := makeSess("goal", sink, carry)
		base := pojia.BuildText(pojiaState, middle)
		s.SetSystem(core.BuildGoalSystem(base, obj))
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
		Workspace: wsPath,
		Branch:    gitBranch(wsPath),
		Changes:   gitChanges(wsPath),
		Model:     cfg.Provider.Model,
		LastInfo:  lastInfo(restored),
		Mode:      cfg.Mode,
		Pojia:     pojiaState.Enabled,
	})
	// 欢迎页要能被**重画**（里程碑 219）：/new、/last 清对话后会把它补回去，
	// 而补回去的必须是"当前"信息——切过工作区后分支/改动都得跟着变，
	// 否则又会回到"顶部写着旧工作区"的误解（T21 的第一个反馈）。
	repl.BannerFn = func() string {
		root := live.WorkspaceInfo().Root
		if root == "" {
			root = wsPath
		}
		return tui.RenderWelcome(tui.WelcomeInfo{
			Workspace: root,
			Branch:    gitBranch(root),
			Changes:   gitChanges(root),
			Model:     live.ModelStatus().Model,
			Mode:      live.Mode(),
			Pojia:     live.Pojia(),
		})
	}

	// 仅登记工作区元信息，不预先创建空会话文件（等第一轮实际交流时由 live.ensureWriter 懒创建）。
	if store != nil {
		if err := store.Ensure(wsPath); err != nil && verbose {
			fmt.Fprintf(os.Stderr, "[session] 无法初始化工作区目录: %v\n", err)
		}
	}
	live.SetWorkspace(wsPath)
	// 退出时关闭**当前**会话写入器。
	//
	// 里程碑 215：原来是 `defer writer.Close()`，它把此刻的 writer 值钉死了；
	// 而 /cd、/last 会把 writer 换成另一个会话文件，于是退出时关的是早就关过的
	// 旧文件，新会话的索引（Turns/updatedAt）永远不刷新。
	defer func() {
		live.mu.Lock()
		w := live.writer
		live.mu.Unlock()
		if w != nil {
			_ = w.Close()
		}
	}()
	if envSt := inspectEnvWriteStatus(wsPath, false); envSt.LowIntegrity {
		fmt.Fprintf(os.Stderr, "\n[警告] %s\n       修复命令（普通终端执行后重启）：%s\n\n", envSt.Reason, envSt.FixHint)
	}
	if web != nil {
		if err := web.Serve(ctx, webPort, !noBrowser); err != nil {
			fmt.Fprintf(os.Stderr, "Web 错误: %v\n", err)
			return 1
		}
		return 0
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
// happyHome 返回数据根目录（docs/08）。
//
// 2026-11-18 起：恒定 <用户主目录>/.happy，由 internal/homedir 统一提供；
// **不再读取 HAPPY_HOME 环境变量**（避免数据目录跟着启动位置/环境漂移）。
// 需要覆盖（测试隔离等）走 homedir.Set，不通过环境变量。
func happyHome() string {
	return homedir.Get()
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

// validThinkingLevels 是 /think 可接受的取值（与 core.ThinkingLevels 保持单一来源，P2-01）。
var validThinkingLevels = map[string]bool{
	"": true, "off": true, "low": true, "medium": true, "high": true, "max": true,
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
	return core.NormalizeThinkingLevel(string(b))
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
	fmt.Printf("modes.loop.max_rounds: %d\n", cfg.LoopMaxRounds)
	fmt.Printf("modes.loop.max_minutes: %d\n", cfg.LoopMaxMinutes)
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
		// 与 REPL 的 EventSink 保持一致：工具名 + 一行目标（里程碑 206）。
		fmt.Fprintf(w, "\n● %s", e.ToolStart.Name)
		if d := tui.ToolArgsSummary(e.ToolStart.Name, e.ToolStart.Args); d != "" {
			fmt.Fprintf(w, "  %s", d)
		}
		fmt.Fprintln(w)
	case core.EvToolEnd:
		fmt.Fprintf(w, "  %s %s\n", mark(e.ToolEnd.IsError), e.ToolEnd.Summary)
		for _, line := range tui.ToolOutputPreview(e.ToolEnd.Name, e.ToolEnd.Content, e.ToolEnd.IsError) {
			fmt.Fprintf(w, "    %s\n", line)
		}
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
	case core.EvLoopProgress:
		if line := e.Loop.FormatLine(); line != "" {
			fmt.Fprintf(w, "\n%s\n", line)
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
  happy --mode <m>      指定模式: plan | build | loop（兼容别名: default | yolo | goal）
  happy --approval <a>  批准策略: ask | auto | full | read-only（独立于工作流与边界）
  happy --plan          等价于 --mode plan（只读）
  happy --check "<cmd>" 配置 loop 的程序化验证命令（绑定 CWD、退出码与日志证据）
  happy --resume-task [id|path]  恢复未完成任务检查点（含漂移与半完成写入告警）
  happy --workspace <path>  指定启动工作区（默认当前目录；运行中可用 /cd、/workspace 切换）
  happy --boundary <b>  路径边界: workspace（默认）| global
  happy --provider <n>  指定使用哪个已配置的 provider
  happy --last          继续上一次会话
  happy --pojia         开启破甲模式（宽松化拒答）
  happy --no-pojia      关闭破甲模式
  happy --pojia-detect  从 stdin 读文本，输出破甲判定: refusal | waterfall | hedge | none（供实验脚本用）
  happy --web           启动浏览器前端（也可写 happy web；只监听 127.0.0.1，自动打开浏览器）
  happy --web=<port>    同上，指定端口；加 --no-browser 不自动打开浏览器
  happy --verbose       输出调试信息到 stderr
  happy --doctor        检查环境（工具链、按键、目录可写）
  happy --dump-config   打印合并后的配置
  happy --help          本帮助
  happy --version       版本

配置:
  全局   ~/.happy/config.toml
  项目   <工作区>/.happy/settings.toml
  环境   HAPPY_MODEL / HAPPY_BASE_URL / HAPPY_MODE / HAPPY_APPROVAL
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
	case "loop-timeout":
		return "loop 已达时长上限，停止"
	case "check-timeout":
		return "程序化验证命令超时，任务已停止"
	case "turn-timeout":
		return "本轮已运行过久，停止（长任务请用 --mode goal）"
	case "budget-exceeded":
		return "成本预算已用完，停止"
	case "checkpoint-persist-failed":
		return "检查点持久化失败，已阻止继续执行有副作用操作"
	case "empty-response":
		return "模型返回了空响应（没有内容），可重试或换模型"
	case "content-filter":
		return "模型输出被内容过滤中断，回答可能不完整"
	case "incomplete-stop":
		return "模型结束原因缺失或未知，回答可能不完整"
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

// pathsEqual 判断两个路径是否指向同一个目录（Windows 大小写不敏感）。
func pathsEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// listWorkspaceChildren 列出 dir 的一级子目录（T5 /workspace 菜单用）。
//
// 过滤规则（操作者 2026-11-18 拍板："全部一级子目录都列，仅排除隐藏/.git/.happy"）：
//   - 只保留目录（跳过普通文件）；
//   - 排除隐藏目录（名字以 "." 开头，含 .git）；
//   - 排除 happy 自身的数据目录 .happy（避免把数据目录当项目切进去）。
//
// 返回按名字排序，Path 为绝对路径拼接。无子目录返回空切片（不是错误）。
func listWorkspaceChildren(dir string) ([]tui.WorkspaceEntry, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]tui.WorkspaceEntry, 0, len(ents))
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == ".happy" {
			continue
		}
		out = append(out, tui.WorkspaceEntry{Name: name, Path: filepath.Join(dir, name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// resolveWorkspaceTarget 把用户给的切换目标（相对当前工作区 or 绝对路径）解析成绝对路径。
// 只做路径拼接+规范化，不校验存在性（校验由调用方 os.Stat 负责）。
func resolveWorkspaceTarget(cur, path string) (string, error) {
	target := path
	if !filepath.IsAbs(target) {
		target = filepath.Join(cur, path)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("解析路径失败: %w", err)
	}
	return abs, nil
}

// snapshotRetention 是快照备份的保留期。

// lastUserText 从请求消息里取"最近一条用户文本"，作为 MCP 工具描述预算
// "被提及工具"判定依据（docs/09 §5 / T3）。取不到返回空串。
func lastUserText(msgs []core.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == core.RoleUser && strings.TrimSpace(msgs[i].Text) != "" {
			return msgs[i].Text
		}
	}
	return ""
}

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

// resolveDataDir 确保数据根目录可用。
//
// 2026-11-18 最终设计：**数据根固定为 <用户主目录>/.happy，三平台语义统一**
// （Windows: C:\Users\<u>\.happy，Linux/macOS: ~/.happy），由 internal/homedir 提供。
//
//   - **不读取 HAPPY_HOME 环境变量**（彻底移除；覆盖走 homedir.Set）；
//   - **不回退**到 AppData/Temp/当前目录——固定一个位置，避免数据目录漂移；
//   - 不可写时**明确报错**（而不是悄悄换地方），让用户去修权限或处理环境。
//
// 这样"在哪个目录启动"与"数据存哪"彻底解耦：无论从 build/ 还是任意仓库启动，
// 数据都在 ~/.happy。
//
// 保留 workspace 参数仅为兼容调用签名（不再参与路径计算）。
func resolveDataDir(workspace string) error {
	_ = workspace
	home := homedir.Get()
	if err := ensureDataDir(home); err != nil {
		return fmt.Errorf("数据目录 %s 不可用：%w\n"+
			"  happy 需要在这里保存会话与快照（用于 /undo 和 /resume）。\n"+
			"  请确认该目录存在且当前用户有写权限（或先用管理员修复其 ACL）。", home, err)
	}
	return nil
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
	case "plan", "build", "loop", "default", "yolo", "goal":
		return nil
	}
	return fmt.Errorf("未知模式 %q，可用: plan | build | loop（兼容别名: default | yolo | goal）", m)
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

// notifyApprover 在阻塞等待用户权限确认前先发出异步通知（不受最短耗时阈值限制）。
type notifyApprover struct {
	inner perm.Approver
	live  *liveSession
}

func (n *notifyApprover) Approve(ctx context.Context, req perm.ApprovalRequest) perm.Choice {
	if n.live != nil {
		n.live.NotifyApproval(req)
	}
	return n.inner.Approve(ctx, req)
}

func notifyFromConfig(c config.NotifyConfig) notify.Settings {
	return notify.Settings{
		Enabled:    c.Enabled,
		MinSeconds: c.MinSeconds,
		OnDone:     c.OnDone,
		OnApproval: c.OnApproval,
		OnError:    c.OnError,
		Sound:      c.Sound,
		Channel:    c.Channel,
	}.Normalize()
}

func configFromNotify(s notify.Settings) config.NotifyConfig {
	s = s.Normalize()
	return config.NotifyConfig{
		Enabled:    s.Enabled,
		MinSeconds: s.MinSeconds,
		OnDone:     s.OnDone,
		OnApproval: s.OnApproval,
		OnError:    s.OnError,
		Sound:      s.Sound,
		Channel:    s.Channel,
	}
}
