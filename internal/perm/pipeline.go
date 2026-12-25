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

// ApprovalRequest 是一次确认请求。
type ApprovalRequest struct {
	Tool    string
	Target  string // 路径或命令
	Reason  string
	Preview string
	Risk    string // low | medium | high
}

// Mode 是运行模式（docs/14 §1）。
type Mode string

const (
	ModePlan    Mode = "plan"
	ModeDefault Mode = "default"
	ModeYolo    Mode = "yolo"
	ModeGoal    Mode = "goal"
	ModeLoop    Mode = "loop"
)

// Gate 把守卫、模式、审批统一成一次判定。
//
// 里程碑 206：mode 必须**在运行时可变**——之前它是启动时按 cfg.Mode 定死的字段，
// /mode 切换只重建了 core.Session（工具集过滤用的是新模式），却没动这里，
// 于是 plan 模式下写命令仍走 default 的询问逻辑（用户实测：plan 里弹权限框），
// 反向切换则会一直按 plan 拒绝写。字段改为私有 + 带锁读写：判定发生在工具
// goroutine，切换发生在 REPL goroutine。
type Gate struct {
	Guard *Guard

	mu       sync.RWMutex
	mode     Mode
	approver Approver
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
func (g *Gate) SetMode(m Mode) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.mode = m
	g.mu.Unlock()
}

// CheckWrite 判定一次写入。返回 nil 表示允许；非 nil 表示拒绝原因。
func (g *Gate) CheckWrite(ctx context.Context, tool, path, preview string) error {
	if g.Mode() == ModePlan {
		return fmt.Errorf("当前处于 plan 模式（只读），不能修改文件；如需写入，请让用户先切到 default（/mode default）")
	}
	d := g.Guard.Write(path)
	switch d {
	case Deny:
		return fmt.Errorf("权限拒绝：%s 不可写入（越界或系统保护目录）", path)
	case Allow:
		// 工作区内（或已授权目录）：按边界语义直接放行，不再逐次询问。
		// 权限语义（用户规格）：
		//   - workspace：当前目录内的增删改查全部允许
		//   - global：所有非系统保护目录全部允许
		// 系统保护目录已在上面的 Deny 分支永久拦截（连 global 也不放行）。
		return nil
	case Ask:
		// 走到这里是"工作区外写入"。按边界语义：
		//   - global：所有目录都允许（系统保护目录已在 Write 里 Deny），直接放行
		//   - workspace：越界写入拒绝（Write 正常情况下已返回 Deny，这里是兜底）
		if g.Guard.PolicyBoundary() == BoundaryGlobal {
			return nil
		}
		return g.ask(ctx, tool, path, "工作区外写入", preview, "high")
	}
	return nil
}

// CheckCommand 判定一条命令。
func (g *Gate) CheckCommand(ctx context.Context, cmd string) error {
	if g.Mode() == ModePlan {
		// plan 模式放行只读命令：聚合查询（统计行数/大小/匹配数）用一条 shell
		// 命令远快于逐个 Read，而理解类任务恰恰需要它（docs/14 §1.1③）。
		if !IsReadOnlyCommand(cmd) {
			return fmt.Errorf("当前处于 plan 模式（只读），不执行会改变状态的命令；如需执行，请让用户先切到 default（/mode default）")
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
			target := strings.Join(envPaths, ", ")
			if err := g.ask(ctx, "Bash", target,
				"命令含环境变量路径，真实落点无法静态确认，请在确认前核实", cmd, "medium"); err != nil {
				return err
			}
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
				if err := g.ask(ctx, "Bash", p, "路径需要授权", cmd, "medium"); err != nil {
					return err
				}
				continue
			}
			// 写越界（Ask）：按边界语义处理。
			//   - global：所有非系统保护目录都允许 → 直接放行
			//     （系统保护目录已在 Write 里 Deny，前面的 Deny 分支会拦住）
			//   - workspace：越界写入需逐次授权（Write 通常已 Deny，这里是兜底）
			if g.Guard.PolicyBoundary() == BoundaryGlobal {
				continue
			}
			if err := g.ask(ctx, "Bash", p, "写入工作区外路径", cmd, "high"); err != nil {
				return err
			}
		}
	}

	switch dec.Decision {
	case Ask:
		// 新规格：路径边界已在上面逐条把关（系统保护 Deny、workspace 越界拒、
		// global 越界放行）。
		//
		// 这里再区分 Ask 的两种来源：
		//   1) confirmPatterns 命中（git reset --hard / git push / npm publish 等
		//      破坏性或不可逆操作）→ 保留询问，这是安全底线，不受"增删改查放行"影响。
		//   2) 兜底"命令执行需确认"（普通写命令，如 echo>/Set-Content/go build）→
		//      按用户规格（当前目录/所有目录内增删改查全允许）直接放行，不再逐次询问。
		if dec.Reason == confirmReasonDefault {
			return nil
		}
		return g.ask(ctx, "Bash", cmd, dec.Reason, cmd, "medium")
	}
	return nil
}

// confirmReasonDefault 是 AnalyzeCommand 在没有命中任何 confirmPatterns 时
// 给出的兜底原因。只有这种情况才属于"普通写命令、按规格可放行"。
const confirmReasonDefault = "命令执行需确认"

func (g *Gate) ask(ctx context.Context, tool, target, reason, preview, risk string) error {
	ap := g.currentApprover()
	if ap == nil {
		// 无 UI（单次任务/测试）：默认拒绝，避免静默写入
		return fmt.Errorf("需要确认但无交互界面：%s %s", tool, target)
	}
	ch := ap.Approve(ctx, ApprovalRequest{
		Tool: tool, Target: target, Reason: reason, Preview: preview, Risk: risk,
	})
	switch ch {
	case ChoiceYes:
		return nil
	case ChoiceAlwaysDir:
		g.Guard.GrantDir(dirOf(target))
		return nil
	case ChoiceStop:
		return fmt.Errorf("%w：%s", ErrUserStop, target)
	default:
		return fmt.Errorf("用户拒绝：%s %s", tool, target)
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

// CheckForeignTool 对"非内置工具"（目前指 MCP 工具）做权限判定。
//
// 依据 docs/09 §7：MCP 工具**一律需要确认**，不享受内置工具的宽松策略。
// 理由：内置工具的行为是已知的；MCP 工具能做什么由外部进程决定，
// 我们只能看到它声明的 schema，看不到真实副作用。
//
// 缺陷来源（里程碑 83）：hook.Before 只处理 Bash/Edit/Write/Read 四个名字，
// 其余一律 return nil —— **所有 MCP 工具完全跳过了权限检查**，
// default 模式下也能无确认执行任意外部工具。
//
// yolo / goal / loop 模式仍跳过确认（用户明确选择了"别问我"），与内置工具一致。
func (g *Gate) CheckForeignTool(ctx context.Context, tool, target, preview string) error {
	if m := g.Mode(); m == ModeYolo || m == ModeGoal || m == ModeLoop {
		return nil
	}
	return g.ask(ctx, tool, target,
		"外部工具（MCP）：行为由外部进程决定，无法预先判断副作用", preview, "medium")
}
