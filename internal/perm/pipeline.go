package perm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Approver 由 UI 实现，向用户请求确认（docs/01 §4.3）。
type Approver interface {
	// Approve 阻塞直到用户决定；ctx 取消时返回 Deny。
	Approve(ctx context.Context, req ApprovalRequest) Choice
}

// Choice 是用户的选择。
type Choice int

const (
	ChoiceYes Choice = iota
	ChoiceNo
	ChoiceAlwaysDir // 本目录允许
	ChoiceStop      // 拒绝并停止任务
)

// ApprovalTier 是权限决策的三级分类（R-01）：
//   - TierAutoApprovable：可自动批准项（auto 档位可静默放行，ask 档位询问）
//   - TierMustApprove：必须批准项（破坏性 confirmPatterns、含环境变量的写路径、
//     外部 MCP 工具、非 global 越界写），任何模式（含 yolo/goal/loop）及自动审批器均不得静默越过
//   - TierHardDeny：硬拒绝项（plan 只读写拦截、危险命令、系统保护目录、workspace 越界），
//     直接拒绝，不弹窗
type ApprovalTier int

const (
	TierAutoApprovable ApprovalTier = iota
	TierMustApprove
	TierHardDeny
)

// ApprovalRequest 是一次确认请求。
type ApprovalRequest struct {
	Tool        string
	Target      string // 路径或命令
	Reason      string
	Preview     string
	Risk        string // low | medium | high
	MustApprove bool   // true 表示必须由人工批准，任何模式与自动审批器不得静默放行
}

// Mode 是运行模式（docs/14 §1）。
type Mode string

const (
	ModePlan    Mode = "plan"
	ModeBuild   Mode = "build"
	ModeDefault Mode = "default"
	ModeYolo    Mode = "yolo"
	ModeGoal    Mode = "goal"
	ModeLoop    Mode = "loop"
)

// ApprovalLevel 是批准策略正交维度（阶段四，与工作流模式解耦）。
type ApprovalLevel string

const (
	LevelReadOnly ApprovalLevel = "read-only"
	LevelAsk      ApprovalLevel = "ask"
	LevelAuto     ApprovalLevel = "auto"
	LevelFull     ApprovalLevel = "full"
)

// Gate 把守卫、模式、审批统一成一次判定。
//
// 里程碑 206：mode 必须**在运行时可变**；
// 阶段四扩展：支持独立的 approvalLevel 覆盖（如 read-only + loop 或 ask + goal），
// 未显式覆盖时自动由 Mode 推导，100% 兼容原有五模式预设。
type Gate struct {
	Guard *Guard

	mu            sync.RWMutex
	mode          Mode
	approvalLevel ApprovalLevel // 空表示由 mode 推导
	approver      Approver
}

// NewGate 创建判定器。
func NewGate(g *Guard, ap Approver, mode Mode) *Gate {
	return &Gate{Guard: g, approver: ap, mode: mode}
}

// SetApprover 替换审批器（里程碑 207）。
//
// 交互式 REPL 启动后要把审批接管过去：确认框改成画在备用屏的模态弹窗里，
// 而不是直接往终端写（直写的框不会被整屏重绘擦掉）。单次任务路径不替换。
func (g *Gate) SetApprover(ap Approver) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.approver = ap
	g.mu.Unlock()
}

// currentApprover 返回当前审批器（并发安全）。
func (g *Gate) currentApprover() Approver {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.approver
}

// Mode 返回当前运行模式（并发安全）。
func (g *Gate) Mode() Mode {
	if g == nil {
		return ModeDefault
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.mode
}

// SetMode 更新运行模式（/mode 切换时调用，并发安全）。
// 切换预设模式时清除独立的 approvalLevel 覆盖，恢复预设展开语义，
// 并同步 Guard.ReadOnly 状态。
func (g *Gate) SetMode(m Mode) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.mode = m
	g.approvalLevel = ""
	g.mu.Unlock()
	if g.Guard != nil {
		g.Guard.SetReadOnly(m == ModePlan)
	}
}

// SetModePreservingApproval 更新运行模式但不清除显式保存的批准策略，
// 保证 Plan ↔ Build ↔ Loop 切换不会静默提权或覆盖用户偏好。
// 处于 ModePlan 时 Guard.ReadOnly 强制为 true，退出后按保存的批准策略恢复。
func (g *Gate) SetModePreservingApproval(m Mode) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.mode = m
	ro := m == ModePlan || g.approvalLevel == LevelReadOnly
	g.mu.Unlock()
	if g.Guard != nil {
		g.Guard.SetReadOnly(ro)
	}
}

// SavedApprovalLevel 返回底层保存的批准档位（不受 Plan 临时强制只读影响）。
func (g *Gate) SavedApprovalLevel() ApprovalLevel {
	if g == nil {
		return LevelAsk
	}
	g.mu.RLock()
	lvl := g.approvalLevel
	m := g.mode
	g.mu.RUnlock()
	if lvl != "" {
		return lvl
	}
	switch m {
	case ModeYolo, ModeGoal, ModeLoop:
		return LevelAuto
	default:
		return LevelAsk
	}
}

// SetApprovalLevel 显式覆盖批准档位（read-only / ask / auto），用于高级正交组合（阶段四）。
// 同步维护 Guard.ReadOnly 状态；若当前为 ModePlan 则始终保持 ReadOnly=true（退出 Plan 后才按保存值恢复）。
// 不改变 Boundary 与硬拒绝/必须批准底线。
func (g *Gate) SetApprovalLevel(level ApprovalLevel) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.approvalLevel = level
	ro := g.mode == ModePlan || level == LevelReadOnly
	g.mu.Unlock()
	if g.Guard != nil {
		g.Guard.SetReadOnly(ro)
	}
}

// ApprovalLevel 返回当前生效的批准档位。
// ModePlan 优先级最高：即使保存了 Auto/Ask，有效档位也强制为 LevelReadOnly。
func (g *Gate) ApprovalLevel() ApprovalLevel {
	if g == nil {
		return LevelAsk
	}
	g.mu.RLock()
	lvl := g.approvalLevel
	m := g.mode
	g.mu.RUnlock()
	if m == ModePlan {
		return LevelReadOnly
	}
	if lvl != "" {
		return lvl
	}
	switch m {
	case ModeYolo, ModeGoal, ModeLoop:
		return LevelAuto
	default:
		return LevelAsk
	}
}

func (g *Gate) isReadOnly() bool {
	return g.ApprovalLevel() == LevelReadOnly
}

// CheckWrite 判定一次写入。返回 nil 表示允许；非 nil 表示拒绝原因。
func (g *Gate) CheckWrite(ctx context.Context, tool, path, preview string) error {
	if g.isReadOnly() {
		return fmt.Errorf("当前处于只读权限档位（plan / read-only），不能修改文件；如需写入，请切换权限或模式")
	}
	d := g.Guard.Write(path)
	switch d {
	case Deny:
		return fmt.Errorf("权限拒绝：%s 不可写入（越界或系统保护目录）", path)
	case Allow:
		// 工作区内写入：
		//   - 已通过"本目录允许"显式授权：直接放行；
		//   - Auto 档位：自动通过；
		//   - Ask 档位：询问用户（可选择"本目录允许"）。
		if g.Guard.IsGranted(path) {
			return nil
		}
		return g.askTier(ctx, TierAutoApprovable, tool, path, "工作区内写入文件", preview, "low")
	case Ask:
		// 工作区外写入（Global 边界）：扩大范围不等于自动批准，
		// Ask 与 Auto 档位下都必须经人工确认（TierMustApprove）。
		return g.askTier(ctx, TierMustApprove, tool, path, "工作区外写入（Global 边界仍需人工确认）", preview, "high")
	}
	return nil
}

// CheckCommand 判定一条命令。
func (g *Gate) CheckCommand(ctx context.Context, cmd string) error {
	if g.isReadOnly() {
		// 只读档位放行白名单只读命令：聚合查询（统计行数/大小/匹配数）用一条 shell
		// 命令远快于逐个 Read，而理解类任务恰恰需要它（docs/14 §1.1③）。
		if !IsReadOnlyCommand(cmd) {
			return fmt.Errorf("当前处于只读权限档位（plan / read-only），不执行会改变状态的命令；如需执行，请切换权限或模式")
		}
		// 只读命令仍要过硬 Deny 检查与边界检查
		if dec := AnalyzeCommand(cmd); dec.Decision == Deny {
			return fmt.Errorf("权限拒绝：%s（危险命令）", dec.Reason)
		}
		for _, p := range ExtractPaths(cmd) {
			if d := g.Guard.Read(p); d == Deny {
				return fmt.Errorf("权限拒绝：命令参数 %q 在工作区外（当前边界为 workspace）", p)
			}
		}
		return nil
	}
	dec := AnalyzeCommand(cmd)
	switch dec.Decision {
	case Deny:
		return fmt.Errorf("权限拒绝：%s（危险命令）", dec.Reason)
	}

	// 路径边界检查：命令里的路径同样受边界约束
	// （真实漏洞：Bash 曾可 `Get-Content ../x` 绕过 workspace 边界）
	//
	// 里程碑 111：**写类命令必须用 Guard.Write 而不是 Guard.Read**。
	// 原来的实现对所有命令一律用 Read 判定，于是：
	//   - workspace 边界下：`Remove-Item C:\Windows\win.ini` 的路径被 Read 拒 → 侥幸拦住
	//   - **global 边界下：Read 返回 Allow（全盘可读）→ 写系统目录的命令被放行**
	// 这与"系统保护目录写永久禁止"的承诺直接矛盾。
	// 里程碑 113：这里**不能只处理 Deny**。
	//
	// Guard.Write 在工作区外返回 `Ask`（"越界写需要授权"），
	// 而旧代码写的是 `if d == Deny { ... }`——Ask 被直接跳过，
	// 于是 yolo/global 下 `New-Item C:\Program Files\evil.txt` 会一路放行。
	//
	// docs/05 §3.5 说得很清楚：越界写属于路径守卫，**即使 yolo 也要 Ask**。
	readOnly := IsReadOnlyCommand(cmd)
	mustApproved := false

	// 环境变量路径的保守处理（防 %TEMP% 等绕过 workspace 边界）。
	//
	// `javac -d "%TEMP%\build"`：%TEMP% 实际展开到工作区外的系统临时目录，
	// 但 ExtractPaths 只看到字面 `%TEMP%\build`，会误判为工作区内。
	// 含环境变量的路径**真实落点无法静态确定**，因此：
	//   - workspace 边界：无法证明在工作区内 → 询问（Ask）
	//   - global 边界：无法证明不是系统保护目录 → 询问（Ask，yolo 也不豁免）
	// 这是安全兜底，宁可多问一次，也不让变量把写入偷渡到系统/临时目录。
	if !readOnly {
		if envPaths := EnvVarPaths(cmd); len(envPaths) > 0 {
			// 同一条命令命中多个变量路径时合并为一次确认，避免连环弹窗。
			// 含环境变量的写路径落点无法静态确认，属于 TierMustApprove，
			// 任何模式（含 yolo/goal/loop）与自动审批器均不得静默越过。
			target := strings.Join(envPaths, ", ")
			if err := g.askTier(ctx, TierMustApprove, "Bash", target,
				"命令含环境变量路径，真实落点无法静态确认，请在确认前核实", cmd, "high"); err != nil {
				return err
			}
			mustApproved = true
		}
	}

	for _, p := range ExtractPaths(cmd) {
		var d Decision
		if readOnly {
			d = g.Guard.Read(p)
		} else {
			d = g.Guard.Write(p)
		}
		switch d {
		case Deny:
			if readOnly {
				return fmt.Errorf("权限拒绝：命令参数 %q 在工作区外（当前边界为 workspace）", p)
			}
			return fmt.Errorf("权限拒绝：命令会写入 %q（工作区外或系统保护目录）", p)
		case Ask:
			if readOnly {
				// 只读命令的路径不该出现 Ask；出现就按需要确认处理
				if err := g.askTier(ctx, TierMustApprove, "Bash", p, "路径需要授权", cmd, "medium"); err != nil {
					return err
				}
				continue
			}
			// 写越界（Global 边界下 Guard.Write 返回 Ask）：
			// Global 只扩大可申请范围，不等于自动批准，Ask 与 Auto 都必须人工确认。
			if err := g.askTier(ctx, TierMustApprove, "Bash", p, "写入工作区外路径（Global 边界仍需人工确认）", cmd, "high"); err != nil {
				return err
			}
			mustApproved = true
		}
	}

	switch dec.Decision {
	case Ask:
		// 1) confirmPatterns 命中（破坏性/不可逆/远程/动态执行等）→ TierMustApprove，
		//    Ask 与 Auto 下都必须人工批准，绝不静默放行。
		if dec.Reason != confirmReasonDefault {
			return g.askTier(ctx, TierMustApprove, "Bash", cmd, dec.Reason, cmd, "high")
		}
		// 2) 授权范围内的只读命令：Ask 与 Auto 下均直接通过。
		if readOnly {
			return nil
		}
		// 3) 副作用无法静态确定的嵌套 shell / 命令替换（非只读）：TierMustApprove。
		if !mustApproved {
			if uncertain, why := HasUncertainSideEffect(cmd); uncertain {
				return g.askTier(ctx, TierMustApprove, "Bash", cmd, why, cmd, "high")
			}
		}
		// 若本条命令已通过 TierMustApprove 确认（如环境变量路径或工作区外写入），避免重复弹窗。
		if mustApproved {
			return nil
		}
		// 4) 工作区内普通非只读命令：TierAutoApprovable（Ask 询问，Auto 自动通过）。
		return g.askTier(ctx, TierAutoApprovable, "Bash", cmd, "工作区内非只读命令", cmd, "medium")
	}
	return nil
}

// confirmReasonDefault 是 AnalyzeCommand 在没有命中任何 confirmPatterns 时
// 给出的兜底原因。只有这种情况才属于"普通写命令、按规格可放行"。
const confirmReasonDefault = "命令执行需确认"

// isAutoMode 报告当前是否处于自动放行档（仅对 TierAutoApprovable 生效，
// 永不跳过 TierHardDeny 或 TierMustApprove）。
func (g *Gate) isAutoMode() bool {
	lvl := g.ApprovalLevel()
	return lvl == LevelAuto || lvl == LevelFull
}

// isFullMode 报告当前是否处于完全自动档（放行当前 Boundary 内的 TierMustApprove，
// 但永不跳过 TierHardDeny、系统保护目录与 Workspace 越界写；Plan 模式下恒为 false）。
func (g *Gate) isFullMode() bool {
	return g.ApprovalLevel() == LevelFull
}

// askTier 按三类权限决策统一执行审批逻辑（R-01）：
//   - TierHardDeny：直接拒绝，不弹窗（任何档位含 Full 都不可绕过）
//   - TierAutoApprovable：auto / full 档位静默放行，ask 档位询问审批器
//   - TierMustApprove：仅 full 档位静默放行，ask / auto 均须经人工审批器明确允许
func (g *Gate) askTier(ctx context.Context, tier ApprovalTier, tool, target, reason, preview, risk string) error {
	switch tier {
	case TierHardDeny:
		return fmt.Errorf("权限拒绝：%s（%s）", target, reason)
	case TierAutoApprovable:
		if g.isAutoMode() {
			return nil
		}
		return g.askRequest(ctx, ApprovalRequest{
			Tool: tool, Target: target, Reason: reason, Preview: preview, Risk: risk,
			MustApprove: false,
		})
	default: // TierMustApprove
		if g.isFullMode() {
			return nil
		}
		return g.askRequest(ctx, ApprovalRequest{
			Tool: tool, Target: target, Reason: reason, Preview: preview, Risk: risk,
			MustApprove: true,
		})
	}
}

func (g *Gate) askRequest(ctx context.Context, req ApprovalRequest) error {
	ap := g.currentApprover()
	if ap == nil {
		// 无 UI（单次任务/测试）：默认拒绝，避免静默执行
		return fmt.Errorf("需要确认但无交互界面：%s %s", req.Tool, req.Target)
	}
	ch := ap.Approve(ctx, req)
	switch ch {
	case ChoiceYes:
		return nil
	case ChoiceAlwaysDir:
		if !req.MustApprove && req.Tool != "Bash" {
			g.Guard.GrantDir(dirOf(req.Target))
		}
		return nil
	case ChoiceStop:
		return fmt.Errorf("%w：%s", ErrUserStop, req.Target)
	default:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w：%s %s", ErrUserRefused, req.Tool, req.Target)
	}
}

func dirOf(p string) string {
	d := p
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			d = p[:i]
			break
		}
	}
	if d == "" {
		d = "."
	}
	return d
}

// ErrUserStop 表示用户在确认框里选择了"拒绝并停止"（docs/05 §5.2 / docs/02 T7）。
var ErrUserStop = errors.New("用户拒绝并停止")

// ErrUserRefused 表示用户在确认框里选择了"拒绝"（不停止整个任务，仅拒绝本次调用）。
var ErrUserRefused = errors.New("用户拒绝")

// CheckForeignTool 对"非内置工具"（目前指 MCP 工具）做权限判定。
//
// 依据 docs/09 §7 与 R-01：MCP 工具由外部进程决定真实副作用，无法静态预判：
//   - plan（只读）模式：直接硬拒绝，不弹窗；
//   - 其余任何模式（含 default / yolo / goal / loop）：属于 TierMustApprove，
//     必须经过人工确认，绝不因 auto/yolo 档位而静默跳过。
func (g *Gate) CheckForeignTool(ctx context.Context, tool, target, preview string) error {
	if g.isReadOnly() {
		return fmt.Errorf("当前处于只读权限档位（plan / read-only），不执行副作用未知的外部工具：%s", tool)
	}
	return g.askTier(ctx, TierMustApprove, tool, target,
		"外部工具（MCP）：行为由外部进程决定，无法预先判断副作用", preview, "high")
}
