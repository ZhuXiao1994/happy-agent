// Package tui 实现终端交互层（docs/07）。
package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	// Undo 回滚最近 n 轮文件改动，返回回滚文件数（docs/08 §3.4）
	Undo(n int) (int, error)
	// PendingChanges 列出本会话尚未回滚的文件改动（docs/08 §3.4 /diff）
	PendingChanges() []PendingChange
	// SnapshotUsage 返回快照占用的文件数与字节数（/clean 用）
	SnapshotUsage() (int, int64)
	// CleanSnapshots 清理过期且无引用的快照，返回清理统计
	CleanSnapshots() (int, int64)
	// SnapshotError 返回最近一次快照失败的原因（nil 表示正常）
	SnapshotError() error
	// RecordError 返回最近一次会话记录写入失败的原因（nil 表示正常）
	RecordError() error
	// Sessions 列出可恢复的会话（docs/08 §1.5）
	Sessions() []SessionInfo
	// Resume 按 id 前缀恢复会话
	Resume(prefix string) error
	// SetGoalObjective 设定 goal 判据（docs/14 §4.2）
	SetGoalObjective(obj string)
	// PojiaStats 返回破甲注入计数（docs/00 验收项：破甲生效且可度量）
	PojiaStats() PojiaStatsInfo
	// ModelStatus 返回当前 provider / 模型，以及可切换的 provider 列表。
	ModelStatus() ModelStatusInfo
	// SwitchModel 切换到指定名字的已配置 provider，返回错误（名字未知 / 无 key 等）。
	SwitchModel(providerName string) error
	// ProviderList 返回全部已配置 provider 的概要（/provider 用）。
	ProviderList() []ProviderEntry
	// AddProvider 新增/更新一个 provider 并写入配置文件（/provider add）。
	AddProvider(e ProviderEntry) error
	// RemoveProvider 删除一个 provider 配置（/provider rm）。
	RemoveProvider(name string) error
	// SetProviderDisabled 启用/禁用某个 provider（/provider 二级菜单）。
	SetProviderDisabled(name string, disabled bool) error
	// SetDefaultProvider 把某 provider 设为默认（写配置 default_provider 并切换）。
	SetDefaultProvider(name string) error
	// UpdateProvider 编辑某个 provider 的字段（base_url/model/key 等）。
	UpdateProvider(name string, e ProviderEntry) error
	// FetchModels 从指定网关拉取模型列表（配置 provider 时选模型用）。
	FetchModels(baseURL, apiKey string) ([]string, error)
}

// ProviderEntry 是一个 provider 的概要，用于 /provider 展示与增删。
type ProviderEntry struct {
	Name     string
	Model    string
	BaseURL  string
	KeyEnv   string
	APIKey   string // 仅新增时从交互输入携带；列表展示时为空
	HasKey   bool   // 是否已配置 key（明文或环境变量可解析到）
	Current  bool   // 是否为当前使用的 provider
	Disabled bool   // 是否已禁用
}

// ModelStatusInfo 是 /model 命令的展示数据。
type ModelStatusInfo struct {
	Current    string   // 当前 provider 名
	Model      string   // 当前模型
	BaseURL    string   // 当前网关地址
	Choices    []string // 可切换的 provider 名（含当前）
	Switchable bool     // false 表示无法切换（单 provider 场景/未接线）
}

// PendingChange 是一条待回滚的改动（/diff 展示用）。
type PendingChange struct {
	Path    string
	Existed bool
	Turn    int
}

// PojiaStatsInfo 是破甲计数器的展示形态（避免 tui 依赖 pojia 包）。
type PojiaStatsInfo struct {
	Available       bool // false 表示破甲未启用或 guard 未装配
	RefusalTotal    int
	RefusalPerTurn  int
	ContinueTotal   int
	ContinuePerTurn int
}

// SessionInfo 是会话列表项。
type SessionInfo struct {
	ID      string
	Title   string
	Updated string
	Turns   int
}

// REPL 是交互式终端。
type REPL struct {
	Sess   Session
	Banner string
	Model  string

	// awaitGoalCriteria：/mode goal 后等待用户给出判据
	awaitGoalCriteria bool

	// interactive 为 true 且 stdin 是真终端时，启用逐键读行 + 实时候选。
	// 测试构造的 REPL 默认 false，走整行读取（可用管道喂输入）。
	interactive bool

	// menuFn 可替换"↑↓ 菜单"的实现，供测试注入（逐键菜单无法在测试环境跑）。
	// 为 nil 时用平台默认 selectMenu。
	menuFn func(title string, options []string, def int) (int, bool)

	out *bufio.Writer
	in  *bufio.Reader
}

// menu 调用可注入的菜单实现；未注入则用平台 selectMenu。
func (r *REPL) menu(title string, options []string, def int) (int, bool) {
	if r.menuFn != nil {
		return r.menuFn(title, options, def)
	}
	return r.selectMenu(title, options, def)
}

// New 创建 REPL。
func New(sess Session, banner string) *REPL {
	// 用 ColorEnabled() 而不是 noColorEnv()：后者只查环境变量，漏掉了
	// Windows 传统控制台不支持 ANSI 的情况（里程碑 178 乱码缺陷）。
	style.Init(!ColorEnabled())
	return &REPL{
		Sess:        sess,
		Banner:      banner,
		interactive: true,
		out:         bufio.NewWriter(os.Stdout),
		in:          bufio.NewReader(os.Stdin),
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

		case core.EvCompacted:
			// 与 cmd/happy 的 renderEvent 保持一致（里程碑 133）。
			if streaming {
				fmt.Fprintln(r.out)
				streaming = false
			}
			n := 0
			if e.Text != nil {
				n = len([]rune(e.Text.Delta))
			}
			fmt.Fprintf(r.out, "%s\n",
				style.FG(style.Muted, fmt.Sprintf("  ⌁ 上下文已压缩（摘要 %d 字），后续对话基于摘要继续", n)))
			r.out.Flush()

		case core.EvGoalProgress:
			if e.Text != nil && e.Text.Delta != "" {
				if streaming {
					fmt.Fprintln(r.out)
					streaming = false
				}
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Goal, e.Text.Delta))
				r.out.Flush()
			}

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
			// 与 cmd/happy 的 renderEvent 保持一致（里程碑 135）。
			if e.Finished != nil && (e.Finished.InputTokens > 0 || e.Finished.OutputTokens > 0) {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
					fmt.Sprintf("  %d in / %d out tokens",
						e.Finished.InputTokens, e.Finished.OutputTokens)))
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
				case "aborted":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[用户中止，任务已停止]"))
				case "blocked":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[目标受阻，已停止]"))
				case "goal-timeout":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[goal 已达时长上限，停止]"))
				case "turn-timeout":
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[本轮已运行过久，停止。长任务请用 /mode goal]"))
				case "budget-exceeded":
					final := ""
					if e.Finished.Final != "" {
						final = " " + e.Finished.Final
					}
					fmt.Fprintln(r.out, style.FG(style.Warn, "\n[成本预算已用完，停止]"+final))
				case "error":
					// 先展示已经收到的部分内容（如流中断前的回答），再报错，
					// 否则用户会以为模型什么都没说。
					if e.Finished.Final != "" {
						fmt.Fprintf(r.out, "\n%s\n", style.FG(style.Warn,
							"[回答不完整，以下是已收到的部分]"))
					}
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
	// 一次性诊断：说明本轮实际用逐键还是整行，以及原因。
	// （里程碑 181 用户反馈"候选不能选"时，先确认走没走到逐键路径。）
	if r.interactive {
		if isInteractiveInput() {
			fmt.Fprintln(r.out, style.FG(style.Muted, "[逐键模式] 输入 / 可上下选择候选"))
		} else {
			fmt.Fprintln(r.out, style.FG(style.Warn,
				"[整行模式] stdin 不是交互终端 —— 逐键联想不可用（这解释了为什么候选不能上下选）"))
		}
		r.out.Flush()
	}
	for {
		r.printStatusBar()

		// 真终端里用逐键读行（边打边弹命令候选）；管道/测试环境退回整行。
		var line string
		var err error
		if r.interactive && isInteractiveInput() {
			// 逐键层自己会画提示符与候选。
			var got bool
			line, got = r.readLineInteractive()
			if !got {
				fmt.Fprint(r.out, style.FG(style.User, "> "))
				r.out.Flush()
				line, err = r.in.ReadString('\n')
			}
		} else {
			fmt.Fprint(r.out, style.FG(style.User, "> "))
			r.out.Flush()
			line, err = r.in.ReadString('\n')
		}
		if err != nil {
			fmt.Fprintln(r.out)
			return nil
		}
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "/") {
			// 指令联想（里程碑 180）：唯一前缀自动补全并执行；多候选则
			// 打印下拉列表；完全没有任何匹配才交给 handleCommand 报未知命令。
			if expanded, handled := r.expandCommand(text); handled {
				if expanded == "" {
					continue // 只展示了候选列表，不执行
				}
				text = expanded
			}
			if quit := r.handleCommand(text); quit {
				return nil
			}
			continue
		}
		// goal 模式刚切换、判据未定时，下一条消息作为判据（docs/14 §4.2）
		if r.awaitGoalCriteria {
			r.awaitGoalCriteria = false
			r.Sess.SetGoalObjective(text)
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Goal, "已设定判据: "+text))
			r.out.Flush()
			// 判据通常就是任务本身，直接执行——否则用户要把同一句话打两遍。
			r.showRunNotice(r.Sess.Run(ctx, text))
			r.reportSnapshotError()
			continue
		}
		r.showRunNotice(r.Sess.Run(ctx, text))
		r.reportSnapshotError()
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
	// 参数前缀归一化（里程碑 157）。
	//
	// 用户最初要求用 Tab 键切模式，但那需要关掉终端行缓冲自己处理每个按键，
	// 无法自动化测试（管道下拿不到逐键输入），而且退格/IME 选字做不好
	// 会直接伤到中文输入——风险大于收益。
	//
	// 改为让命令本身更好敲：`/mode p` = `/mode plan`、`/perm g` = `/perm global`。
	// 前缀匹配是纯函数，可测。
	var choices []string
	switch name {
	case "/mode":
		choices = modeChoices
	case "/perm":
		choices = permChoices
	case "/model":
		// provider 名前缀展开（/model ds → /model deepseek），数据来自会话。
		choices = r.Sess.ModelStatus().Choices
	}
	if len(choices) > 0 {
		arg = expandPrefix(arg, choices)
	}

	switch name {
	case "/quit", "/exit", "/q":
		return true

	case "/help", "/h":
		fmt.Fprint(r.out, helpText())
		r.out.Flush()

	case "/clean":
		// docs/08 §1.4：删除必须二次确认并显示将删除的文件总大小。
		files, bytes := r.Sess.SnapshotUsage()
		if files == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, "没有快照文件"))
			r.out.Flush()
			break
		}
		fmt.Fprintf(r.out, "快照目录：%d 个文件，共 %s\n", files, humanBytes(bytes))
		fmt.Fprintf(r.out, "将清理：超过 14 天且未被 undo 索引引用的备份\n")
		fmt.Fprintf(r.out, "确认清理？输入 yes 继续：")
		r.out.Flush()

		var answer string
		if err := r.readAnswer(&answer); err != nil || answer != "yes" {
			fmt.Fprintln(r.out, style.FG(style.Muted, "已取消"))
			r.out.Flush()
			break
		}
		n, freed := r.Sess.CleanSnapshots()
		if n == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, "没有可清理的内容（都还在保留期内或被 undo 引用）"))
		} else {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
				fmt.Sprintf("已清理 %d 个文件，释放 %s", n, humanBytes(freed))))
		}
		r.out.Flush()

	case "/diff":
		// docs/08 §3.4：显示本会话所有未回滚的改动。
		// 痛点：/undo 存在，但用户不知道"现在攒了几轮、改了哪些文件"，
		// 只能盲敲 /undo 1 试。
		changes := r.Sess.PendingChanges()
		if len(changes) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, "本会话还没有文件改动"))
			r.out.Flush()
			break
		}
		// 按轮次分组展示
		byTurn := map[int][]PendingChange{}
		var turns []int
		for _, ch := range changes {
			if _, ok := byTurn[ch.Turn]; !ok {
				turns = append(turns, ch.Turn)
			}
			byTurn[ch.Turn] = append(byTurn[ch.Turn], ch)
		}
		sort.Sort(sort.Reverse(sort.IntSlice(turns)))

		fmt.Fprintf(r.out, "本会话改动：%d 个文件，%d 轮可回滚\n", len(changes), len(turns))
		for _, tn := range turns {
			fmt.Fprintf(r.out, "  [第 %d 轮]\n", tn)
			for _, ch := range byTurn[tn] {
				rel := ch.Path
				if wd, err := os.Getwd(); err == nil {
					if rp, err := filepath.Rel(wd, ch.Path); err == nil {
						rel = rp
					}
				}
				mark := style.FG(style.Muted, "(新建)")
				if ch.Existed {
					mark = style.FG(style.Muted, "(修改)")
				}
				fmt.Fprintf(r.out, "    %s %s\n", rel, mark)
			}
		}
		fmt.Fprintln(r.out, style.FG(style.Muted, "用 /undo [n] 回滚最近 n 轮"))
		r.out.Flush()

	case "/undo":
		n := 1
		if arg != "" {
			if v, err := strconv.Atoi(arg); err == nil && v > 0 {
				n = v
			}
		}
		cnt, err := r.Sess.Undo(n)
		if err != nil {
			// "没有可回滚的改动"是正常状态，不是错误。
			// 用 "回滚失败 + 红色" 会让用户以为出了问题。
			msg := err.Error()
			if strings.Contains(msg, "没有可回滚") {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, "没有可回滚的改动（本会话还没改过文件，或已经全部回滚）"))
			} else if cnt > 0 {
				// 部分成功：里程碑 171。
				// 只说"回滚失败"会让用户以为一个都没恢复。
				fmt.Fprintf(r.out, "%s\n",
					style.FG(style.Warn, fmt.Sprintf("已回滚 %d 个文件，其余失败: %s", cnt, msg)))
			} else {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "回滚失败: "+msg))
			}
		} else {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, fmt.Sprintf("已回滚 %d 个文件（最近 %d 轮）", cnt, n)))
		}
		r.out.Flush()

	case "/sessions":
		list := r.Sess.Sessions()
		if len(list) == 0 {
			fmt.Fprintln(r.out, "本工作区没有历史会话")
		} else {
			fmt.Fprintln(r.out, style.FG(style.Muted, "  历史会话（最近优先）:"))
			for _, s := range list {
				fmt.Fprintf(r.out, "    %s  %s  %d 轮  %s\n",
					style.FG(style.Accent, s.ID), style.FG(style.Muted, s.Updated),
					s.Turns, style.FG(style.Assistant, s.Title))
			}
			fmt.Fprintln(r.out, style.FG(style.Muted, "  用 /resume <id前缀> 恢复"))
		}
		r.out.Flush()

	case "/resume":
		if arg == "" {
			fmt.Fprintln(r.out, "用法: /resume <id前缀>")
		} else if err := r.Sess.Resume(arg); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, err.Error()))
		} else {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, "已恢复会话 "+arg))
		}
		r.out.Flush()

	case "/mode":
		if arg == "" {
			fmt.Fprintf(r.out, "当前模式: %s\n可用: plan | default | yolo | goal\n",
				style.FG(style.Accent, r.Sess.Mode()))
		} else if arg != "plan" && arg != "default" && arg != "yolo" && arg != "goal" {
			// 非法模式名必须拒绝。
			//
			// 缺陷（里程碑 89）：原来直接把 arg 塞给 SetMode 并回显
			// "模式已切换为 badmode"，用户以为切到了某个模式，
			// 实际 Gate 里 plan/yolo 的判断全不匹配，退化成 default。
			// 行为虽然偏保守（不会放开权限），但**显示与实际不一致**。
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
				"未知模式 "+arg+"，未切换。可用: plan | default | yolo | goal（可只写首字母）"))
		} else {
			r.Sess.SetMode(arg)
			msg := "模式已切换为 " + arg
			// /mode goal <判据>：带参直接设定
			if arg == "goal" {
				if len(parts) > 2 {
					obj := strings.Join(parts[2:], " ")
					r.Sess.SetGoalObjective(obj)
					msg += "，判据: " + obj
				} else {
					// 文档 14 §4.2：不带判据时追问一句
					msg += "\n" + style.FG(style.Goal, "这个 goal 的完成判据是什么？下一条消息将作为判据。")
					r.awaitGoalCriteria = true
				}
			}
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, msg))
		}
		r.out.Flush()

	case "/model":
		st := r.Sess.ModelStatus()
		if arg == "" {
			// 无参：显示当前 + 可选项。
			fmt.Fprintf(r.out, "当前 provider: %s\n", style.FG(style.Accent, st.Current))
			fmt.Fprintf(r.out, "模型: %s\n", style.FG(style.Accent, st.Model))
			if st.BaseURL != "" {
				fmt.Fprintf(r.out, "网关: %s\n", style.FG(style.Muted, st.BaseURL))
			}
			if st.Switchable && len(st.Choices) > 0 {
				fmt.Fprintf(r.out, "可切换: %s\n", style.FG(style.Muted, strings.Join(st.Choices, " | ")))
				fmt.Fprintln(r.out, style.FG(style.Muted, "用法: /model <名字> 切换到该 provider"))
			} else {
				fmt.Fprintln(r.out, style.FG(style.Muted, "（只配置了一个 provider，无其它可切换）"))
			}
		} else {
			// 切换。arg 已在前面按 provider 名做前缀展开（见 expandPrefix）。
			if err := r.Sess.SwitchModel(arg); err != nil {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "切换失败: "+err.Error()))
			} else {
				ns := r.Sess.ModelStatus()
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
					fmt.Sprintf("已切换到 provider %s（模型 %s）", ns.Current, ns.Model)))
			}
		}
		r.out.Flush()

	case "/provider":
		r.handleProvider(parts)
		r.out.Flush()

	case "/perm":
		switch arg {
		case "":
			// M17：plan 模式会强制只读，边界值虽仍是用户设的那个，
			// 但写入被压制——必须让用户看到这一点，否则会以为设置没生效。
			suffix := ""
			if r.Sess.Mode() == "plan" {
				suffix = style.FG(style.Muted, "  (plan 覆盖：当前只读)")
			}
			fmt.Fprintf(r.out, "边界: %s%s\n", r.Sess.Boundary(), suffix)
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
		case "stats":
			// docs/00 验收项：破甲生效且可度量
			st := r.Sess.PojiaStats()
			if !st.Available {
				fmt.Fprintln(r.out, style.FG(style.Muted,
					"破甲未启用，没有计数。\n  开启方式：/pojia on（本次会话），或启动时加 --pojia"))
				break
			}
			fmt.Fprintf(r.out, "破甲计数（本会话）:\n")
			fmt.Fprintf(r.out, "  拒答恢复  累计 %d 次，本轮 %d 次\n", st.RefusalTotal, st.RefusalPerTurn)
			fmt.Fprintf(r.out, "  截断续写  累计 %d 次，本轮 %d 次\n", st.ContinueTotal, st.ContinuePerTurn)
			if st.RefusalTotal == 0 && st.ContinueTotal == 0 {
				fmt.Fprintln(r.out, style.FG(style.Muted, "  （还没有触发过——模型没有拒答，也没被截断）"))
			}
		default:
			fmt.Fprintln(r.out, "用法: /pojia [on|off|stats]")
		}
		r.out.Flush()

	default:
		fmt.Fprintf(r.out, "未知命令 %s，/help 查看可用命令\n", name)
		r.out.Flush()
	}
	return false
}

// handleProvider 处理 /provider 命令（里程碑 180）。
//
//	/provider                 列出全部 provider
//	/provider add <名字>      交互式新增（base_url / model / key 或 key_env）
//	/provider rm <名字>       删除（不能删当前在用的）
func (r *REPL) handleProvider(parts []string) {
	sub := ""
	if len(parts) > 1 {
		sub = strings.ToLower(parts[1])
	}
	switch sub {
	case "":
		list := r.Sess.ProviderList()
		// 选项文本 = 已有 provider + 末尾「+ 新增供应商」。
		// 空列表也进菜单，这样至少能选"新增"。
		opts := make([]string, 0, len(list)+1)
		curIdx := 0
		for i, p := range list {
			mark := "  "
			if p.Current {
				mark = "* "
				curIdx = i
			}
			keyState := "无 key"
			if p.HasKey {
				keyState = "有 key"
			}
			if p.Disabled {
				keyState = "已禁用"
			}
			opts = append(opts, fmt.Sprintf("%s%-14s %s · %s · %s",
				mark, p.Name, p.Model, p.BaseURL, keyState))
		}
		addIdx := len(opts) // "新增"项的下标
		opts = append(opts, "+ 新增供应商（填写 base_url / model / key）")

		if len(list) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, "尚未配置任何 provider。"))
		} else {
			fmt.Fprintln(r.out, style.FG(style.Accent, "已配置的 provider:"))
		}

		// 优先走逐键 ↑↓ 菜单。不可用则退回数字输入。
		if idx, ok := r.menu("选择要切换的 provider，或新增（当前标 *）:", opts, curIdx); ok {
			if idx == addIdx {
				r.providerAddFlow("") // 菜单新增：先问名字
				return
			}
			r.providerActions(list, idx)
			return
		}

		// 兜底：整行模式 → 打印编号 + 数字选择（编号 0 或 N+1 = 新增）。
		for i, o := range opts {
			line := fmt.Sprintf("%d) %s", i+1, o)
			if i < len(list) && list[i].Current {
				fmt.Fprintln(r.out, style.FG(style.Accent, line))
			} else {
				fmt.Fprintln(r.out, line)
			}
		}
		fmt.Fprint(r.out, style.FG(style.Muted,
			fmt.Sprintf("输入编号切换/新增（1~%d，回车跳过）: ", len(opts))))
		r.out.Flush()
		var ans string
		if err := r.readAnswer(&ans); err != nil {
			r.out.Flush()
			return
		}
		ans = strings.TrimSpace(ans)
		if ans == "" {
			return
		}
		n, perr := strconv.Atoi(ans)
		if perr != nil || n < 1 || n > len(opts) {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
				fmt.Sprintf("无效选择 %q（应为 1~%d 的编号）", ans, len(opts))))
			return
		}
		if n-1 == addIdx {
			r.providerAddFlow("")
			return
		}
		r.providerActions(list, n-1)

	case "add":
		if len(parts) < 3 {
			fmt.Fprintln(r.out, "用法: /provider add <名字>")
			return
		}
		r.providerAddFlow(parts[2])

	case "rm", "remove", "del", "delete":
		if len(parts) < 3 {
			fmt.Fprintln(r.out, "用法: /provider rm <名字>")
			return
		}
		name := parts[2]
		if err := r.Sess.RemoveProvider(name); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "删除失败: "+err.Error()))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, fmt.Sprintf("已删除 provider %q 的配置。", name)))

	default:
		fmt.Fprintln(r.out, "用法: /provider [add <名字>|rm <名字>]")
	}
}

// providerActions 对一个选中的 provider 弹出二级操作菜单（里程碑 187）。
//
//  1. 启用/禁用   2. 编辑   3. 删除   4. 切换为当前（若尚非当前）
//
// 这就是"选中一个 provider → 回车 → 弹操作菜单"的维护闭环。
func (r *REPL) providerActions(list []ProviderEntry, idx int) {
	if idx < 0 || idx >= len(list) {
		return
	}
	p := list[idx]
	// 构造动作项（随状态变化）。
	var labels []string
	var actions []string // 与 labels 对应的动作标识
	if !p.Current {
		labels = append(labels, "切换为当前 provider（仅本次会话）")
		actions = append(actions, "switch")
	}
	// "设为默认"：写配置文件 default_provider，下次启动也用它，并立即切换。
	labels = append(labels, "设为默认供应商（写入配置，下次启动也用它）")
	actions = append(actions, "default")
	// 禁用/启用
	if p.Disabled {
		labels = append(labels, "启用（解除禁用）")
		actions = append(actions, "enable")
	} else {
		labels = append(labels, "禁用")
		actions = append(actions, "disable")
	}
	labels = append(labels, "编辑（base_url / model / key）")
	actions = append(actions, "edit")
	labels = append(labels, "删除")
	actions = append(actions, "delete")
	labels = append(labels, "取消")
	actions = append(actions, "cancel")

	title := fmt.Sprintf("provider %q：选择操作", p.Name)

	// 优先 ↑↓ 菜单；否则数字。
	chosen := -1
	if i, ok := r.menu(title, labels, 0); ok {
		chosen = i
	} else {
		for i, l := range labels {
			fmt.Fprintf(r.out, "%d) %s\n", i+1, l)
		}
		fmt.Fprint(r.out, style.FG(style.Muted, "输入编号选择操作（回车跳过）: "))
		r.out.Flush()
		var ans string
		if err := r.readAnswer(&ans); err != nil {
			return
		}
		ans = strings.TrimSpace(ans)
		if ans == "" {
			return
		}
		n, perr := strconv.Atoi(ans)
		if perr != nil || n < 1 || n > len(labels) {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
				fmt.Sprintf("无效选择 %q（应为 1~%d）", ans, len(labels))))
			return
		}
		chosen = n - 1
	}
	if chosen < 0 || chosen >= len(actions) {
		return
	}

	switch actions[chosen] {
	case "switch":
		// 找原始下标（actions 可能少了 switch 项，需按名字切）。
		r.switchProviderByName(p.Name, p.Current)
	case "default":
		if err := r.Sess.SetDefaultProvider(p.Name); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "设为默认失败: "+err.Error()))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
			fmt.Sprintf("已把 %q 设为默认供应商（写入配置，并已切换为当前）", p.Name)))
	case "enable":
		if err := r.Sess.SetProviderDisabled(p.Name, false); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "启用失败: "+err.Error()))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
			fmt.Sprintf("已启用 provider %q", p.Name)))
	case "disable":
		if err := r.Sess.SetProviderDisabled(p.Name, true); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "禁用失败: "+err.Error()))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
			fmt.Sprintf("已禁用 provider %q（可用 /provider 再启用）", p.Name)))
	case "edit":
		r.providerEditFlow(p)
	case "delete":
		// 删除需二次确认。
		fmt.Fprintf(r.out, "%s", style.FG(style.Warn,
			fmt.Sprintf("确认删除 provider %q ？输入 yes 确认：", p.Name)))
		r.out.Flush()
		var ans string
		if err := r.readAnswer(&ans); err != nil || strings.TrimSpace(strings.ToLower(ans)) != "yes" {
			fmt.Fprintln(r.out, style.FG(style.Muted, "已取消"))
			r.out.Flush()
			return
		}
		if err := r.Sess.RemoveProvider(p.Name); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "删除失败: "+err.Error()))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
			fmt.Sprintf("已删除 provider %q", p.Name)))
	}
}

// switchProviderByName 按名字切换（供二级菜单用）。
func (r *REPL) switchProviderByName(name string, isCurrent bool) {
	if isCurrent {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
			fmt.Sprintf("%q 已经是当前 provider", name)))
		return
	}
	if err := r.Sess.SwitchModel(name); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "切换失败: "+err.Error()))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		fmt.Sprintf("已切换到 provider %q", name)))
}

// providerEditFlow 编辑一个已有 provider：逐项问，空回车保持原值。
func (r *REPL) providerEditFlow(p ProviderEntry) {
	fmt.Fprintln(r.out, style.FG(style.Muted, "（每项直接回车则保持原值）"))
	e := ProviderEntry{}
	if v, err := r.askFieldDefault("base_url", p.BaseURL); err != nil {
		r.providerAbort(err)
		return
	} else {
		e.BaseURL = v
	}
	if v, err := r.askFieldDefault("model", p.Model); err != nil {
		r.providerAbort(err)
		return
	} else {
		e.Model = v
	}
	// key：允许改明文 / 改环境变量 / 保持。
	curKeyHint := "未设置"
	if p.HasKey {
		curKeyHint = "已设置"
	}
	kv, err := r.askField(fmt.Sprintf("api_key（当前%s；直接填空回车保持，填新值覆盖，@ENV 用环境变量）", curKeyHint))
	if err != nil {
		r.providerAbort(err)
		return
	}
	if kv != "" {
		if strings.HasPrefix(kv, "@") {
			e.KeyEnv = strings.TrimPrefix(kv, "@")
		} else {
			e.APIKey = kv
		}
	}
	if e.BaseURL == "" && e.Model == "" && e.APIKey == "" && e.KeyEnv == "" {
		fmt.Fprintln(r.out, style.FG(style.Muted, "未做任何修改。"))
		return
	}
	if err := r.Sess.UpdateProvider(p.Name, e); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "保存失败: "+err.Error()))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		fmt.Sprintf("已更新 provider %q", p.Name)))
}

// askFieldDefault 提示输入，空值返回空串（表示保持原值）。
func (r *REPL) askFieldDefault(label, cur string) (string, error) {
	fmt.Fprintf(r.out, "%s [%s]: ", style.FG(style.Muted, label), cur)
	r.out.Flush()
	var s string
	if err := r.readAnswer(&s); err != nil {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

// switchProviderAt 切换到 list[idx] 指定的 provider 并打印结果。
func (r *REPL) switchProviderAt(list []ProviderEntry, idx int) {
	if idx < 0 || idx >= len(list) {
		return
	}
	target := list[idx].Name
	if list[idx].Current {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
			fmt.Sprintf("%q 已经是当前 provider", target)))
		return
	}
	if err := r.Sess.SwitchModel(target); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "切换失败: "+err.Error()))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		fmt.Sprintf("已切换到 provider %q", target)))
}

// providerAddFlow 交互式新增一个 provider（/provider add 与菜单"新增"共用）。
// name 为空时先追问名字（菜单进入时走这条）。
func (r *REPL) providerAddFlow(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		var err error
		if name, err = r.askField("新 provider 名字（如 deepseek）"); err != nil {
			r.providerAbort(err)
			return
		}
		name = strings.TrimSpace(name)
	}
	if name == "" {
		fmt.Fprintln(r.out, style.FG(style.Error, "名字不能为空，已取消。"))
		return
	}
	// 若已存在，提示将覆盖。
	for _, p := range r.Sess.ProviderList() {
		if p.Name == name {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Warn,
				fmt.Sprintf("提示：provider %q 已存在，继续将覆盖其配置。", name)))
		}
	}
	e := ProviderEntry{Name: name}
	var err error
	// 顺序：base_url → key → 拉模型列表选 → 保存。
	// key 放在 model 之前，因为拉模型列表需要先有 key 去鉴权。
	if e.BaseURL, err = r.askField("base_url（如 https://api.deepseek.com/v1）"); err != nil {
		r.providerAbort(err)
		return
	}
	if strings.TrimSpace(e.BaseURL) == "" {
		fmt.Fprintln(r.out, style.FG(style.Error, "base_url 不能为空，已取消。"))
		return
	}
	keyInput, err := r.askField("api_key（直接填 key；输入 @环境变量名 则用环境变量，如 @DEEPSEEK_API_KEY）")
	if err != nil {
		r.providerAbort(err)
		return
	}
	keyInput = strings.TrimSpace(keyInput)
	switch {
	case keyInput == "":
		fmt.Fprintln(r.out, style.FG(style.Error, "必须提供 api_key 或 @环境变量名，已取消。"))
		return
	case strings.HasPrefix(keyInput, "@"):
		e.KeyEnv = strings.TrimPrefix(keyInput, "@")
	default:
		e.APIKey = keyInput
	}
	// 拉模型列表让人选（不再手打模型名）。
	e.Model = r.chooseModel(e.BaseURL, e.APIKey, e.KeyEnv)
	if strings.TrimSpace(e.Model) == "" {
		fmt.Fprintln(r.out, style.FG(style.Error, "未选择模型，已取消。"))
		return
	}
	if err := r.Sess.AddProvider(e); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "新增失败: "+err.Error()))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		fmt.Sprintf("已新增 provider %q（模型 %s），已写入配置文件。用 /model %s 或 /provider 切换过去。", name, e.Model, name)))
}

// chooseModel 拉取网关模型列表让人选；拉取失败则退回手输。
// apiKey 可能为空（用环境变量），此时拉列表可能鉴权失败，也回退手输。
func (r *REPL) chooseModel(baseURL, apiKey, keyEnv string) string {
	// 若 key 来自环境变量，取出实际值用于拉列表。
	if apiKey == "" && keyEnv != "" {
		apiKey = os.Getenv(keyEnv)
	}
	fmt.Fprint(r.out, style.FG(style.Muted, "正在拉取模型列表… "))
	r.out.Flush()
	models, err := r.Sess.FetchModels(baseURL, apiKey)
	if err != nil || len(models) == 0 {
		if err != nil {
			fmt.Fprintf(r.out, "\n%s\n", style.FG(style.Warn,
				"拉取模型列表失败: "+err.Error()))
		} else {
			fmt.Fprintln(r.out)
		}
		fmt.Fprintln(r.out, style.FG(style.Muted, "改为手动输入模型名（可用 /provider 之后调整）。"))
		m, ferr := r.askField("model（如 deepseek-chat）")
		if ferr != nil {
			return ""
		}
		return strings.TrimSpace(m)
	}
	fmt.Fprintln(r.out, style.FG(style.Muted, fmt.Sprintf("拉到 %d 个模型，请选择：", len(models))))

	// 优先 ↑↓ 菜单；不可用则数字选择；再不行手输。
	if idx, ok := r.menu("选择模型:", models, 0); ok {
		return models[idx]
	}
	for i, m := range models {
		fmt.Fprintf(r.out, "%d) %s\n", i+1, m)
	}
	fmt.Fprint(r.out, style.FG(style.Muted, fmt.Sprintf("输入编号选择模型（1~%d，直接回车则手输）: ", len(models))))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return ""
	}
	ans = strings.TrimSpace(ans)
	if ans == "" {
		m, ferr := r.askField("model（如 deepseek-chat）")
		if ferr != nil {
			return ""
		}
		return strings.TrimSpace(m)
	}
	n, perr := strconv.Atoi(ans)
	if perr != nil || n < 1 || n > len(models) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
			fmt.Sprintf("无效选择 %q（应为 1~%d）", ans, len(models))))
		return ""
	}
	return models[n-1]
}

// askField 打印提示并读取一行输入。
func (r *REPL) askField(label string) (string, error) {
	fmt.Fprintf(r.out, "%s: ", style.FG(style.Muted, label))
	r.out.Flush()
	var s string
	if err := r.readAnswer(&s); err != nil {
		return "", err
	}
	return strings.TrimSpace(s), nil
}

// providerAbort 在读取中断（EOF）时提示并回滚本次操作（未写入即安全）。
func (r *REPL) providerAbort(err error) {
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "输入中断，已取消: "+err.Error()))
}

// expandCommand 对以 / 开头的输入做联想处理。
//
// 返回值 (expanded, handled)：
//   - handled=false：输入已经是完整命令（或无法联想），交给 handleCommand。
//   - handled=true, expanded!=""：补全后的完整命令，调用方用它替换后再执行。
//   - handled=true, expanded==""：只打印了候选列表，调用方不应执行。
func (r *REPL) expandCommand(text string) (string, bool) {
	parts := strings.Fields(text)
	name := parts[0]
	// 已经是精确命中的命令或别名 → 直接执行，不做联想。
	if isExactCommand(name) {
		return text, false
	}
	matches, resolved := commandSuggestions(name)
	if len(matches) == 0 {
		return text, false // 无任何联想，交给 handleCommand 报未知命令
	}
	if resolved != "" {
		// 唯一前缀：补全命令名，保留后面的参数。
		rest := strings.TrimSpace(strings.TrimPrefix(text, name))
		if rest != "" {
			return resolved + " " + rest, true
		}
		return resolved, true
	}
	// 多个候选：展示下拉列表。
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, fmt.Sprintf("匹配 \"%s\" 的命令:", name)))
	for _, m := range matches {
		fmt.Fprintf(r.out, "  %s\n", m)
	}
	return "", true
}

// isExactCommand 判断 name 是否精确等于某个命令或别名。
func isExactCommand(name string) bool {
	for _, c := range commandRegistry {
		if c.Name == name {
			return true
		}
		for _, a := range c.Aliases {
			if a == name {
				return true
			}
		}
	}
	return false
}

func helpText() string {
	return `可用命令:
  /mode [plan|default|yolo|goal]   切换运行模式（默认 default）
  /model [名字]                    查看 / 切换 provider（模型）
  /provider [add|rm 名字]          查看 / 新增 / 删除供应商配置
  /perm [global|workspace]         切换文件边界
  /pojia [on|off|stats]            切换破甲 / 查看注入计数
  /diff                            列出本会话未回滚的文件改动
  /clean                           清理过期快照备份（需确认）
  /undo [n]                        回滚最近 n 轮文件改动（默认 1）
  /sessions                        列出历史会话
  /resume <id前缀>                 恢复指定会话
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

// readAnswer 读取一行确认输入。
func (r *REPL) readAnswer(out *string) error {
	line, err := r.in.ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	*out = strings.TrimSpace(line)
	return nil
}

// humanBytes 把字节数转成可读大小。
func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGT"[exp])
}

// reportSnapshotError 在快照失败时提示用户——
// 没有快照就没有 /undo，这必须让人知道。
func (r *REPL) reportSnapshotError() {
	if err := r.Sess.SnapshotError(); err != nil {
		fmt.Fprintf(r.out, "\n%s\n", style.FG(style.Warn, "⚠ "+err.Error()))
	}
	// 会话记录写不进去意味着 /resume、--last 都会丢，
	// 和快照失败一样属于"静默丢数据"，必须提示。
	if err := r.Sess.RecordError(); err != nil {
		fmt.Fprintf(r.out, "\n%s\n", style.FG(style.Warn, "⚠ "+err.Error()))
	}
	r.out.Flush()
}

// modeChoices 是 /mode 的合法参数（顺序即帮助里的展示顺序）。
var modeChoices = []string{"plan", "default", "yolo", "goal"}

// permChoices 是 /perm 的合法参数。
var permChoices = []string{"workspace", "global"}

// expandPrefix 把唯一前缀展开成完整值；无匹配或多义时原样返回。
//
// 多义时不猜（比如将来有了 "plan" 和 "planx"，"p" 就原样返回），
// 让后续的合法性检查报错——猜错的代价比报错大。
func expandPrefix(arg string, choices []string) string {
	if arg == "" {
		return arg
	}
	for _, c := range choices {
		if c == arg {
			return arg // 已经是完整值
		}
	}
	var hit string
	n := 0
	for _, c := range choices {
		if strings.HasPrefix(c, arg) {
			hit = c
			n++
		}
	}
	if n == 1 {
		return hit
	}
	return arg
}

// showRunNotice 打印 Run 返回值里"需要用户知道"的部分。
//
// 里程碑 167：REPL 原来写成 `r.Sess.Run(ctx, text)`——**丢弃了返回值**。
// 而 Bash 改动的告知正是拼在 res.Final 里的，
// 于是那条提示只在单次任务模式出现，REPL 模式下完全看不到。
//
// 这也是"多路径只改一条"的又一例：我上一轮已经因为
// "单次任务不经过 liveSession"踩过一次，这次是反方向。
func (r *REPL) showRunNotice(res core.TurnResult) {
	idx := strings.Index(res.Final, core.BashChangeHeader)
	if idx < 0 {
		return
	}
	// 只补打追加的那段（正文已经由 sink 流式渲染过了）
	fmt.Fprint(r.out, style.FG(style.Warn, res.Final[idx:]))
	fmt.Fprintln(r.out)
	r.out.Flush()
}
