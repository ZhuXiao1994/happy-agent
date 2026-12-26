// Package tui 实现终端交互层（docs/07）。
package tui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/i18n"
	"happy-agent/internal/logx"
	"happy-agent/internal/notify"
	"happy-agent/internal/tui/style"
)

// Session 是 REPL 依赖的会话能力。
type Session interface {
	Run(ctx context.Context, text string) core.TurnResult
	SetMode(mode string)
	Mode() string
	// SetThinking 设置思考深度（""/"off"/"low"/"medium"/"high"），下一轮生效。
	SetThinking(level string)
	// Thinking 返回当前思考深度。
	Thinking() string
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
	// NewSession 清空当前对话、就地开新会话（/new）。
	NewSession() error
	// ClearSession 原地清空当前会话的对话内容（/clear，里程碑 221）：
	// 清内存历史、清当前会话文件里已落盘的内容、重置会话统计；
	// 会话 id/文件不变，工作区与模式/权限/模型等设置不变。
	// 与 /new 的区别：/new 另开新会话文件，旧对话仍可在历史里找到。
	ClearSession() error
	// DeleteSessions 按 id 前缀删除历史会话，返回实际删除的 id 列表。
	DeleteSessions(prefixes []string) ([]string, error)
	// Resume 按 id 前缀恢复会话
	Resume(prefix string) error
	// RecentSessions 返回跨全部工作区、最近有内容更新的会话（/last，最多 limit 条）。
	RecentSessions(limit int) ([]RecentSessionInfo, error)
	// SwitchSession 切到指定工作区里的指定会话（/last 选中之后）。
	//
	// 与 SwitchWorkspace 的区别：不清空对话、不新开文件——按需重建工作区、
	// 以追加方式打开那个会话文件、载入历史，之后接着聊在同一条记录里。
	SwitchSession(workspace, id string) error
	// ContextTokens 返回当前会话历史的大致 token 数（底栏"上下文"用）。
	ContextTokens() int
	// RecentDialog 返回当前会话最近 limit 条"有文本"的对话，供 /last 切回后回放。
	RecentDialog(limit int) []ConversationLine
	// SessionID 返回当前会话 id（/export 头部展示用）。
	SessionID() string
	// ExportRecords 返回当前会话的完整记录（/export 用）。
	//
	// 实现应优先取会话存储里的 JSONL 记录——它包含上下文压缩之前的完整对话；
	// 没有记录（禁用落盘/写入失败）时回退内存历史。
	ExportRecords() ([]ExportRecord, error)
	// SetGoalObjective 设定 goal 判据（docs/14 §4.2）
	SetGoalObjective(obj string)
	// Lang 返回当前界面语言（zh/en）。
	Lang() string
	// SetLang 设置界面语言并持久化，返回生效后的语言。
	SetLang(l string) string
	// PojiaStats 返回破甲注入计数（docs/00 验收项：破甲生效且可度量）
	PojiaStats() PojiaStatsInfo
	// ModelStatus 返回当前 provider / 模型，以及可切换的 provider 列表。
	ModelStatus() ModelStatusInfo
	// SwitchModel 切换到指定名字的已配置 provider，返回错误（名字未知 / 无 key 等）。
	SwitchModel(providerName string) error
	// SetModel 切换**当前供应商**使用的模型（不换供应商），重建底层会话。
	SetModel(model string) error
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
	// FetchModelCaps 拉取模型列表及每个模型的上下文容量（设置时自动填 context_window）。
	FetchModelCaps(baseURL, apiKey string) ([]ModelCaps, error)
	// Compact 手动压缩当前上下文（/compact）。返回压缩前后 token 估算量，
	// 以及是否真的压缩了、是否走了模型摘要。
	Compact(ctx context.Context) (before, after int, changed, summarized bool)
	// SessionStats 返回会话统计（轮/步/模型用时/工具用时/TTFT），供底栏展示。
	SessionStats() SessionStatsInfo
	// UploadAttachments 上传外部文件当输入（/upload，T8）。
	//
	// 对每个路径：校验→判类型→落盘到本会话附件目录→文本类读成文本注入历史。
	// 文本类会作为一条 user 消息（含文件内容）追加进对话，下一轮模型可见；
	// 图片/PDF/docx 等暂不支持的类型，返回明确分类让 REPL 提示"尚不支持"，不报错也不注入。
	//
	// 返回每个文件的结果（成功/不支持/失败+原因），REPL 据此逐条展示。
	// 绝不因单个文件失败而中止其余文件；也绝不因读取工作区外文件而被 Guard 拦截——
	// 上传本身就是"读工作区外文件"，这是它区别于 Read 工具的地方（见 docs/design/18）。
	UploadAttachments(paths []string) []UploadResult
	// WorkspaceInfo 返回当前工作区信息（/workspace、/cd、底栏显示用，T5）。
	WorkspaceInfo() WorkspaceInfo
	// WorkspaceChildren 列出当前工作区的一级子目录（/workspace 菜单用，T5）。
	// 已按规则过滤隐藏目录 / .git / .happy；返回的 Path 是全绝对路径，
	// Name 是目录名（展示用）。没有子目录时返回空切片而非错误。
	WorkspaceChildren() ([]WorkspaceEntry, error)
	// RecentWorkspaces 列出"最近用过的项目"（/workspace 无参菜单，里程碑 216）。
	//
	// 与会话无关：它只回答"我在哪些目录里干过活"，按最后活动倒序、按路径去重，
	// 工作区目录已不存在的自动跳过。要恢复某次**对话**请用 /last。
	RecentWorkspaces(limit int) ([]WorkspaceEntry, error)
	// SwitchWorkspace 在运行时切换工作区（/cd、/workspace 共用，T5）。
	//
	// path 支持相对当前工作区与绝对路径；实现方负责校验存在且是目录、规范化成
	// 绝对路径，并按新工作区**重建权限守卫 / 配置 / 会话存储 / repo map / 快照与
	// undo 索引**，同时**清空当前对话、另开新会话文件**（决策 3：上下文不跟随）。
	// 返回错误表示切换失败（此时保持原工作区不变）。
	SwitchWorkspace(path string) error
	// MCPStatuses 返回全部 MCP server 的状态（/mcp 列表，T4）。
	MCPStatuses() []MCPStatus
	// MCPTools 返回已注册的 MCP 工具清单；server 非空时只返回该 server 的（/mcp tools）。
	MCPTools(server string) []MCPToolInfo
	// MCPSetEnabled 运行时连接/断开一个 MCP server，并重建会话使工具立即生效
	// （/mcp on|off <name>，T4）。返回错误表示失败（server 不存在/连接失败等）。
	MCPSetEnabled(server string, enabled bool) error
}

// WorkspaceInfo 描述当前工作区（T5）。
type WorkspaceInfo struct {
	Root string // 工作区绝对路径
	Name string // 末级目录名（展示用，如 "happy-agent"）
}

// WorkspaceEntry 是 /workspace 菜单里的一项。
type WorkspaceEntry struct {
	Name string // 目录名（展示用）
	Path string // 绝对路径（切换用）
	// Updated 是该工作区最后一次活动（"12-16 11:46"）；列子目录兜底时为空（里程碑 216）。
	Updated string
	// Sessions 是该工作区下的会话条数；列子目录兜底时为 0（里程碑 216）。
	Sessions int
}

// MCPStatus 是一个 MCP server 的状态快照（/mcp 列表用，T4）。
type MCPStatus struct {
	Name       string // server 名
	Configured bool   // 是否在配置里（恒 true，留作扩展）
	Connected  bool   // 当前是否已连接
	ToolCount  int    // 已注册的工具数（未连接为 0）
	Error      string // 最近一次连接失败原因（成功为空）
}

// MCPToolInfo 是一个已注册的 MCP 工具（/mcp tools 展示用，T4）。
type MCPToolInfo struct {
	Server      string
	Name        string
	Description string
	// Tokens 是该工具 description + schema 的估算 token（T3，预算剪枝依据）。
	Tokens int
	// Brief 表示该工具因超出描述总量预算被降级为"首句"省略显示（T3）。
	Brief bool
}

// UploadResult 是单个文件的上传结果。
type UploadResult struct {
	Path     string // 原始路径（展示用）
	Name     string // 文件名
	Kind     string // 类型分类：text/image/pdf/office/unsupported（tui 层用字符串，避免依赖 attachments 包）
	Size     int64  // 文件字节数
	Stored   string // 落盘路径（成功落盘时非空）
	Injected bool   // 是否已作为文本注入对话
	Err      string // 失败原因（成功时为空）；unsupported 类型也通过此字段给出说明
}

// SessionStatsInfo 是会话级累计统计（对应 DSH「会话统计」面板）。
type SessionStatsInfo struct {
	Turns    int
	Steps    int
	ModelDur time.Duration
	ToolDur  time.Duration
	TTFT     time.Duration
	TTFTSeen bool
}

// ModelCaps 是单个模型的容量（tui 层类型，由 liveSession 从 openai 层转来）。
type ModelCaps struct {
	ID           string
	ContextLimit int
	OutputLimit  int
}

// ProviderEntry 是一个 provider 的概要，用于 /provider 展示与增删。
type ProviderEntry struct {
	Name               string
	Model              string
	BaseURL            string
	KeyEnv             string
	APIKey             string   // 仅新增时从交互输入携带；列表展示时为空
	HasKey             bool     // 是否已配置 key（明文或环境变量可解析到）
	Current            bool     // 是否为当前使用的 provider
	Disabled           bool     // 是否已禁用
	ContextSize        int      // 上下文窗口（>0 时写入 config；由 /models 探针自动获取）
	PriceInPerM        float64  // 每百万输入 token 单价（美元，0 表示未配）
	PriceOutPerM       float64  // 每百万输出 token 单价（美元，0 表示未配）
	PriceCacheReadPerM float64  // 每百万缓存读取 token 单价（美元，0 表示未配）
	PricesExplicit     bool     // 为 true 时允许编辑接口将费率清零（Web 表单用）
	Models             []string // 已缓存的可用模型列表（设置/刷新时写入，切换时零延迟读取）
}

// modelCacheSession 是 Session 的可选扩展接口：支持读取按供应商缓存的模型列表，
// 使 TUI `/model` 优先直接读缓存而非每次都阻塞请求网关。
type modelCacheSession interface {
	CachedModels(provider string) ([]string, bool)
}

// notifySession 是 Session 的可选扩展接口：支持在 REPL 中通过 /notify 查询、修改与测试消息通知。
type notifySession interface {
	NotifySettings() notify.Settings
	SetNotifySettings(s notify.Settings) error
	TestNotify(ctx context.Context) (string, error)
}

// TrashSessionInfo 是回收站里一条被软删除会话的展示信息。
type TrashSessionInfo struct {
	ID            string
	Title         string
	Turns         int
	Model         string
	DeletedAt     string
	ExpiresAt     string
	RemainingDays int
}

// trashSession 是 Session 的可选扩展接口：支持 /trash 查看、恢复与彻底清理 30 天回收站。
type trashSession interface {
	TrashSessions() []TrashSessionInfo
	RestoreTrash(prefixes []string) ([]string, error)
	PurgeTrash(prefixes []string) ([]string, error)
	EmptyTrash() (int, error)
}

// taskResumer 是 Session 的可选扩展接口：显式恢复未完成任务检查点（严格区分于 /resume 恢复对话历史，V113-I01）。
type taskResumer interface {
	CheckpointSummary(prefix string) (string, error)
	ResumeTask(ctx context.Context, prefix string, allowDrift, confirmPartial bool) (core.TurnResult, error)
}

// ModelStatusInfo 是 /model 命令的展示数据。
type ModelStatusInfo struct {
	Current     string   // 当前 provider 名
	Model       string   // 当前模型
	BaseURL     string   // 当前网关地址
	APIKey      string   // 当前供应商的 key（/model 拉模型列表用；可能由 env 解析而来）
	Choices     []string // 可切换的 provider 名（含当前，/provider 用）
	Switchable  bool     // false 表示无法切换（单 provider 场景/未接线）
	ContextSize int      // 上下文窗口大小（0 表示未配置，底栏占比显示为 n/a）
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

// RecentSessionInfo 是 /last 列表的一项（跨工作区，里程碑 215）。
type RecentSessionInfo struct {
	ID        string
	Title     string
	Workspace string // 该会话所属工作区绝对路径
	Updated   string // 展示用 MM-DD HH:MM
	Turns     int
}

// ConversationLine 是 /last 切回会话后回放的一行对话（里程碑 217）。
type ConversationLine struct {
	Role string // "user" / "assistant"
	Text string
}

// REPL 是交互式终端。
type REPL struct {
	Sess   Session
	Banner string
	Model  string

	// BannerFn 可选：重画欢迎页时用它取**当前**信息（工作区/分支/模型可能已经变了）。
	//
	// 里程碑 219：/new、/last 之后要"清对话但保留欢迎页"。启动时那份 Banner 是
	// 死字符串，切过工作区就过期了，所以这里允许运行时重新生成；为 nil 时退回 Banner。
	BannerFn func() string

	// awaitGoalCriteria：/mode goal 后等待用户给出判据
	awaitGoalCriteria bool

	// interactive 为 true 且 stdin 是真终端时，启用逐键读行 + 实时候选。
	// 测试构造的 REPL 默认 false，走整行读取（可用管道喂输入）。
	interactive bool

	// menuFn 可替换"↑↓ 菜单"的实现，供测试注入（逐键菜单无法在测试环境跑）。
	// 为 nil 时用平台默认 selectMenu。
	//
	// 约定：返回 (-1, false) 表示"用户取消（Esc）"；返回 (0, false) 表示
	// "菜单不可用，请退回数字选择"。两者后果不同，见菜单取消的处理（里程碑 219）。
	menuFn func(title string, options []string, def int) (int, bool)

	// menuCancelled 记录"上一条菜单是不是被用户主动取消"。
	//
	// 里程碑 219 修 bug：菜单 Esc 取消后，调用方原本会继续打"输入编号"并 readAnswer，
	// 把用户紧接着敲的 `/quit` 当成编号读走 —— 表现为"要按两次 /quit 才退出"。
	// 现在取消后，本次命令里紧随其后的 readAnswer 直接返回"已取消"，不再消费输入。
	menuCancelled bool

	// quietMenu 为 true 时，selectMenu 选中后不回显选项文本。
	// /last 用它：它自己会打"工作区已切换 …"的完整结果，再回显一遍选项是重复噪声。
	quietMenu bool

	// loadingStop 非 nil 时表示当前有一轮正在等模型首个事件，
	// 事件 sink 收到第一个可见事件就调用它把 loading 行擦掉。
	loadingStop func()

	// bar 是底部固定状态栏的数据；turnStart 记录本轮开始时间用于算 tok/s。
	bar       statusData
	turnStart time.Time

	// termHeight 是终端可见行数；>1 且交互时启用滚动区，把最底行锁给状态栏。
	// 0 表示不可用（非 Windows / 拿不到高度），drawBar 回退不锁行。
	termHeight int
	// termWidth 是终端可见列数，用于截断超宽底栏避免折行重叠。0 表示未知（不截断）。
	termWidth int

	// scr 是备用屏全屏渲染引擎（里程碑 199）。interactive 时用它整屏重绘；
	// 非交互（测试/管道）为 nil，走旧的直写 out 路径。
	scr *screen

	out *bufio.Writer
	in  *bufio.Reader

	// consoleApproverImpl 是非备用屏下的直写审批器（惰性创建，见 approval.go）。
	consoleApproverImpl *ConsoleApprover
	// lastFinishedReason 记录最近一次 EvTurnFinished 已打印的停止原因，
	// 避免复合模式（loop/goal）在后置阶段中止时漏打或重复打印停止原因。
	lastFinishedReason string
}

// menu 调用可注入的菜单实现；未注入则用平台 selectMenu。
func (r *REPL) menu(title string, options []string, def int) (int, bool) {
	if r.menuFn != nil {
		idx, ok := r.menuFn(title, options, def)
		// 测试注入的约定：(-1, false) = 用户取消，(0, false) = 菜单不可用。
		r.menuCancelled = !ok && idx < 0
		return idx, ok
	}
	idx, ok, canceled := r.selectMenu(title, options, def)
	r.menuCancelled = canceled
	return idx, ok
}

// menuQuiet 同 menu，但**不在输出区回显选中项**（里程碑 217）。
//
// /last 的流程是"选中 → 打一行更完整的切换结果 → 回放该会话最近的对话"，
// 若菜单还按老规矩把选项原文再回显一遍，屏幕上会先冒出 `1) C:\...` 这一坨
// （长路径还会折行错位），既重复又把真正的结果挤到后面（用户实测反馈）。
func (r *REPL) menuQuiet(title string, options []string, def int) (int, bool) {
	if r.menuFn != nil {
		idx, ok := r.menuFn(title, options, def)
		r.menuCancelled = !ok && idx < 0
		return idx, ok
	}
	r.quietMenu = true
	defer func() { r.quietMenu = false }()
	idx, ok, canceled := r.selectMenu(title, options, def)
	r.menuCancelled = canceled
	return idx, ok
}

// bannerText 返回当前应显示的欢迎页文本：优先 BannerFn 的"刷新版",
// 未注入时退回启动时那份 Banner。
//
// strings.TrimSpace 判空是为了：BannerFn 返回空（例如信息取不到）时
// 不要用空横幅把启动那份也顶掉。
func (r *REPL) bannerText() string {
	if r.BannerFn != nil {
		if s := r.BannerFn(); strings.TrimSpace(s) != "" {
			return s
		}
	}
	return r.Banner
}

// resetScreen 清空**对话区**（保留欢迎页），让 /new、/last 之后屏幕上只剩"新的开始"。
//
// 里程碑 218 第一版把欢迎页也一起清了，用户当场纠正：
// **"清屏是清理对话，不是什么都清理掉"**——顶部那张卡（工作区/分支/模型）
// 是身份信息，每次都要看得见；该清的是上一段对话。
func (r *REPL) resetScreen() {
	banner := r.bannerText()
	if r.scr != nil {
		r.scr.clearOutput()
		if banner != "" {
			r.scr.write(strings.TrimRight(banner, "\n") + "\n")
		}
		r.scr.Render()
		return
	}
	if r.interactive {
		// 非备用屏（老式主屏）没法只清一部分：清整屏并把光标回左上角，再补回欢迎页。
		// 管道/测试场景（interactive=false）不动，免得往输出里灌控制字符。
		fmt.Fprint(r.out, "\x1b[2J\x1b[H")
		if banner != "" {
			fmt.Fprint(r.out, banner)
			if !strings.HasSuffix(banner, "\n") {
				fmt.Fprint(r.out, "\n")
			}
		}
		r.out.Flush()
	}
}

// afterSessionLoad 是"换了一条会话"之后的统一收尾（/new、/resume、/last 共用）：
// 清屏 → 打一行结果 → 回放该会话最近的对话 → 按新会话刷新底栏。
//
// 里程碑 218：只清模型上下文、不清屏幕是不够的——上一段对话的文字还在眼前，
// 用户会认为"没清/没切"。清屏后再打结果，顺序也符合直觉（先结论、后内容）。
func (r *REPL) afterSessionLoad(header string) {
	r.resetScreen()
	if header != "" {
		fmt.Fprintln(r.out, style.FG(style.Accent, header))
	}
	r.printRecentDialog()
	r.bar.ContextUsed = r.Sess.ContextTokens()
	r.bar.TokPerSec = 0
	r.bar.CacheHitPct = -1
	r.syncBarStatic()
	r.drawBar()
	r.out.Flush()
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

// SetIO 将 REPL 切换为非交互管道读写模式（供集成测试与管道驱动使用）。
func (r *REPL) SetIO(in io.Reader, out io.Writer) {
	r.interactive = false
	if in != nil {
		r.in = bufio.NewReader(in)
	}
	if out != nil {
		r.out = bufio.NewWriter(out)
	}
}

// emit 是输出门面（里程碑 199）：
//   - 备用屏模式（scr 非 nil）：写进 screen 的行缓冲，由 screen.Render 统一整屏刷新；
//   - 非交互（测试/管道，scr 为 nil）：直接写 out，行为与旧代码一致。
//
// 这样 EventSink 等大量输出点只需把 fmt.Fprint(r.out, x) 换成 r.emit(x)，
// 渲染细节交给 screen，不必逐处判断模式。
func (r *REPL) emit(s string) {
	if r.scr != nil {
		r.scr.write(s)
		return
	}
	fmt.Fprint(r.out, s)
}

// render 触发一次整屏重绘（仅备用屏模式）。
func (r *REPL) render() {
	if r.scr != nil {
		r.scr.Render()
	}
}

// emitf 是 emit 的格式化版本：备用屏写缓冲，否则写 out。
func (r *REPL) emitf(format string, a ...interface{}) {
	if r.scr != nil {
		r.scr.write(fmt.Sprintf(format, a...))
		return
	}
	fmt.Fprintf(r.out, format, a...)
}

// emitln 是 emit 的换行版本。
func (r *REPL) emitln(a ...interface{}) {
	if r.scr != nil {
		r.scr.write(fmt.Sprintln(a...))
		return
	}
	fmt.Fprintln(r.out, a...)
}

// EventSink 返回事件处理器。
// logEvent 把 UI 事件写入文件日志（docs/08 §5）。
//
// 与 cmd/happy 单次任务路径的 logEvent 语义一致：只记有诊断价值的事件，
// 跳过 token 流。两条渲染路径都调用它，避免"只接一条路径"的老问题。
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
			preview = clipRunes(e.Text.Delta, 40)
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

// EventSink 返回 REPL 的事件渲染闭包。它被注入 core.Session 的 OnEvent，
// 每来一个 core.Event 就更新 REPL 的显示（工具行原地更新、流式文本、spinner 等）。
// 闭包内维护跨事件的状态（streaming / lastTool），因此每条会话需要独立一份。
// 注意：这是 REPL 模式的渲染路径，与 cmd/happy 单次任务模式的 renderEvent 平行、各管一条。
func (r *REPL) EventSink() func(core.Event) {
	streaming := false
	lastTool := ""

	return func(e core.Event) {
		// 只在"真正会往屏幕写字"的事件到达时才擦掉 loading 行。
		// EvTurnStarted / EvTextDone / EvUsage 这类空事件不能触发停止——
		// 否则 spinner 早早消失，用户盯着空白等首字，体验反而更差。
		visible := false
		switch e.Kind {
		case core.EvTextDelta:
			visible = e.Text != nil && e.Text.Delta != ""
		case core.EvToolStart, core.EvToolEnd, core.EvCompacted,
			core.EvGoalProgress, core.EvPojiaInjected, core.EvError,
			core.EvTurnFinished:
			visible = true
		}
		if visible && r.loadingStop != nil {
			r.loadingStop() // 幂等；擦掉 loading 行，让后续输出从行首干净开始
		}
		// 备用屏下每个事件后重绘一帧。
		defer r.render()
		logEvent(e)
		switch e.Kind {
		case core.EvTextDelta:
			if e.Text != nil && e.Text.Delta != "" {
				streaming = true
				r.emit(style.FG(style.Assistant, e.Text.Delta))
			}

		case core.EvToolStart:
			if streaming {
				r.emitln()
				streaming = false
			}
			lastTool = e.ToolStart.Name
			// 工具名之后带上"目标"（Bash 命令 / 文件路径 / 匹配模式）。
			// 里程碑 206：原来只有 "● Bash"，用户完全看不到执行了什么。
			head := style.FG(style.Tool, "● "+e.ToolStart.Name)
			if detail := ToolArgsSummary(e.ToolStart.Name, e.ToolStart.Args); detail != "" {
				head += "  " + style.FG(style.Muted, detail)
			}
			r.emit(head + "\n")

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
			r.emitf("  %s %s\n", mark, summary)
			// 有限输出预览：Bash 的结果、以及任何失败结果的前几行。
			for _, line := range ToolOutputPreview(e.ToolEnd.Name, e.ToolEnd.Content, e.ToolEnd.IsError) {
				r.emitf("    %s\n", style.FG(style.ToolDone, line))
			}

		case core.EvCompacted:
			if streaming {
				r.emitln()
				streaming = false
			}
			n := 0
			if e.Text != nil {
				n = len([]rune(e.Text.Delta))
			}
			r.emitf("%s\n",
				style.FG(style.Muted, i18n.Tf("ev.compacted", n)))

		case core.EvGoalProgress:
			if e.Text != nil && e.Text.Delta != "" {
				if streaming {
					r.emitln()
					streaming = false
				}
				r.emitf("%s\n", style.FG(style.Goal, e.Text.Delta))
			}

		case core.EvLoopProgress:
			if line := e.Loop.FormatLine(); line != "" {
				if streaming {
					r.emitln()
					streaming = false
				}
				r.emitf("%s\n", style.FG(style.Plan, line))
			}

		case core.EvPojiaInjected:
			if streaming {
				r.emitln()
				streaming = false
			}
			preview := ""
			if e.Text != nil {
				preview = clipRunes(e.Text.Delta, 40)
			}
			r.emitf("%s\n", i18n.Tf("ev.pojia_inject",
				style.FG(style.Pojia, "↻"), style.FG(style.Pojia, preview)))

		case core.EvTurnFinished:
			if streaming {
				streaming = false
			}
			if e.Finished != nil {
				dur := time.Since(r.turnStart)
				r.bar.updateFromResultPct(e.Finished.InputTokens, e.Finished.OutputTokens, r.bar.CacheHitPct, dur)
			}
			if e.Finished != nil && (e.Finished.InputTokens > 0 || e.Finished.OutputTokens > 0) {
				r.emitf("%s\n", style.FG(style.Muted,
					fmt.Sprintf("  %d in / %d out tokens",
						e.Finished.InputTokens, e.Finished.OutputTokens)))
			}
			if e.Finished != nil {
				r.lastFinishedReason = e.Finished.Reason
				r.emitStopReason(e.Finished)
			}

		case core.EvError:
			if e.Err != nil {
				r.emitf("\n%s\n", style.FG(style.Error, i18n.Tf("ev.error", e.Err)))
			}

		case core.EvUsage:
			if e.Usage != nil {
				if e.Usage.InputTokens > 0 {
					if e.Usage.CacheReadTokens > 0 {
						r.bar.CacheHitPct = core.CacheHitPercent(e.Usage.InputTokens, e.Usage.CacheReadTokens)
					} else if e.Usage.CacheHit {
						r.bar.CacheHitPct = 100
					} else {
						r.bar.CacheHitPct = 0
					}
				} else if e.Usage.CacheHit {
					r.bar.CacheHitPct = 100
				}
			}
		}
	}
}

// Loop 进入交互循环。
//
// 里程碑 199：真终端走"备用屏全屏"（opencode 同款）——进入备用屏独占整屏，
// 自绘"输出区 + 输入行 + 状态栏"三区，整屏重绘；退出时还原主屏，shell 历史不变。
// 非交互（测试/管道）保持旧的主屏直写行为（r.scr 为 nil），保证可自动化测试。
func (r *REPL) Loop(ctx context.Context) error {
	useAlt := r.interactive && isInteractiveInput() && consoleWindowHeight() >= 5
	if useAlt {
		r.termHeight = consoleWindowHeight()
		r.termWidth = consoleWindowWidth()
		// scr.w 必须是真正的 stdout（用于整屏 Render 输出到终端）。
		rawOut := r.out // 此时 r.out 底层是 os.Stdout 的 bufio
		r.scr = newScreen(rawOut, r.termHeight, r.termWidth)
		enterAltScreen(rawOut)
		defer exitAltScreen(rawOut)
		// 把 r.out 的底层换成 screenWriter：此后所有 fmt.Fprint(r.out, ...) 都进行缓冲。
		r.out = bufio.NewWriter(screenWriter{r.scr})
		// banner 与提示写入屏幕缓冲。
		if r.Banner != "" {
			r.out.WriteString(r.Banner)
			r.out.Flush()
		}
		r.syncBarStatic()
		r.scr.status = r.screenStatusText()
		r.scr.Render()
	} else {
		if r.Banner != "" {
			fmt.Fprint(r.out, r.Banner)
			r.out.Flush()
		}
		if r.interactive {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("ev.line_mode")))
			r.out.Flush()
		}
	}

	for {
		// 每次读输入前刷新状态栏（供应商/模型/上下文等可能变）。
		r.syncBarStatic()
		if r.scr != nil {
			r.scr.status = r.screenStatusText()
		} else {
			r.printStatusBar()
		}

		var line string
		var err error
		if r.scr != nil {
			// 备用屏逐键读行：输入内容实时同步到 scr.input 并重绘。
			var got bool
			line, got = r.readLineAlt(ctx)
			if !got {
				if ctx.Err() != nil {
					return nil
				}
				continue
			}
		} else if r.interactive && isInteractiveInput() {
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
			if r.scr == nil {
				fmt.Fprintln(r.out)
			}
			return nil
		}
		text := strings.TrimSpace(line)
		text = normalizeSlashCommand(text)
		if text == "" {
			continue
		}
		// 回显用户输入到输出区（备用屏模式），否则会被输入行覆盖。
		if r.scr != nil {
			r.scr.write(style.FG(style.User, "> ") + text + "\n")
		}
		if strings.HasPrefix(text, "/") {
			if expanded, handled := r.expandCommand(text); handled {
				if expanded == "" {
					// 只展示了候选列表（写进了 out → scr），重绘后继续。
					r.out.Flush()
					r.render()
					continue
				}
				text = expanded
			}
			if quit := r.handleCommand(text); quit {
				return nil
			}
			// 命令输出已写进 out→screen 缓冲，刷新底栏并重绘整屏。
			r.syncBarStatic()
			if r.scr != nil {
				r.scr.status = r.screenStatusText()
			}
			r.out.Flush()
			r.render()
			continue
		}
		if r.awaitGoalCriteria {
			r.awaitGoalCriteria = false
			r.Sess.SetGoalObjective(text)
			r.emitf("%s\n", style.FG(style.Goal, i18n.Tf("goal.criteria_set", text)))
			r.runTurn(ctx, text)
			continue
		}
		r.runTurn(ctx, text)
	}
}

// CleanupTerminal 在 os.Exit 之前恢复终端。
//
// os.Exit 不执行 defer，Interactive Loop 里的 exitAltScreen / console mode
// 恢复都会被跳过。用户按第二次 Ctrl+C 强制退出时，先调这里把备用屏和
// 回调模式还原，否则 shell 会停在备用屏或没有回显的状态。
func (r *REPL) CleanupTerminal() {
	if r.scr != nil {
		exitAltScreen(os.Stdout)
	}
	restoreConsoleForExit()
}

// runTurn 执行一轮并把 loading/底栏收尾逻辑集中于此（备用屏与旧路径共用）。
func (r *REPL) runTurn(ctx context.Context, text string) {
	r.lastFinishedReason = ""
	r.syncBarStatic()
	r.turnStart = time.Now()
	// 备用屏下没有逐帧 spinner（会和整屏重绘冲突），改用状态栏"⏳ 请求中…"提示。
	// 置 Busy 后立即重绘一次，让用户在首字到达前就知道模型正在跑。
	if r.scr != nil {
		r.bar.Busy = true
		r.scr.status = r.screenStatusText()
		r.render()
	}
	stop := r.startSpinner()
	res := r.Sess.Run(ctx, text)
	stop()
	r.bar.Busy = false
	r.showRunNotice(res)
	r.syncBarStatic()
	if r.scr != nil {
		r.scr.status = r.screenStatusText()
	}
	r.drawBar()
	r.render()
	r.reportSnapshotError()
}

// printStatusBar 在**主屏（非备用屏）**模式下就地打印一行简化状态栏
// （模式/边界/破甲/模型）。备用屏模式的状态栏由 screen.Render 统一画，不走这里。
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

// syncBarStatic 把"每轮才变一次"的静态字段（供应商/模型/思考深度/上下文上限）
// 从会话状态同步进 r.bar。动态字段（用量/吞吐/缓存）由 sink 更新。
func (r *REPL) syncBarStatic() {
	if r.Sess == nil {
		return
	}
	st := r.Sess.ModelStatus()
	r.bar.Provider = st.Current
	r.bar.Model = st.Model
	r.bar.ContextMax = st.ContextSize
	r.bar.Mode = r.Sess.Mode()
	r.bar.Pojia = r.Sess.Pojia()
	r.bar.Boundary = r.Sess.Boundary()
	if ap, ok := r.Sess.(interface{ Approval() string }); ok {
		r.bar.Approval = ap.Approval()
	}
	// 当前工作区（T5）：底栏显示目录名，便于随时确认在哪个目录干活。
	r.bar.Workspace = r.Sess.WorkspaceInfo().Name
	// 思考深度：优先用户用 /think 设置的真实值；未设置时从模型名派生一个合理默认。
	if lv := r.Sess.Thinking(); lv != "" {
		r.bar.Thinking = lv
	} else {
		r.bar.Thinking = deriveThinking(st.Model)
	}
	// 会话统计（轮/步/用时/TTFT）。
	st2 := r.Sess.SessionStats()
	r.bar.Turns = st2.Turns
	r.bar.Steps = st2.Steps
	r.bar.ModelDur = st2.ModelDur
	r.bar.ToolDur = st2.ToolDur
	r.bar.TTFT = st2.TTFT
	r.bar.TTFTSeen = st2.TTFTSeen
}

// deriveThinking 从模型名粗略推断思考深度档位（配置无专门字段时的兜底）。
func deriveThinking(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "flash"), strings.Contains(m, "lite"),
		strings.Contains(m, "mini"), strings.Contains(m, "turbo"):
		return "off"
	case strings.Contains(m, "reason"), strings.Contains(m, "think"),
		strings.Contains(m, "r1"), strings.Contains(m, "o1"),
		strings.Contains(m, "o3"), strings.Contains(m, "deep"):
		return "high"
	default:
		return ""
	}
}

// enterBottomBar 用滚动区（DECSTBM）把最底行独占给状态栏。
//
// 里程碑 192：这是真正解决"内容满屏时与底栏重叠"的方式。
//
// 之前里程碑 190 放弃滚动区改用"保存/恢复光标"是错的判断：那时底栏不被主输出
// 推动，内容一旦排到最底行就直接把状态栏盖住、混排。根因是**没有滚动区**——
// 主输出的换行能一直走到物理最后一行 H。
//
// 正确做法：设滚动区为 [1..H-1]，并把光标移到滚动区底部（H-1）。此后：
//   - 主输出换行只在 1..H-1 内滚动，H 行永远不被内容占用；
//   - drawBar 用绝对坐标 \x1b[H;1H 定位到 H 行（DECSTBM 只限制"滚动"，不限制
//     绝对光标定位），画完 \x1b8 恢复回滚动区内。
//
// 拿不到高度（非 Windows / 管道 / 沙箱）时 termHeight=0，不设滚动区，
// drawBar 退化为跳 999 行的软定位。
func (r *REPL) enterBottomBar() {
	if !r.interactive {
		return
	}
	r.termHeight = consoleWindowHeight()
	r.termWidth = consoleWindowWidth()
	if r.termHeight < 3 {
		// 太矮或拿不到：不设滚动区，避免把输出区压成 0 行。
		r.termHeight = 0
		return
	}
	// 设滚动区 [1..H-1]，并把光标移到滚动区底部，后续输出就在此处滚动。
	fmt.Fprintf(r.out, "\x1b[1;%dr", r.termHeight-1)
	fmt.Fprintf(r.out, "\x1b[%d;1H", r.termHeight-1)
	r.out.Flush()
}

// exitBottomBar 复位滚动区为全屏并清掉底栏（退出 REPL 前）。
func (r *REPL) exitBottomBar() {
	if !r.interactive {
		return
	}
	if r.termHeight > 0 {
		// 先擦底栏行，再复位滚动区。
		var b strings.Builder
		b.WriteString("\x1b7")
		fmt.Fprintf(&b, "\x1b[%d;1H", r.termHeight)
		b.WriteString("\x1b[2K")
		b.WriteString("\x1b8")
		b.WriteString("\x1b[r") // DECSTBM 复位为全屏
		fmt.Fprint(r.out, b.String())
		r.out.Flush()
	}
}

// drawBar 在终端最底行固定绘制状态栏。
// 里程碑 198：不用 DECSC/DECRC（\x1b7/\x1b8）。设了滚动区（DECSTBM）后，
// Windows Terminal 的 DECSC/DECRC 保存的是"相对滚动区"的逻辑位置，恢复时会
// 错位——底栏虽然画了却看不见/被后续输出冲掉（用户实测 43 行高度正确、滚动区
// 设置正确，但底栏就是不显示）。改为**纯绝对定位**：
//   - \x1b[H;1H 定位到底行 H 画底栏；
//   - 画完显式回到滚动区底部 H-1 行首（主输出就在那里继续），不依赖保存恢复。
//
// screenStatusText 生成备用屏状态栏文本（1~2 行，行间用 \n 分隔）。
func (r *REPL) screenStatusText() string {
	lines := renderBarLines(r.bar, r.termWidth)
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// drawBar 在主屏模式下用 ANSI 绝对定位把状态栏钉在终端最底行。
// 备用屏模式下直接 return（底栏归 screen.Render 管），非交互（管道/测试）也 return。
func (r *REPL) drawBar() {
	if r.scr != nil {
		return // 备用屏模式：状态栏由 screen.Render 统一画，不用旧的 drawBar。
	}
	if !r.interactive {
		return
	}
	lines := renderBarLines(r.bar, r.termWidth)
	if len(lines) == 0 {
		return
	}
	// 每行按终端宽度截断（"▍"占 1 列，留 1 列余量）。
	if r.termWidth > 0 {
		for i := range lines {
			lines[i] = truncateANSI(lines[i], r.termWidth-2)
		}
	}

	var b strings.Builder
	if r.termHeight > 0 {
		// 从底行往上数 len(lines) 行绘制（最后一行在 H）。首行带 ▍ 前缀标识。
		top := r.termHeight - len(lines) + 1
		if top < 1 {
			top = 1
		}
		// 按当前状态栏行数重设滚动区 [1..top-1]，使主输出不会冲进状态栏区域。
		// 状态栏行数会随窗口宽度在 1~2 行间变化，所以每次绘制都同步一次滚动区。
		fmt.Fprintf(&b, "\x1b[1;%dr", top-1)
		for i, ln := range lines {
			row := top + i
			fmt.Fprintf(&b, "\x1b[%d;1H", row)
			b.WriteString("\x1b[2K")
			b.WriteString(style.FG(style.Muted, "▍"))
			b.WriteString(ln)
		}
		// 回到滚动区底部（状态栏上方一行）行首，让主输出继续在这里流。
		fmt.Fprintf(&b, "\x1b[%d;1H", top-1)
	} else {
		// 降级：跳物理最底行画，画完回行首上方。
		for _, ln := range lines {
			b.WriteString("\x1b[999;1H\x1b[2K")
			b.WriteString(style.FG(style.Muted, "▍"))
			b.WriteString(ln)
		}
		b.WriteString("\r")
	}
	fmt.Fprint(r.out, b.String())
	r.out.Flush()
}

// handleCommand 处理 / 命令。返回 true 表示退出。
func (r *REPL) handleCommand(cmd string) bool {
	// 每条命令开始时重置"菜单被取消"标记，避免上一次取消影响到无关的下一条命令。
	r.menuCancelled = false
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
		choices = modeAllChoices
	case "/perm":
		choices = permChoices
	case "/think":
		choices = thinkChoices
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
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("clean.no_files")))
			r.out.Flush()
			break
		}
		fmt.Fprintf(r.out, "%s\n", i18n.Tf("clean.usage_head", files, humanBytes(bytes)))
		fmt.Fprintln(r.out, i18n.T("clean.will_clean"))
		fmt.Fprint(r.out, i18n.T("clean.confirm"))
		r.out.Flush()

		var answer string
		if err := r.readAnswer(&answer); err != nil || answer != "yes" {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("clean.cancelled")))
			r.out.Flush()
			break
		}
		n, freed := r.Sess.CleanSnapshots()
		if n == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("clean.nothing")))
		} else {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
				i18n.Tf("clean.done", n, humanBytes(freed))))
		}
		r.out.Flush()

	case "/compact":
		// 手动压缩上下文：不必等撞预算，用户主动给历史"瘦身"。
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("compact.running")))
		r.out.Flush()
		before, after, changed, summarized := r.Sess.Compact(context.Background())
		if !changed {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("compact.noop")))
			r.out.Flush()
			break
		}
		line := i18n.Tf("compact.done", before, after)
		if summarized {
			line += i18n.T("compact.summarized")
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, line))
		// 底栏的 context 用量用压缩后的值刷新，避免仍显示旧的满值。
		r.bar.ContextUsed = after
		r.drawBar()
		r.out.Flush()

	case "/diff":
		// docs/08 §3.4：显示本会话所有未回滚的改动。
		changes := r.Sess.PendingChanges()
		if len(changes) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("diff.none")))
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

		fmt.Fprintf(r.out, "%s\n", i18n.Tf("diff.summary", len(changes), len(turns)))
		for _, tn := range turns {
			fmt.Fprintf(r.out, "%s\n", i18n.Tf("diff.turn", tn))
			for _, ch := range byTurn[tn] {
				rel := ch.Path
				if wd, err := os.Getwd(); err == nil {
					if rp, err := filepath.Rel(wd, ch.Path); err == nil {
						rel = rp
					}
				}
				mark := style.FG(style.Muted, i18n.T("diff.new"))
				if ch.Existed {
					mark = style.FG(style.Muted, i18n.T("diff.modified"))
				}
				fmt.Fprintf(r.out, "    %s %s\n", rel, mark)
			}
		}
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("diff.undo_hint")))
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
			msg := err.Error()
			if strings.Contains(msg, "没有可回滚") {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, i18n.T("undo.none")))
			} else if cnt > 0 {
				// 部分成功：里程碑 171。
				fmt.Fprintf(r.out, "%s\n",
					style.FG(style.Warn, i18n.Tf("undo.partial", cnt, msg)))
			} else {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("undo.failed", msg)))
			}
		} else {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("undo.done", cnt, n)))
		}
		r.out.Flush()

	case "/sessions":
		// 带 rm 子命令：/sessions rm <id前缀...> 批量删除。
		if len(parts) > 1 && (parts[1] == "rm" || parts[1] == "del" || parts[1] == "delete") {
			r.sessionsDeleteFlow(parts[2:])
			r.out.Flush()
			break
		}
		r.sessionsSelectFlow()
		r.out.Flush()

	case "/export":
		// 导出当前会话（Markdown / JSON）。参数保留大小写、支持带空格的引号路径。
		r.exportFlow(parseQuotedArgs(cmd))
		r.out.Flush()

	case "/resume":
		if arg == "" {
			fmt.Fprintln(r.out, i18n.T("resume.usage"))
		} else if err := r.Sess.Resume(arg); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, err.Error()))
		} else {
			// 换了会话就换一屏：旧会话的文字留着会被误当成当前上下文。
			r.afterSessionLoad(i18n.Tf("resume.done", arg))
		}
		r.out.Flush()

	case "/resume-task":
		tr, ok := r.Sess.(taskResumer)
		if !ok {
			fmt.Fprintln(r.out, style.FG(style.Warn, "当前会话不支持任务检查点恢复"))
			r.out.Flush()
			return true
		}
		var prefix string
		allowDrift, confirmPartial, confirmCheckRetry, inspectOnly := false, false, false, false
		for _, tok := range strings.Fields(arg) {
			switch tok {
			case "--allow-drift":
				allowDrift = true
			case "--force", "--force-resume":
				confirmPartial = true
			case "--confirm-check-retry":
				confirmCheckRetry = true
			case "--status", "--inspect":
				inspectOnly = true
			default:
				if prefix == "" {
					prefix = tok
				}
			}
		}
		if inspectOnly {
			if summary, err := tr.CheckpointSummary(prefix); err != nil {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, err.Error()))
			} else {
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, summary))
			}
			r.out.Flush()
			return true
		}
		var (
			res core.TurnResult
			err error
		)
		if tro, ok := r.Sess.(interface {
			ResumeTaskWithOptions(ctx context.Context, prefix string, allowDrift, confirmPartial, confirmCheckRetry bool) (core.TurnResult, error)
		}); ok {
			res, err = tro.ResumeTaskWithOptions(context.Background(), prefix, allowDrift, confirmPartial, confirmCheckRetry)
		} else {
			res, err = tr.ResumeTask(context.Background(), prefix, allowDrift, confirmPartial)
		}
		if err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, "任务恢复中止: "+err.Error()))
		} else {
			r.showRunNotice(res)
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
				fmt.Sprintf("[任务恢复完成] reason=%s verify=%s", res.Reason, res.VerifyStatus)))
		}
		r.out.Flush()

	case "/last":
		// 跨工作区切到最近会话（里程碑 215）：免掉"先 /cd 再 /resume"。
		r.lastFlow(arg)
		r.out.Flush()

	case "/new":
		if err := r.Sess.NewSession(); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("new.failed", err.Error())))
		} else {
			// 清屏 + 只留一行提示：/new 清的是**模型上下文**，但屏幕上还留着上一段
			// 对话的全部文字，用户看到的仍是旧内容，会以为没清干净（用户实测反馈）。
			r.afterSessionLoad(i18n.T("new.started"))
		}
		r.out.Flush()

	case "/clear":
		// 原地清空当前会话（里程碑 221）：不动会话 id/文件，只把里面的内容清掉。
		// 与 /new 的区别见 clear.done 文案与 docs/design/08 §1.9。
		if err := r.Sess.ClearSession(); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("clear.failed", err.Error())))
		} else {
			r.afterSessionLoad(i18n.T("clear.done"))
		}
		r.out.Flush()

	case "/cd":
		// 运行时切换工作区（T5）。参数走带引号解析（同 /upload），
		// 支持含空格的 Windows 路径与相对/绝对路径。
		r.cdFlow(parseQuotedArgs(cmd))
		r.out.Flush()

	case "/workspace":
		// 无参：列出当前工作区的一级子目录供 ↑↓ 选择切换（T5）。
		// 带参：等价于 /cd <path>（方便 /workspace ../other 这类用法）。
		if args := parseQuotedArgs(cmd); len(args) > 0 {
			r.cdFlow(args)
		} else {
			r.workspaceSelectFlow()
		}
		r.out.Flush()

	case "/upload":
		// 外部文件上传（T8）。注意：路径必须用 parts[1:] 原始值，
		// 用**原始命令串**自己做带引号的参数解析（不能用 parts[1:]，那是按空格
		// 硬切的，会把 `"C:\a b\x.png"` 切成碎片、引号也带进路径）。见 parseQuotedArgs。
		r.uploadFlow(parseQuotedArgs(cmd))
		r.out.Flush()

	case "/mode":
		if arg == "" {
			// 里程碑 188：无参 /mode 改成和 /provider 一样的交互菜单——
			// 弹 ↑↓ 选择当前模式（真终端），不可用时退回数字选择。
			r.modeSelectFlow()
		} else if arg != "plan" && arg != "build" && arg != "loop" && arg != "default" && arg != "yolo" && arg != "goal" {
			// 非法模式名必须拒绝。
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
				i18n.Tf("msg.unknown_mode", arg)))
		} else {
			r.applyMode(arg, parts[2:])
		}
		r.out.Flush()

	case "/think":
		if arg == "" {
			// 里程碑 191：无参 /think 弹交互菜单，与 /mode、/provider 一致。
			r.thinkSelectFlow()
		} else if !isThinkLevel(arg) {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
				"未知思考深度 "+arg+"，未设置。可用: off | low | medium | high"))
		} else {
			r.applyThink(arg)
		}
		r.out.Flush()

	case "/model":
		if arg == "" {
			// 无参：优先读当前供应商缓存的模型列表，↑↓ 选模型。
			r.modelSelectFlow(false)
		} else if arg == "refresh" {
			// 强制刷新模型列表缓存后再打开选择菜单。
			r.modelSelectFlow(true)
		} else {
			// 带参：直接把当前供应商的模型设为 arg（不换供应商）。
			r.applyModel(arg)
		}
		r.out.Flush()

	case "/provider":
		r.handleProvider(parts)
		r.out.Flush()

	case "/mcp":
		r.handleMCP(cmd, parts)
		r.out.Flush()

	case "/perm":
		switch arg {
		case "":
			// M17：plan 模式会强制只读，边界值虽仍是用户设的那个，
			// 但写入被压制——必须让用户看到这一点，否则会以为设置没生效。
			suffix := ""
			if r.Sess.Mode() == "plan" {
				suffix = style.FG(style.Muted, i18n.T("msg.plan_readonly"))
			}
			fmt.Fprintf(r.out, "%s%s\n", i18n.Tf("msg.boundary_now", r.Sess.Boundary()), suffix)
			if ap, ok := r.Sess.(interface{ Approval() string }); ok {
				if cur := ap.Approval(); cur != "" {
					fmt.Fprintf(r.out, "当前审批策略: %s\n", cur)
				}
			}
			if gp, ok := r.Sess.(interface{ GrantedDirs() []string }); ok {
				dirs := gp.GrantedDirs()
				if len(dirs) > 0 {
					fmt.Fprintf(r.out, "已授权「本目录允许」: %s\n", strings.Join(dirs, ", "))
				} else {
					fmt.Fprintln(r.out, "已授权「本目录允许」: 无")
				}
			}
		case "global", "ws", "workspace":
			if arg == "ws" {
				arg = "workspace"
			}
			r.Sess.SetBoundary(arg)
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Warn, i18n.Tf("msg.boundary_set", arg)))
		case "ask", "auto", "full":
			if setter, ok := r.Sess.(interface{ SetApproval(string) bool }); ok && setter.SetApproval(arg) {
				note := ""
				if r.Sess.Mode() == "plan" {
					note = "（当前处于 plan 只读模式，退出 plan 后生效）"
				} else if arg == "full" {
					note = "（仅本会话生效；系统保护目录与硬禁止命令仍拒绝）"
				}
				fmt.Fprintf(r.out, "%s\n", style.FG(style.Warn, "审批策略已设为: "+arg+note))
			} else {
				fmt.Fprintln(r.out, i18n.T("msg.usage_perm"))
			}
		default:
			fmt.Fprintln(r.out, i18n.T("msg.usage_perm"))
		}
		r.out.Flush()

	case "/lang":
		switch arg {
		case "":
			// 无参：弹 ↑↓ 菜单选择语言（与 /provider、/mode、/pojia 一致）。
			r.langSelectFlow()
		case "zh", "cn", "chinese", "en", "english", "en-us":
			r.applyLang(arg)
		default:
			fmt.Fprintln(r.out, i18n.T("msg.usage_lang"))
		}
		r.out.Flush()

	case "/notify":
		r.handleNotify(parts[1:])
		r.out.Flush()

	case "/trash":
		r.handleTrash(parts[1:])
		r.out.Flush()

	case "/pojia":
		switch arg {
		case "":
			// 里程碑 203：无参 /pojia 弹菜单让用户 ↑↓ 选"开启/关闭"，不再直接 toggle。
			r.pojiaSelectFlow()
		case "on":
			r.Sess.SetPojia(true)
			fmt.Fprintln(r.out, i18n.Tf("msg.pojia_set", onOff(true)))
		case "off":
			r.Sess.SetPojia(false)
			fmt.Fprintln(r.out, i18n.Tf("msg.pojia_set", onOff(false)))
		case "stats":
			// docs/00 验收项：破甲生效且可度量
			st := r.Sess.PojiaStats()
			if !st.Available {
				fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("pojia.stats_unavail")))
				break
			}
			fmt.Fprintln(r.out, i18n.T("pojia.stats_head"))
			fmt.Fprintln(r.out, i18n.Tf("pojia.stat_refusal", st.RefusalTotal, st.RefusalPerTurn))
			fmt.Fprintln(r.out, i18n.Tf("pojia.stat_continue", st.ContinueTotal, st.ContinuePerTurn))
			if st.RefusalTotal == 0 && st.ContinueTotal == 0 {
				fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("pojia.stat_none")))
			}
		default:
			fmt.Fprintln(r.out, i18n.T("pojia.usage"))
		}
		r.out.Flush()

	default:
		fmt.Fprintf(r.out, "%s\n", i18n.Tf("msg.unknown_cmd", name))
		r.out.Flush()
	}
	return false
}

// handleNotify 处理 /notify 命令（查询/开关/阈值/通道/提示音/测试，docs/design/22 §一）。
func (r *REPL) handleNotify(fields []string) {
	ns, ok := r.Sess.(notifySession)
	if !ok {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("notify.unavail")))
		return
	}
	if len(fields) == 0 {
		st := ns.NotifySettings()
		fmt.Fprintln(r.out, i18n.Tf("notify.status",
			onOff(st.Enabled), st.Channel, st.MinSeconds, onOff(st.Sound),
			onOff(st.OnDone), onOff(st.OnApproval), onOff(st.OnError)))
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("notify.usage")))
		return
	}
	sub := strings.ToLower(fields[0])
	switch sub {
	case "on", "off":
		st := ns.NotifySettings()
		st.Enabled = sub == "on"
		if err := ns.SetNotifySettings(st); err != nil {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.save_failed", err.Error())))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.T("notify.saved")))
	case "min":
		if len(fields) < 2 {
			fmt.Fprintln(r.out, i18n.T("notify.usage"))
			return
		}
		sec, err := strconv.Atoi(fields[1])
		if err != nil || sec < 0 {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.bad_min", fields[1])))
			return
		}
		st := ns.NotifySettings()
		st.MinSeconds = sec
		if err := ns.SetNotifySettings(st); err != nil {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.save_failed", err.Error())))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.T("notify.saved")))
	case "channel", "ch":
		if len(fields) < 2 {
			fmt.Fprintln(r.out, i18n.T("notify.usage"))
			return
		}
		ch := strings.ToLower(fields[1])
		if !notify.ValidChannel(ch) {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.bad_channel", fields[1])))
			return
		}
		st := ns.NotifySettings()
		st.Channel = ch
		if err := ns.SetNotifySettings(st); err != nil {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.save_failed", err.Error())))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.T("notify.saved")))
	case "sound":
		if len(fields) < 2 || (strings.ToLower(fields[1]) != "on" && strings.ToLower(fields[1]) != "off") {
			fmt.Fprintln(r.out, i18n.T("notify.usage"))
			return
		}
		st := ns.NotifySettings()
		st.Sound = strings.ToLower(fields[1]) == "on"
		if err := ns.SetNotifySettings(st); err != nil {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.save_failed", err.Error())))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.T("notify.saved")))
	case "test":
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		ch, err := ns.TestNotify(ctx)
		if err != nil {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("notify.test_failed", err.Error())))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.Tf("notify.test_ok", ch)))
	default:
		fmt.Fprintln(r.out, i18n.T("notify.usage"))
	}
}

// handleTrash 处理 /trash 命令：查看、恢复、彻底删除或清空 30 天会话回收站。
func (r *REPL) handleTrash(fields []string) {
	ts, ok := r.Sess.(trashSession)
	if !ok {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("trash.unavail")))
		return
	}
	sub := "list"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	switch sub {
	case "list", "ls":
		items := ts.TrashSessions()
		if len(items) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("trash.empty")))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.Tf("trash.header", len(items))))
		for i, it := range items {
			title := it.Title
			if title == "" {
				title = i18n.T("sess.untitled")
			}
			fmt.Fprintf(r.out, "  %2d. %s  %s  (%s · %s)\n",
				i+1,
				style.FG(style.Muted, it.ID),
				title,
				i18n.Tf("sess.turns", it.Turns),
				style.FG(style.Warn, i18n.Tf("trash.days_left", it.RemainingDays)))
		}
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("trash.usage")))
	case "restore", "undo":
		if len(fields) < 2 {
			fmt.Fprintln(r.out, i18n.T("trash.usage"))
			return
		}
		restored, err := ts.RestoreTrash(fields[1:])
		if err != nil && len(restored) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("trash.restore_failed", err.Error())))
			return
		}
		if len(restored) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.Tf("trash.no_match", strings.Join(fields[1:], ", "))))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.Tf("trash.restored", len(restored), strings.Join(restored, ", "))))
		if err != nil {
			fmt.Fprintln(r.out, style.FG(style.Warn, i18n.Tf("sess.rm_partial", err.Error())))
		}
	case "purge", "rm", "delete":
		if len(fields) < 2 {
			fmt.Fprintln(r.out, i18n.T("trash.usage"))
			return
		}
		purged, err := ts.PurgeTrash(fields[1:])
		if err != nil && len(purged) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("trash.purge_failed", err.Error())))
			return
		}
		if len(purged) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.Tf("trash.no_match", strings.Join(fields[1:], ", "))))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Warn, i18n.Tf("trash.purged", len(purged), strings.Join(purged, ", "))))
	case "empty", "clear":
		if r.interactive {
			fmt.Fprint(r.out, style.FG(style.Warn, i18n.T("trash.empty_confirm")))
			r.out.Flush()
			var ans string
			if err := r.readAnswer(&ans); err != nil || strings.ToLower(strings.TrimSpace(ans)) != "yes" {
				fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.cancelled")))
				return
			}
		}
		n, err := ts.EmptyTrash()
		if err != nil {
			fmt.Fprintln(r.out, style.FG(style.Error, i18n.Tf("trash.purge_failed", err.Error())))
			return
		}
		fmt.Fprintln(r.out, style.FG(style.Warn, i18n.Tf("trash.emptied", n)))
	default:
		fmt.Fprintln(r.out, i18n.T("trash.usage"))
	}
}

// handleProvider 处理 /provider 命令（里程碑 180）。
//
//	/provider                 列出全部 provider
//	/provider add <名字>      交互式新增（base_url / model / key 或 key_env）
//	/provider rm <名字>       删除（不能删当前在用的）
//
// parseQuotedArgs 从一条完整命令串里解析出"命令名之后的参数"，
// 支持双引号包裹含空格的路径（Windows 路径常见）。
//
// 例：`/upload "C:\Users\a b\x.png" notes.txt`
//
//	→ ["C:\Users\a b\x.png", "notes.txt"]
//
// 规则（简化的 shell 式解析）：
//   - 跳过命令名（第一个空白前）；
//   - 双引号内的空白不切分，引号本身不进结果；
//   - 支持连续多个参数；空参数丢弃；
//   - 未闭合的引号（用户漏写右引号）→ 把剩余整段当作一个参数（尽量容错）。
//
// 为什么需要它：`strings.Fields` 按空白硬切，会把带空格的引号路径切碎、
// 且把引号当普通字符留在路径里（2026-11-18 实测：`/upload "C:\...\图片.png"`
// 被当成 `...\build\"C:\...\图片.png"`，报"无法访问"）。
func parseQuotedArgs(cmd string) []string {
	s := cmd
	// 跳过命令名（到第一个空白）。
	i := 0
	for i < len(s) && s[i] != ' ' && s[i] != '\t' {
		i++
	}
	var out []string
	var cur strings.Builder
	inQuote := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for ; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			inQuote = !inQuote // 切换引号态，引号本身不加入
		case (c == ' ' || c == '\t') && !inQuote:
			flush() // 引号外的空白 → 切分
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// uploadFlow 处理 /upload <路径> [路径2 ...]（外部文件上传，T8）。

// 文案与分工：真正的落盘/判类型/注入逻辑在 Session.UploadAttachments（cmd/happy/live.go）；
// 这里只负责：① 解析参数（保留原始大小写）；② 调 Session；③ 逐条把结果展示给用户。
//
// 展示规则（对每个文件一行）：
//   - 文本类且已注入：✓ 已上传并加入对话：<名>（<大小>）
//   - 其它类型（图片/PDF/Office/不支持）：提示"已落盘但暂不支持"，给出路径
//   - 失败：✗ 原因
//
// 无参时打印用法。所有输出都走 r.out（备用屏下由 screenWriter 接管）。
func (r *REPL) uploadFlow(paths []string) {
	if len(paths) == 0 {
		fmt.Fprintln(r.out, i18n.T("upload.usage"))
		return
	}
	// paths 已由 parseQuotedArgs 解析好（支持带引号含空格的路径、多文件）。
	results := r.Sess.UploadAttachments(paths)
	success, skipped := 0, 0
	for _, res := range results {
		name := res.Name
		if name == "" {
			name = res.Path
		}
		switch {
		case res.Injected:
			success++
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
				i18n.Tf("upload.ok", name, humanBytes(res.Size))))
		case res.Err != "":
			skipped++
			// unsupported 类型（已落盘）与真正失败的区分：Err 里已写明原因，直接展示。
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
				i18n.Tf("upload.skip", name, res.Err)))
		}
	}
	if success > 0 {
		fmt.Fprintln(r.out, style.FG(style.Accent, i18n.Tf("upload.summary", success)))
	}
	_ = skipped
	r.drawBar() // 上下文用量可能变化（注入了一条消息），刷新底栏
}

// cdFlow 处理 /cd <path> 与 /workspace <path>（T5 运行时切换工作区）。
//
//   - 无参：打印当前工作区（等价 pwd，操作者拍板"无参 /cd = 打印当前工作区"）；
//   - 带参：交给 Sess.SwitchWorkspace 校验（存在且是目录、相对/绝对均可），
//     成功后清空对话、按新工作区重建一切，并刷新底栏/欢迎信息式的提示。
//
// 参数这里只取第一个（多给的忽略），因为切换目标只可能是一个目录。
func (r *REPL) cdFlow(args []string) {
	if len(args) == 0 {
		info := r.Sess.WorkspaceInfo()
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("ws.current", info.Root)))
		r.out.Flush()
		return
	}
	r.applySwitchWorkspace(args[0])
}

// workspaceSelectFlow 是无参 /workspace 的交互菜单。
//
// 里程碑 216 改语义（用户反馈）：原来列"当前工作区的一级子目录"，
// 但工作区通常就是仓库根，列出来的是 cmd/、internal/、docs/ 这些源码目录，
// 等价于 dir /ad，切进去毫无意义；而且它只能往下走，回不到别的项目。
//
// 现在按"最近用过的项目"列（跨工作区、按最后活动倒序）——这才是"回到我做过的项目"。
// 会话仍归 /last（那是恢复对话），两者职责不重叠。
//
// 只有在**从没记录过任何项目**时才退回老行为（列子目录），保证首次可用。
func (r *REPL) workspaceSelectFlow() {
	info := r.Sess.WorkspaceInfo()

	entries, err := r.Sess.RecentWorkspaces(8)
	if err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("ws.list_failed", err.Error())))
		r.out.Flush()
		return
	}
	title := i18n.T("ws.recent_title")
	if len(entries) == 0 {
		entries, err = r.Sess.WorkspaceChildren()
		if err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("ws.list_failed", err.Error())))
			r.out.Flush()
			return
		}
		if len(entries) == 0 {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, i18n.Tf("ws.no_children", info.Root)))
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, i18n.T("ws.hint_cd")))
			r.out.Flush()
			return
		}
		title = i18n.Tf("ws.title", info.Root)
	}

	opts := make([]string, len(entries))
	for i, e := range entries {
		opts[i] = workspaceOption(e, info.Root)
	}
	if idx, ok := r.menu(title, opts, 0); ok {
		r.applySwitchWorkspace(entries[idx].Path)
		return
	}
	if r.menuCancelled {
		return
	}
	// 兜底：数字选择（与 /provider 同一方式）。
	fmt.Fprintf(r.out, "%s\n", title)
	for i, o := range opts {
		fmt.Fprintf(r.out, "%d) %s\n", i+1, o)
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("ws.pick_num")))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return
	}
	v, convErr := strconv.Atoi(strings.TrimSpace(ans))
	if convErr != nil || v < 1 || v > len(entries) {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("ws.cancelled")))
		r.out.Flush()
		return
	}
	r.applySwitchWorkspace(entries[v-1].Path)
}

// workspaceOption 拼一条菜单项：名字 + 最后活动 + 路径（长路径保留尾部）。
func workspaceOption(e WorkspaceEntry, current string) string {
	same := sameWorkspacePath(e.Path, current)
	parts := []string{e.Name}
	if e.Updated != "" {
		parts = append(parts, e.Updated)
	}
	if e.Path != "" && !same {
		parts = append(parts, shortenPath(e.Path, 46))
	}
	s := strings.Join(parts, "  ")
	if same {
		s += "  " + i18n.T("ws.current_mark")
	}
	return s
}

// sameWorkspacePath 判断两个工作区路径是否同一个（Windows 大小写不敏感）。
func sameWorkspacePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(strings.TrimRight(a, `\/`), strings.TrimRight(b, `\/`))
}

// shortenPath 过长的路径只保留尾部（菜单一行放不下完整绝对路径）。
func shortenPath(p string, max int) string {
	r := []rune(p)
	if len(r) <= max {
		return p
	}
	return "…" + string(r[len(r)-max:])
}

// applySwitchWorkspace 执行一次工作区切换并给出反馈（cdFlow / workspaceSelectFlow 共用）。
//
// 切换成功后：底栏与备用屏状态栏按新工作区刷新；上下文用量归零（对话已清空）。
// 失败时只报错，保持原工作区不变。
func (r *REPL) applySwitchWorkspace(path string) {
	if err := r.Sess.SwitchWorkspace(path); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("ws.switch_failed", err.Error())))
		r.out.Flush()
		return
	}
	info := r.Sess.WorkspaceInfo()
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("ws.switched", info.Root)))
	fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("ws.context_cleared")))
	// 对话已清空：底栏上下文用量/吞吐归零，并按新工作区刷新静态字段与底栏。
	r.bar.ContextUsed = 0
	r.bar.TokPerSec = 0
	r.bar.CacheHitPct = -1
	r.syncBarStatic()
	if r.scr != nil {
		r.scr.status = r.screenStatusText()
	}
	r.drawBar()
	r.out.Flush()
	r.render()
}

// loopConfigurable 是可选扩展接口，供支持 loop 参数微调的会话实现（如 liveSession）。
type loopConfigurable interface {
	SetLoopRounds(n int)
	LoopRounds() int
	SetLoopFocus(focus string)
}

// applyMode 是切换模式的统一入口（带参 /mode 与菜单选择都走这里）。
// extra 是 /mode goal 后面跟着的判据词，或 /mode loop 后面跟着的轮数/焦点（可为空）。
func (r *REPL) applyMode(mode string, extra []string) {
	r.Sess.SetMode(mode)
	msg := i18n.Tf("msg.mode_set", mode)
	switch mode {
	case "default":
		msg += "（兼容别名：Build · Ask）"
	case "yolo":
		msg += "（兼容别名：Build · Auto）"
	case "goal":
		msg += "（兼容别名：Loop · 旧 goal 自检/check）"
	}
	if mode == "goal" {
		if len(extra) > 0 {
			obj := strings.Join(extra, " ")
			r.Sess.SetGoalObjective(obj)
			msg += "，判据: " + obj
		} else {
			// 文档 14 §4.2：不带判据时追问一句
			msg += "\n" + style.FG(style.Goal, "这个 goal 的完成判据是什么？下一条消息将作为判据。")
			r.awaitGoalCriteria = true
		}
	} else if mode == "loop" {
		if lc, ok := r.Sess.(loopConfigurable); ok {
			focusParts := extra
			if len(extra) > 0 {
				if n, err := strconv.Atoi(extra[0]); err == nil && n > 0 {
					lc.SetLoopRounds(n)
					focusParts = extra[1:]
				}
			}
			focus := strings.TrimSpace(strings.Join(focusParts, " "))
			lc.SetLoopFocus(focus)
			if focus != "" {
				msg += fmt.Sprintf("（最多 %d 轮优化，焦点：%s）", lc.LoopRounds(), focus)
			} else {
				msg += fmt.Sprintf("（最多 %d 轮优化）", lc.LoopRounds())
			}
		}
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, msg))
	r.out.Flush()
}

// modeSelectFlow 是无参 /mode 的交互菜单：列出四个模式，当前模式标 *，
// 用 ↑↓ 选择（真终端），不可用时退回数字选择。选中后调用 applyMode 切换。
// 与 /provider 的交互方式保持一致（里程碑 188）。
// pojiaSelectFlow 是无参 /pojia 的交互菜单：让用户 ↑↓ 选"开启/关闭破甲"，
// 当前状态标 *。里程碑 203：不再直接 toggle（用户要求先让选是/否）。
func (r *REPL) pojiaSelectFlow() {
	on := r.Sess.Pojia()
	opts := []string{
		i18n.T("pojia.on_item"),
		i18n.T("pojia.off_item"),
	}
	curIdx := 1
	if on {
		curIdx = 1 // 关闭项
	}
	// 当前状态对应的项标 *：on→"开启"项(idx0)；off→"关闭"项(idx1)。
	if on {
		opts[0] = i18n.T("pojia.on_item_cur")
		curIdx = 1 // 默认光标停在"切换到关闭"
	} else {
		opts[1] = i18n.T("pojia.off_item_cur")
		curIdx = 0 // 默认光标停在"切换到开启"
	}

	if idx, ok := r.menu(i18n.Tf("pojia.title", onOff(on)), opts, curIdx); ok {
		r.applyPojia(idx == 0)
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底：数字选择。
	fmt.Fprintf(r.out, "%s\n", i18n.Tf("msg.pojia_now", onOff(on)))
	fmt.Fprintf(r.out, "1) %s\n", i18n.T("pojia.on_item"))
	fmt.Fprintf(r.out, "2) %s\n", i18n.T("pojia.off_item"))
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("pojia.pick_num")))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return
	}
	ans = strings.TrimSpace(ans)
	switch ans {
	case "1":
		r.applyPojia(true)
	case "2":
		r.applyPojia(false)
	}
}

// applyLang 设置界面语言并回显 + 刷新底栏（标签随语言变）。
func (r *REPL) applyLang(arg string) {
	lang := r.Sess.SetLang(arg)
	name := "中文"
	if lang == "en" {
		name = "English"
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("msg.lang_switched", name+" ("+lang+")")))
	r.syncBarStatic()
	if r.scr != nil {
		r.scr.status = r.screenStatusText()
	}
	r.drawBar()
	r.render()
	r.out.Flush()
}

// langSelectFlow 弹 ↑↓ 菜单选择界面语言（/lang 无参），不可用则退数字选择。
func (r *REPL) langSelectFlow() {
	cur := r.Sess.Lang()
	opts := []string{i18n.T("lang.item_zh"), i18n.T("lang.item_en")}
	curIdx := 0
	if cur == "en" {
		curIdx = 1
	}
	// 标出当前项。
	if curIdx == 0 {
		opts[0] = i18n.T("lang.cur_zh")
	} else {
		opts[1] = i18n.T("lang.cur_en")
	}

	if idx, ok := r.menu(i18n.Tf("lang.menu_title", cur), opts, curIdx); ok {
		if idx == 0 {
			r.applyLang("zh")
		} else {
			r.applyLang("en")
		}
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底：数字选择。
	fmt.Fprintf(r.out, "%s\n", i18n.Tf("msg.lang_current", cur))
	fmt.Fprintf(r.out, "1) %s\n", i18n.T("lang.item_zh"))
	fmt.Fprintf(r.out, "2) %s\n", i18n.T("lang.item_en"))
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("lang.pick_num")))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return
	}
	switch strings.TrimSpace(ans) {
	case "1":
		r.applyLang("zh")
	case "2":
		r.applyLang("en")
	}
}

// applyPojia 设置破甲并回显 + 刷新状态栏。
func (r *REPL) applyPojia(on bool) {
	r.Sess.SetPojia(on)
	fmt.Fprintf(r.out, "%s\n", i18n.Tf("msg.pojia_set", onOff(on)))
	r.syncBarStatic()
	if r.scr != nil {
		r.scr.status = r.screenStatusText()
	}
	r.out.Flush()
	r.render()
}

// modelSelectFlow 是 /model 无参时的交互流程：优先从当前供应商的本地缓存
// 读取模型列表（零延迟，不再每次阻塞请求网关）；缓存未命中或用户选择刷新时
// 才向网关拉取 `/models` 并更新缓存。
// 注意：这里不换供应商——换供应商是 /provider 的事。
func (r *REPL) modelSelectFlow(forceRefresh bool) {
	st := r.Sess.ModelStatus()

	// 未接线/无网关：没法拉列表，退回手输模型名。
	if st.BaseURL == "" {
		fmt.Fprintln(r.out, style.FG(style.Muted,
			"（当前供应商没有网关地址，改为手动输入模型名）"))
		m, err := r.askField("model（如 " + st.Model + "）")
		if err != nil || strings.TrimSpace(m) == "" {
			r.out.Flush()
			return
		}
		r.applyModel(strings.TrimSpace(m))
		return
	}

	var (
		models    []string
		err       error
		fromCache bool
	)
	if !forceRefresh {
		if cs, ok := r.Sess.(modelCacheSession); ok {
			if cached, hit := cs.CachedModels(st.Current); hit && len(cached) > 0 {
				models = cached
				fromCache = true
			}
		}
	}
	if !fromCache {
		// 拉当前供应商的模型列表（成功后后端自动写入本地缓存）。
		fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("model.fetching", st.BaseURL)))
		r.out.Flush()
		r.render()
		models, err = r.Sess.FetchModels(st.BaseURL, st.APIKey)
	}
	if err != nil || len(models) == 0 {
		r.emitln()
		if err != nil {
			r.emitf("%s\n", style.FG(style.Warn, i18n.Tf("model.fetch_failed", err.Error())))
		} else {
			r.emitf("%s\n", style.FG(style.Warn, i18n.T("model.empty_list")))
		}
		r.emitf("%s\n", style.FG(style.Muted, i18n.Tf("model.manual_input", st.Model)))
		r.render()
		m, ferr := r.askFieldDefault("model", st.Model)
		if ferr != nil || strings.TrimSpace(m) == "" {
			return
		}
		r.applyModel(strings.TrimSpace(m))
		return
	}

	// 当前模型排第一位方便看到，其余接上。
	var ordered []string
	seen := map[string]bool{}
	if st.Model != "" && containsStr(models, st.Model) {
		ordered = append(ordered, st.Model)
		seen[st.Model] = true
	}
	for _, m := range models {
		if !seen[m] {
			ordered = append(ordered, m)
			seen[m] = true
		}
	}

	opts := make([]string, 0, len(ordered)+1)
	curIdx := 0
	for i, m := range ordered {
		if m == st.Model {
			curIdx = i
			opts = append(opts, i18n.Tf("model.cur_mark", m))
		} else {
			opts = append(opts, fmt.Sprintf("  %-32s", m))
		}
	}
	refreshIdx := -1
	if fromCache {
		refreshIdx = len(opts)
		opts = append(opts, "  ↻ 刷新模型列表（重新从网关拉取）")
	}

	title := i18n.Tf("model.title", st.Current)
	if idx, ok := r.menu(title, opts, curIdx); ok {
		if refreshIdx >= 0 && idx == refreshIdx {
			r.modelSelectFlow(true)
			return
		}
		if idx < 0 || idx >= len(ordered) {
			return
		}
		r.applyModel(ordered[idx])
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底：数字选择。
	fmt.Fprintf(r.out, "%s\n",
		i18n.Tf("model.list_header", style.FG(style.Accent, st.Current), st.Model))
	for i, m := range ordered {
		line := fmt.Sprintf("%d) %s", i+1, m)
		if m == st.Model {
			fmt.Fprintln(r.out, style.FG(style.Accent, "* "+line))
		} else {
			fmt.Fprintln(r.out, "  "+line)
		}
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("model.pick_num", len(ordered))))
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
	if perr != nil || n < 1 || n > len(ordered) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
			i18n.Tf("model.invalid", ans, len(ordered))))
		r.out.Flush()
		return
	}
	r.applyModel(ordered[n-1])
}

// containsStr 判断切片是否含某元素。
func containsStr(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// applyModel 是切换模型的统一入口（带参 /model 与菜单选择都走这里）。
// 只换当前供应商的模型，不换供应商。
func (r *REPL) applyModel(model string) {
	if model == "" {
		return
	}
	before := r.Sess.ModelStatus()
	if err := r.Sess.SetModel(model); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("model.switch_failed", err.Error())))
		r.out.Flush()
		return
	}
	ns := r.Sess.ModelStatus()
	if before.Model == ns.Model {
		// 模型没变（用户重选当前模型）：后台照常探针刷新了上下文窗口，这里如实说明。
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
			i18n.Tf("model.same_ok", ns.Model)))
	} else {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
			i18n.Tf("model.switched", ns.Model, ns.Current)))
	}
	r.syncBarStatic()
	if r.scr != nil {
		r.scr.status = r.screenStatusText()
	}
	r.drawBar()
	r.out.Flush()
	r.render()
}

// modeSelectFlow 弹模式选择菜单：列出四个模式（plan/default/yolo/goal）+ 说明，
// 当前模式标 *。选中后调 applyMode 生效。对应 /mode 无参时的交互式选择。
func (r *REPL) modeSelectFlow() {
	cur := r.Sess.Mode()
	opts := make([]string, 0, len(modeChoices))
	curIdx := 0
	for i, m := range modeChoices {
		desc := modeDesc(m)
		if m == cur {
			curIdx = i
			opts = append(opts, fmt.Sprintf("* %-8s %s", m, desc))
		} else {
			opts = append(opts, fmt.Sprintf("  %-8s %s", m, desc))
		}
	}

	// 优先逐键 ↑↓ 菜单。
	if idx, ok := r.menu("选择模式（当前标 *，↑↓ 选择，Enter 确认）:", opts, curIdx); ok {
		if idx < 0 || idx >= len(modeChoices) {
			return
		}
		r.applyMode(modeChoices[idx], nil)
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底：整行模式 → 打印编号 + 数字选择。
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("msg.mode_now", cur)))
	for i, m := range modeChoices {
		line := fmt.Sprintf("%d) %s  %s", i+1, m, modeDesc(m))
		if m == cur {
			fmt.Fprintln(r.out, style.FG(style.Accent, "* "+line))
		} else {
			fmt.Fprintln(r.out, "  "+line)
		}
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("mode.pick_num", len(modeChoices))))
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
	if perr != nil || n < 1 || n > len(modeChoices) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
			i18n.Tf("mode.invalid", ans, len(modeChoices))))
		r.out.Flush()
		return
	}
	r.applyMode(modeChoices[n-1], nil)
}

// modeDesc 返回模式的一行说明（菜单/帮助共用）。
func modeDesc(m string) string {
	switch m {
	case "plan":
		return i18n.T("mode.desc.plan")
	case "default":
		return i18n.T("mode.desc.default")
	case "yolo":
		return i18n.T("mode.desc.yolo")
	case "goal":
		return i18n.T("mode.desc.goal")
	case "loop":
		return i18n.T("mode.desc.loop")
	default:
		return ""
	}
}

// thinkChoices 是 /think 的合法值（与 core.ThinkingLevels 保持单一来源，P2-01）。
var thinkChoices = core.ThinkingLevels

// isThinkLevel 判断是否为合法思考深度。
func isThinkLevel(s string) bool {
	return core.IsValidThinkingLevel(s)
}

// thinkDesc 返回思考深度的一行说明。
func thinkDesc(t string) string {
	switch t {
	case "off":
		return i18n.T("think.desc.off")
	case "low":
		return i18n.T("think.desc.low")
	case "medium":
		return i18n.T("think.desc.medium")
	case "high":
		return i18n.T("think.desc.high")
	case "max":
		return i18n.T("think.desc.max")
	default:
		return ""
	}
}

// applyThink 设置思考深度并回显。
func (r *REPL) applyThink(level string) {
	r.Sess.SetThinking(level)
	// 同步底栏显示。
	r.bar.Thinking = level
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		i18n.Tf("think.set", level, thinkDesc(level))))
	r.drawBar()
	r.out.Flush()
}

// thinkSelectFlow 是无参 /think 的交互菜单：列出 off/low/medium/high，
// 当前值标 *，↑↓ 选择（真终端），不可用时退回数字选择。
func (r *REPL) thinkSelectFlow() {
	cur := r.Sess.Thinking()
	opts := make([]string, 0, len(thinkChoices))
	curIdx := 0
	for i, t := range thinkChoices {
		desc := thinkDesc(t)
		if t == cur {
			curIdx = i
			opts = append(opts, fmt.Sprintf("* %-7s %s", t, desc))
		} else {
			opts = append(opts, fmt.Sprintf("  %-7s %s", t, desc))
		}
	}

	if idx, ok := r.menu(i18n.Tf("think.title", cur), opts, curIdx); ok {
		if idx < 0 || idx >= len(thinkChoices) {
			return
		}
		r.applyThink(thinkChoices[idx])
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底：整行模式 → 打印编号 + 数字选择。
	fmt.Fprintf(r.out, "%s\n", i18n.Tf("think.current", style.FG(style.Accent, curDisplayThinking(cur))))
	for i, t := range thinkChoices {
		line := fmt.Sprintf("%d) %s  %s", i+1, t, thinkDesc(t))
		if t == cur {
			fmt.Fprintln(r.out, style.FG(style.Accent, "* "+line))
		} else {
			fmt.Fprintln(r.out, "  "+line)
		}
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("think.pick_num", len(thinkChoices))))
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
	if perr != nil || n < 1 || n > len(thinkChoices) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
			i18n.Tf("think.invalid", ans, len(thinkChoices))))
		r.out.Flush()
		return
	}
	r.applyThink(thinkChoices[n-1])
}

// curDisplayThinking 把空值显示成 "off"（未设置等同关闭）。
func curDisplayThinking(s string) string {
	if s == "" {
		return "off"
	}
	return s
}

// sessionsSelectFlow 是 /sessions 的交互菜单：列出历史会话，选中后弹
// "恢复 / 删除 / 取消" 操作菜单（与 /provider 一致）。
func (r *REPL) sessionsSelectFlow() {
	list := r.Sess.Sessions()
	if len(list) == 0 {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.none")))
		return
	}

	opts := make([]string, 0, len(list))
	for _, s := range list {
		title := s.Title
		if title == "" {
			title = i18n.T("sess.untitled")
		}
		opts = append(opts, fmt.Sprintf("%-20s %s  %s  %s", s.ID, s.Updated, i18n.Tf("sess.turns", s.Turns), title))
	}

	fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.list_header")))
	fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.prefix_hint")))
	if idx, ok := r.menu(i18n.T("sess.select_title"), opts, 0); ok {
		if idx < 0 || idx >= len(list) {
			return
		}
		r.sessionActions(list, idx)
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底：整行模式 → 打印编号 + 数字选择。
	for i, s := range list {
		fmt.Fprintf(r.out, "  %d) %s  %s  %s  %s\n", i+1,
			style.FG(style.Accent, s.ID), style.FG(style.Muted, s.Updated),
			i18n.Tf("sess.turns", s.Turns), style.FG(style.Assistant, s.Title))
	}
	fmt.Fprint(r.out, style.FG(style.Muted,
		i18n.Tf("sess.pick_num", len(list))))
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
	if perr != nil || n < 1 || n > len(list) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
			i18n.Tf("sess.invalid", ans, len(list))))
		r.out.Flush()
		return
	}
	r.sessionActions(list, n-1)
}

// sessionActions 对选中的会话弹二级操作菜单：恢复 / 删除 / 取消。
func (r *REPL) sessionActions(list []SessionInfo, idx int) {
	if idx < 0 || idx >= len(list) {
		return
	}
	s := list[idx]
	opts := []string{
		i18n.T("sess.action_resume"),
		i18n.T("sess.action_delete"),
		i18n.T("sess.action_cancel"),
	}
	choice := -1
	if ci, ok := r.menu(i18n.Tf("sess.action_title", s.ID), opts, 0); ok {
		choice = ci
	} else {
		if r.menuCancelled {
			return
		}
		for i, o := range opts {
			fmt.Fprintf(r.out, "  %d) %s\n", i+1, o)
		}
		fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("sess.action_pick")))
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
				i18n.Tf("sess.invalid", ans, len(opts))))
			r.out.Flush()
			return
		}
		choice = n - 1
	}

	switch choice {
	case 0: // 恢复
		if err := r.Sess.Resume(s.ID); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("sess.resume_failed", err.Error())))
		} else {
			r.afterSessionLoad(i18n.Tf("sess.resumed", s.ID))
		}
	case 1: // 删除（二次确认）
		// 提示与输入同一行：readLineRaw 逐字符回显、不擦行，提示会自然保留。
		fmt.Fprint(r.out, i18n.Tf("sess.delete_confirm",
			style.FG(style.Accent, s.ID), s.Title))
		r.out.Flush()
		var ans string
		if err := r.readAnswer(&ans); err != nil || strings.TrimSpace(ans) != "yes" {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.cancelled")))
			r.out.Flush()
			return
		}
		deleted, err := r.Sess.DeleteSessions([]string{s.ID})
		if err != nil && len(deleted) == 0 {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("sess.delete_failed", err.Error())))
		} else if len(deleted) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.delete_none")))
		} else {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
				i18n.Tf("sess.deleted", strings.Join(deleted, ", "))))
		}
	default:
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("sess.cancelled")))
	}
	r.out.Flush()
}

// lastLimit 是 /last 默认列出的条数（用户要求：最近 5 次对话）。
const lastLimit = 5

// lastFlow 处理 /last：跨工作区列出最近有内容更新的会话，选中即切过去。
//
// 动机（用户 2026-12-01）：切回某个项目要 /cd <路径> 再 /resume <id>，两条命令
// 还得记住路径。这里把"最近 5 次对话 + 它们各自的工作目录"一次列出来，
// 选一个就同时完成工作区切换与会话恢复。
//
// 用法：
//
//	/last            列出最近 5 条，↑↓ 选、Enter 切换（整行终端退回编号选择）
//	/last <n>        直接切到第 n 条
//	/last <id前缀>   跨工作区按 id 前缀切换
func (r *REPL) lastFlow(arg string) {
	list, err := r.Sess.RecentSessions(lastLimit)
	if err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("last.list_failed", err.Error())))
		return
	}
	if len(list) == 0 {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("last.none")))
		return
	}

	// 带参：直接切（序号或 id 前缀）。
	if arg != "" {
		idx := -1
		if n, perr := strconv.Atoi(arg); perr == nil {
			if n >= 1 && n <= len(list) {
				idx = n - 1
			}
		} else {
			for i, s := range list {
				if strings.HasPrefix(s.ID, arg) {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
				i18n.Tf("last.invalid", arg, len(list))))
			return
		}
		r.switchToRecent(list[idx])
		return
	}

	// 无参：优先弹 ↑↓ 选择框（真终端）。
	//
	// 里程碑 216：选择框自己已经显示了"时间 / 轮次 / 工作目录 / 标题"，
	// 就**不再额外打印一份列表**——同样的内容显示两遍是纯噪声（用户实测反馈：
	// 上一版先打列表再弹框，屏幕上出现一份重复的水单）。
	opts := make([]string, 0, len(list))
	for i, s := range list {
		title := s.Title
		if title == "" {
			title = i18n.T("sess.untitled")
		}
		// 工作目录放最前：选会话主要就是按项目挑，长路径被截尾也比标题被截要轻。
		opts = append(opts, fmt.Sprintf("%d) %s  %s  %s  %s", i+1, s.Workspace,
			s.Updated, i18n.Tf("sess.turns", s.Turns), title))
	}
	if idx, ok := r.menuQuiet(i18n.T("last.select_title"), opts, 0); ok {
		if idx >= 0 && idx < len(list) {
			r.switchToRecent(list[idx])
		}
		return
	}
	if r.menuCancelled {
		return
	}

	// 兜底（整行/管道/拿不到逐键菜单）：这时才打印列表 + 编号选择。
	fmt.Fprintln(r.out, style.FG(style.Muted, i18n.Tf("last.list_header", len(list))))
	for i, s := range list {
		title := s.Title
		if title == "" {
			title = i18n.T("sess.untitled")
		}
		fmt.Fprintf(r.out, "  %d) %s  %s  %s\n       %s\n", i+1,
			style.FG(style.Muted, s.Updated),
			i18n.Tf("sess.turns", s.Turns),
			style.FG(style.Assistant, title),
			style.FG(style.Muted, s.Workspace))
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("sess.pick_num", len(list))))
	r.out.Flush()
	var ans string
	if aerr := r.readAnswer(&ans); aerr != nil {
		r.out.Flush()
		return
	}
	ans = strings.TrimSpace(ans)
	if ans == "" {
		return
	}
	n, perr := strconv.Atoi(ans)
	if perr != nil || n < 1 || n > len(list) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("sess.invalid", ans, len(list))))
		r.out.Flush()
		return
	}
	r.switchToRecent(list[n-1])
}

// switchToRecent 切到一个最近会话：工作区跟着一起切，之后继续写进同一个会话文件。
func (r *REPL) switchToRecent(s RecentSessionInfo) {
	if cur := r.Sess.SessionID(); cur != "" && cur == s.ID {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, i18n.Tf("last.current", s.ID)))
		return
	}
	from := r.Sess.WorkspaceInfo().Root
	if err := r.Sess.SwitchSession(s.Workspace, s.ID); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("last.switch_failed", err.Error())))
		return
	}
	// 切过去之后先把屏幕清空：屏幕上是**另一个会话/另一个项目**的输出，
	// 留着只会让人以为上下文还在。清完再从"切换结果"开始重新写。
	// 明确打出"工作区 A → B"：顶部的欢迎页是启动时画的，切完不会变，
	// 只报"已切换到会话"会让人以为工作区没换（用户实测反馈）。
	// 后面接该会话最近的对话回放（用户：先提示、再内容）。
	r.afterSessionLoad(i18n.Tf("last.switched", from, s.Workspace, s.ID, s.Turns))
}

// lastDialogLines 是切回会话后回放的对话条数（约等于最近 3 个来回）。
const lastDialogLines = 6

// printRecentDialog 打印当前会话最近的几条对话（/last 切换后回放）。
//
// 每条压成一行并截断：历史里可能夹着超长粘贴、多段代码，整段回放会把屏幕淹掉，
// 也会把"已切换"的提示顶出视野。
func (r *REPL) printRecentDialog() {
	lines := r.Sess.RecentDialog(lastDialogLines)
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("last.dialog_header")))
	for _, l := range lines {
		label := i18n.T("exp.user")
		color := style.User
		if l.Role == "assistant" {
			label = i18n.T("exp.assistant")
			color = style.Assistant
		}
		fmt.Fprintf(r.out, "  %s %s\n", style.FG(style.Muted, label+":"),
			style.FG(color, clipOneLine(l.Text, 200)))
	}
}

// sessionsDeleteFlow 处理 /sessions rm <id前缀...>：批量删除。
func (r *REPL) sessionsDeleteFlow(prefixes []string) {
	if len(prefixes) == 0 {
		fmt.Fprintln(r.out, style.FG(style.Error, i18n.T("sess.rm_usage")))
		return
	}
	deleted, err := r.Sess.DeleteSessions(prefixes)
	if err != nil && len(deleted) == 0 {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("sess.delete_failed", err.Error())))
		return
	}
	if len(deleted) == 0 {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
			i18n.Tf("sess.rm_none", strings.Join(prefixes, ", "))))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		i18n.Tf("sess.rm_done", len(deleted), strings.Join(deleted, ", "))))
	if err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Warn, i18n.Tf("sess.rm_partial", err.Error())))
	}
}

// handleProvider 分发 /provider 子命令：无参列表、add 新增、edit 编辑、
// disable/enable 启停、default 设默认、delete 删除。具体交互交给 providerActions
// 及各 *Flow 方法；实际读写配置通过 REPL 依赖的 Provider 回调（见 ProviderEntry 相关接口）。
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
		opts = append(opts, i18n.T("prov.add_item"))

		if len(list) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("prov.none")))
		} else {
			fmt.Fprintln(r.out, style.FG(style.Accent, i18n.T("prov.list_header")))
		}

		// 优先走逐键 ↑↓ 菜单。不可用则退回数字输入。
		if idx, ok := r.menu(i18n.T("prov.select_title"), opts, curIdx); ok {
			if idx == addIdx {
				r.providerAddFlow("") // 菜单新增：先问名字
				return
			}
			r.providerActions(list, idx)
			return
		}
		if r.menuCancelled {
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
		fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("prov.pick_num", len(opts))))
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
			fmt.Fprintln(r.out, i18n.T("prov.usage_add"))
			return
		}
		r.providerAddFlow(parts[2])

	case "rm", "remove", "del", "delete":
		if len(parts) < 3 {
			fmt.Fprintln(r.out, i18n.T("prov.usage_rm"))
			return
		}
		name := parts[2]
		if err := r.Sess.RemoveProvider(name); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("prov.remove_failed", err.Error())))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("prov.removed", name)))

	default:
		fmt.Fprintln(r.out, i18n.T("prov.usage"))
	}
}

// handleMCP 处理 /mcp 命令族（T4，docs/09 §5）。
//
//	/mcp                 列出全部 server 及状态（菜单可选 server 查看工具/开关）
//	/mcp list|status     同上，纯文本
//	/mcp tools [server]  列出已注册的 MCP 工具（可选只看某 server）
//	/mcp on|enable <s>   运行时连接并注册该 server 的工具
//	/mcp off|disable <s> 运行时断开并移除该 server 的工具
//
// 设计：开关走 Sess.MCPSetEnabled，内部重建会话让工具立即对下一轮生效。
func (r *REPL) handleMCP(cmd string, parts []string) {
	sub := ""
	if len(parts) > 1 {
		sub = strings.ToLower(parts[1])
	}
	switch sub {
	case "":
		// 无参：列出状态 + 弹菜单（选 server 看工具/开关）。空列表则提示。
		stats := r.Sess.MCPStatuses()
		if len(stats) == 0 {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("mcp.none_configured")))
			return
		}
		r.mcpSelectFlow(stats)

	case "list", "status", "ls":
		r.printMCPStatuses(r.Sess.MCPStatuses())

	case "tools", "tool":
		filter := ""
		if len(parts) > 2 {
			filter = parts[2]
		}
		r.printMCPTools(filter)

	case "on", "enable":
		if len(parts) < 3 {
			fmt.Fprintln(r.out, i18n.T("mcp.usage_on"))
			return
		}
		r.applyMCPEnabled(parts[2], true)

	case "off", "disable":
		if len(parts) < 3 {
			fmt.Fprintln(r.out, i18n.T("mcp.usage_off"))
			return
		}
		r.applyMCPEnabled(parts[2], false)

	default:
		fmt.Fprintln(r.out, i18n.T("mcp.usage"))
	}
}

// printMCPStatuses 打印全部 MCP server 状态（/mcp list）。
func (r *REPL) printMCPStatuses(stats []MCPStatus) {
	if len(stats) == 0 {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("mcp.none_configured")))
		return
	}
	fmt.Fprintln(r.out, style.FG(style.Accent, i18n.T("mcp.list_header")))
	for _, s := range stats {
		var state string
		switch {
		case s.Connected:
			state = style.FG(style.ToolDone, i18n.Tf("mcp.state_connected", s.ToolCount))
		case s.Error != "":
			state = style.FG(style.Error, i18n.Tf("mcp.state_failed", s.Error))
		default:
			state = style.FG(style.Muted, i18n.T("mcp.state_disabled"))
		}
		fmt.Fprintf(r.out, "  %-16s %s\n", s.Name, state)
	}
}

// printMCPTools 打印已注册的 MCP 工具（/mcp tools [server]）。
func (r *REPL) printMCPTools(filter string) {
	tools := r.Sess.MCPTools(filter)
	if len(tools) == 0 {
		if filter != "" {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.Tf("mcp.no_tools_for", filter)))
		} else {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("mcp.no_tools")))
		}
		return
	}
	fmt.Fprintln(r.out, style.FG(style.Accent, i18n.Tf("mcp.tools_header", len(tools))))
	for _, t := range tools {
		// token 估算 + 降级标记（T3）：被预算剪枝降级的工具显式标出，否则用户
		// 会疑惑"为什么这个工具的描述只剩一句话"。
		tag := ""
		if t.Tokens > 0 {
			tag = fmt.Sprintf("  ~%dtok", t.Tokens)
		}
		if t.Brief {
			tag += "  " + i18n.T("mcp.brief_tag")
		}
		fmt.Fprintf(r.out, "  %s%s\n", style.FG(style.User, t.Name), style.FG(style.Muted, tag))
		// 描述已由桥接层截断（descMax），这里原样展示。
		fmt.Fprintf(r.out, "      %s\n", style.FG(style.Muted, t.Description))
	}
}

// applyMCPEnabled 执行一次 /mcp on|off 并反馈结果。
func (r *REPL) applyMCPEnabled(name string, on bool) {
	if err := r.Sess.MCPSetEnabled(name, on); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("mcp.set_failed", err.Error())))
		return
	}
	if on {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("mcp.enabled", name)))
	} else {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("mcp.disabled", name)))
	}
	r.out.Flush()
}

// mcpSelectFlow 是 /mcp 无参时的交互菜单：列 server，选中后弹二级操作
// （查看工具 / 连接或断开）。整行模式退化为数字选择，与 /provider 同套。
func (r *REPL) mcpSelectFlow(stats []MCPStatus) {
	opts := make([]string, len(stats))
	for i, s := range stats {
		mark := "  "
		st := i18n.T("mcp.state_disabled")
		if s.Connected {
			mark = "* "
			st = i18n.Tf("mcp.state_connected", s.ToolCount)
		} else if s.Error != "" {
			st = i18n.T("mcp.state_failed_short")
		}
		opts[i] = fmt.Sprintf("%s%-16s %s", mark, s.Name, st)
	}
	if idx, ok := r.menu(i18n.T("mcp.select_title"), opts, 0); ok {
		r.mcpActions(stats[idx])
		return
	}
	if r.menuCancelled {
		return
	}
	// 兜底：数字选择。
	r.printMCPStatuses(stats)
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("mcp.pick_num", len(stats))))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return
	}
	ans = strings.TrimSpace(ans)
	if ans == "" {
		return
	}
	n, err := strconv.Atoi(ans)
	if err != nil || n < 1 || n > len(stats) {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("mcp.cancelled")))
		return
	}
	r.mcpActions(stats[n-1])
}

// mcpActions 对一个选中的 server 弹二级操作菜单。
func (r *REPL) mcpActions(s MCPStatus) {
	var opts []string
	opts = append(opts, i18n.T("mcp.act_view_tools"))
	if s.Connected {
		opts = append(opts, i18n.T("mcp.act_disable"))
	} else {
		opts = append(opts, i18n.T("mcp.act_enable"))
	}
	if idx, ok := r.menu(i18n.Tf("mcp.act_title", s.Name), opts, 0); ok {
		r.applyMCPAction(s, idx)
		return
	}
	if r.menuCancelled {
		return
	}
	// 兜底：数字选择。
	for i, o := range opts {
		fmt.Fprintf(r.out, "%d) %s\n", i+1, o)
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("mcp.pick_num2")))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return
	}
	if n, err := strconv.Atoi(strings.TrimSpace(ans)); err == nil && n >= 1 && n <= len(opts) {
		r.applyMCPAction(s, n-1)
	}
}

// applyMCPAction 执行二级菜单的选择：0=查看工具，1=连接/断开。
func (r *REPL) applyMCPAction(s MCPStatus, idx int) {
	if idx == 0 {
		r.printMCPTools(s.Name)
		return
	}
	r.applyMCPEnabled(s.Name, !s.Connected)
}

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
		labels = append(labels, i18n.T("op.action_switch"))
		actions = append(actions, "switch")
	}
	// "设为默认"：写配置文件 default_provider，下次启动也用它，并立即切换。
	labels = append(labels, i18n.T("op.action_default"))
	actions = append(actions, "default")
	// 禁用/启用
	if p.Disabled {
		labels = append(labels, i18n.T("op.action_enable"))
		actions = append(actions, "enable")
	} else {
		labels = append(labels, i18n.T("op.action_disable"))
		actions = append(actions, "disable")
	}
	labels = append(labels, i18n.T("op.action_edit"))
	actions = append(actions, "edit")
	labels = append(labels, i18n.T("op.action_delete"))
	actions = append(actions, "delete")
	labels = append(labels, i18n.T("op.action_cancel"))
	actions = append(actions, "cancel")

	title := i18n.Tf("op.title", p.Name)

	// 优先 ↑↓ 菜单；否则数字。
	chosen := -1
	if i, ok := r.menu(title, labels, 0); ok {
		chosen = i
	} else {
		if r.menuCancelled {
			return
		}
		for i, l := range labels {
			fmt.Fprintf(r.out, "%d) %s\n", i+1, l)
		}
		fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("prov.select_action")))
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
				i18n.Tf("op.invalid", ans, len(labels))))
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
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("op.set_default_failed", err.Error())))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("op.set_default", p.Name)))
	case "enable":
		if err := r.Sess.SetProviderDisabled(p.Name, false); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("op.enable_failed", err.Error())))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("op.enabled", p.Name)))
	case "disable":
		if err := r.Sess.SetProviderDisabled(p.Name, true); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("op.disable_failed", err.Error())))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("op.disabled", p.Name)))
	case "edit":
		r.providerEditFlow(p)
	case "delete":
		// 删除需二次确认。
		fmt.Fprint(r.out, style.FG(style.Warn, i18n.Tf("op.delete_confirm", p.Name)))
		r.out.Flush()
		var ans string
		if err := r.readAnswer(&ans); err != nil || strings.TrimSpace(strings.ToLower(ans)) != "yes" {
			fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("op.cancelled")))
			r.out.Flush()
			return
		}
		if err := r.Sess.RemoveProvider(p.Name); err != nil {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("op.delete_failed", err.Error())))
			return
		}
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent, i18n.Tf("op.deleted", p.Name)))
	}
}

// switchProviderByName 按名字切换（供二级菜单用）。
func (r *REPL) switchProviderByName(name string, isCurrent bool) {
	if isCurrent {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
			i18n.Tf("op.already_current", name)))
		return
	}
	if err := r.Sess.SwitchModel(name); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("op.switch_failed", err.Error())))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		i18n.Tf("op.switched", name)))
}

// providerEditFlow 编辑一个已有 provider：逐项问，空回车保持原值。
func (r *REPL) providerEditFlow(p ProviderEntry) {
	fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("pe.keep_hint")))
	e := ProviderEntry{}
	// 顺序：base_url → api_key → 拉模型列表选。拉模型需要 base_url + key 就绪，
	// 所以 key 必须在拉列表之前问（里程碑 201 修正：之前先拉模型、key 还没确认，流程错）。
	if v, err := r.askFieldDefault("base_url", p.BaseURL); err != nil {
		r.providerAbort(err)
		return
	} else if v != p.BaseURL {
		e.BaseURL = v // 只有真改了才记
	}

	// key：允许改明文 / 改环境变量 / 保持。
	curKeyHint := i18n.T("pe.key_unset")
	if p.HasKey {
		curKeyHint = i18n.T("pe.key_set")
	}
	kv, err := r.askField(i18n.Tf("pe.key_prompt", curKeyHint))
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

	// model：用（可能新改的）base_url + 新 key 拉网关模型列表，↑↓ 选；首项保持当前值。
	modelBase := p.BaseURL
	if e.BaseURL != "" {
		modelBase = e.BaseURL
	}
	modelKey := p.APIKey
	modelKeyEnv := p.KeyEnv
	if e.APIKey != "" {
		modelKey = e.APIKey
	}
	if e.KeyEnv != "" {
		modelKeyEnv = e.KeyEnv
		modelKey = "" // 用环境变量取值
	}
	if v, err := r.chooseModelEdit(modelBase, modelKey, modelKeyEnv, p.Model); err != nil {
		r.providerAbort(err)
		return
	} else if v != p.Model {
		e.Model = v // 只有真改了才记，避免"未修改"误判
	}

	// 设置完成后，探测所选模型的上下文窗口并自动写入 config（context_window）。
	// 这样底栏 ctx 占比用的是真实上限，而不是硬编码 64000。
	// 探不到（网关不提供 / 网络问题）就留空，保持原配置，绝不报错中断。
	finalModel := p.Model
	if e.Model != "" {
		finalModel = e.Model
	}
	if cs := r.probeContextSize(modelBase, modelKey, modelKeyEnv, finalModel); cs > 0 {
		e.ContextSize = cs
	}

	if e.BaseURL == "" && e.Model == "" && e.APIKey == "" && e.KeyEnv == "" && e.ContextSize == 0 {
		fmt.Fprintln(r.out, style.FG(style.Muted, i18n.T("pe.no_change")))
		return
	}
	if err := r.Sess.UpdateProvider(p.Name, e); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("pe.save_failed", err.Error())))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		i18n.Tf("pe.updated", p.Name)))
}

// probeContextSize 探测指定模型的上下文窗口大小（>0 表示拿到）。
// 网关不提供 / 网络失败 / 模型不在列表里都返回 0，调用方据此保持原配置。
func (r *REPL) probeContextSize(baseURL, apiKey, keyEnv, model string) int {
	if baseURL == "" || model == "" {
		return 0
	}
	if apiKey == "" && keyEnv != "" {
		apiKey = os.Getenv(keyEnv)
	}
	caps, err := r.Sess.FetchModelCaps(baseURL, apiKey)
	if err != nil {
		return 0
	}
	for _, c := range caps {
		if c.ID == model && c.ContextLimit > 0 {
			return c.ContextLimit
		}
	}
	return 0
}

// askFieldDefault 提示输入，空值返回空串（表示保持原值）。
func (r *REPL) askFieldDefault(label, cur string) (string, error) {
	// 备用屏模式：用输入弹窗，把 label 与输入装在一起（里程碑 200）。
	if r.scr != nil {
		def := cur
		s, ok := r.readPrompt(i18n.T("pe.field_title"), i18n.Tf("pe.field_cur", label, cur), def, isSecretField(label))
		if !ok {
			return "", fmt.Errorf("%s", i18n.T("pe.cancelled"))
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return cur, nil // 空值保持原值
		}
		return s, nil
	}
	fmt.Fprintf(r.out, "%s [%s]: ", style.FG(style.Muted, label), cur)
	r.out.Flush()
	var s string
	if err := r.readAnswer(&s); err != nil {
		return "", err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return cur, nil // 空值保持原值（与备用屏弹窗分支一致）
	}
	return s, nil
}

// isSecretField 判断字段是否敏感（api key 类），弹窗用掩码显示。
func isSecretField(label string) bool {
	l := strings.ToLower(label)
	return strings.Contains(l, "key") || strings.Contains(l, "token") || strings.Contains(l, "secret")
}

// switchProviderAt 切换到 list[idx] 指定的 provider 并打印结果。
func (r *REPL) switchProviderAt(list []ProviderEntry, idx int) {
	if idx < 0 || idx >= len(list) {
		return
	}
	target := list[idx].Name
	if list[idx].Current {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted,
			i18n.Tf("pf.already_current", target)))
		return
	}
	if err := r.Sess.SwitchModel(target); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("pf.switch_failed", err.Error())))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		i18n.Tf("pf.switched", target)))
}

// providerAddFlow 交互式新增一个 provider（/provider add 与菜单"新增"共用）。
// name 为空时先追问名字（菜单进入时走这条）。
func (r *REPL) providerAddFlow(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		var err error
		if name, err = r.askField(i18n.T("pa.name_prompt")); err != nil {
			r.providerAbort(err)
			return
		}
		name = strings.TrimSpace(name)
	}
	if name == "" {
		fmt.Fprintln(r.out, style.FG(style.Error, i18n.T("pa.name_empty")))
		return
	}
	// 若已存在，提示将覆盖。
	for _, p := range r.Sess.ProviderList() {
		if p.Name == name {
			fmt.Fprintf(r.out, "%s\n", style.FG(style.Warn, i18n.Tf("pa.overwrite", name)))
		}
	}
	e := ProviderEntry{Name: name}
	var err error
	// 顺序：base_url → key → 拉模型列表选 → 保存。
	if e.BaseURL, err = r.askField(i18n.T("pa.baseurl_prompt")); err != nil {
		r.providerAbort(err)
		return
	}
	if strings.TrimSpace(e.BaseURL) == "" {
		fmt.Fprintln(r.out, style.FG(style.Error, i18n.T("pa.baseurl_empty")))
		return
	}
	keyInput, err := r.askField(i18n.T("pa.key_prompt"))
	if err != nil {
		r.providerAbort(err)
		return
	}
	keyInput = strings.TrimSpace(keyInput)
	switch {
	case keyInput == "":
		fmt.Fprintln(r.out, style.FG(style.Error, i18n.T("pa.key_empty")))
		return
	case strings.HasPrefix(keyInput, "@"):
		e.KeyEnv = strings.TrimPrefix(keyInput, "@")
	default:
		e.APIKey = keyInput
	}
	// 拉模型列表让人选（不再手打模型名）。
	e.Model = r.chooseModel(e.BaseURL, e.APIKey, e.KeyEnv)
	if strings.TrimSpace(e.Model) == "" {
		fmt.Fprintln(r.out, style.FG(style.Error, i18n.T("pa.model_empty")))
		return
	}
	// 探针：取所选模型的上下文窗口并一并保存，避免底栏/预算又用默认值
	// （里程碑 222；以前只有编辑 provider 时探，新增时漏了）。
	// 探不到就留 0（未知），不影响新增。
	if cs := r.probeContextSize(e.BaseURL, e.APIKey, e.KeyEnv, e.Model); cs > 0 {
		e.ContextSize = cs
	}
	if err := r.Sess.AddProvider(e); err != nil {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("pa.add_failed", err.Error())))
		return
	}
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Accent,
		i18n.Tf("pa.added", name, e.Model, name)))
}

// chooseModelEdit 是编辑 provider 时选 model 的流程：拉取网关模型列表让 ↑↓ 选，
// 列表首项固定为"保持当前值"。拉取失败则退回手输（可回车保持当前值）。
func (r *REPL) chooseModelEdit(baseURL, apiKey, keyEnv, cur string) (string, error) {
	if apiKey == "" && keyEnv != "" {
		apiKey = os.Getenv(keyEnv)
	}
	keepLabel := i18n.Tf("cm.keep_label", cur)
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.T("cm.fetching")))
	r.out.Flush()
	r.render() // 备用屏下立即刷出提示，否则用户干等看不到
	models, err := r.Sess.FetchModels(baseURL, apiKey)
	if err != nil || len(models) == 0 {
		// 拉取失败：明确告知原因，再退回手输（回车保持原值）。
		r.emitln()
		if err != nil {
			r.emitf("%s\n", style.FG(style.Warn, i18n.Tf("cm.fetch_failed", err.Error())))
		}
		r.emitf("%s\n", style.FG(style.Muted, i18n.T("cm.fallback_keep")))
		r.render()
		return r.askFieldDefault("model", cur)
	}
	// 首项"保持当前值" + 模型列表。
	opts := make([]string, 0, len(models)+1)
	opts = append(opts, keepLabel)
	// 当前模型排到第 2 位（方便看到），其余顺序接上。
	var ordered []string
	for _, m := range models {
		if m == cur {
			ordered = append(ordered, m)
		}
	}
	for _, m := range models {
		if m != cur {
			ordered = append(ordered, m)
		}
	}
	opts = append(opts, ordered...)

	if idx, ok := r.menu(i18n.T("cm.keep_title"), opts, 0); ok {
		if idx == 0 {
			return cur, nil
		}
		return ordered[idx-1], nil
	}
	if r.menuCancelled {
		return cur, nil // 取消 = 保持当前模型
	}
	// 菜单不可用：数字兜底。
	for i, o := range opts {
		fmt.Fprintf(r.out, "%d) %s\n", i+1, o)
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("cm.keep_pick", len(opts))))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return "", err
	}
	ans = strings.TrimSpace(ans)
	if ans == "" || ans == "1" {
		return cur, nil
	}
	n, perr := strconv.Atoi(ans)
	if perr != nil || n < 1 || n > len(opts) {
		return "", fmt.Errorf("%s", i18n.Tf("cm.invalid", ans))
	}
	if n == 1 {
		return cur, nil
	}
	return ordered[n-2], nil
}

// chooseModel 拉取网关模型列表让人选；拉取失败则退回手输。
// apiKey 可能为空（用环境变量），此时拉列表可能鉴权失败，也回退手输。
func (r *REPL) chooseModel(baseURL, apiKey, keyEnv string) string {
	// 若 key 来自环境变量，取出实际值用于拉列表。
	if apiKey == "" && keyEnv != "" {
		apiKey = os.Getenv(keyEnv)
	}
	r.emitf("%s\n", style.FG(style.Muted, i18n.T("cm.fetching")))
	r.render() // 备用屏下立即刷出提示，避免干等看不到
	models, err := r.Sess.FetchModels(baseURL, apiKey)
	if err != nil || len(models) == 0 {
		if err != nil {
			r.emitf("%s\n", style.FG(style.Warn, i18n.Tf("cm.fetch_failed", err.Error())))
		}
		r.emitf("%s\n", style.FG(style.Muted, i18n.T("cm.fallback_add")))
		r.render()
		m, ferr := r.askField(i18n.T("cm.model_prompt"))
		if ferr != nil {
			return ""
		}
		return strings.TrimSpace(m)
	}
	r.emitf("%s\n", style.FG(style.Muted, i18n.Tf("cm.fetched", len(models))))
	r.render()

	// 优先 ↑↓ 菜单；不可用则数字选择；再不行手输。
	if idx, ok := r.menu(i18n.T("cm.select_title"), models, 0); ok {
		return models[idx]
	}
	if r.menuCancelled {
		return ""
	}
	for i, m := range models {
		fmt.Fprintf(r.out, "%d) %s\n", i+1, m)
	}
	fmt.Fprint(r.out, style.FG(style.Muted, i18n.Tf("cm.pick_num", len(models))))
	r.out.Flush()
	var ans string
	if err := r.readAnswer(&ans); err != nil {
		return ""
	}
	ans = strings.TrimSpace(ans)
	if ans == "" {
		m, ferr := r.askField(i18n.T("cm.model_prompt"))
		if ferr != nil {
			return ""
		}
		return strings.TrimSpace(m)
	}
	n, perr := strconv.Atoi(ans)
	if perr != nil || n < 1 || n > len(models) {
		fmt.Fprintf(r.out, "%s\n", style.FG(style.Error,
			i18n.Tf("cm.invalid_n", ans, len(models))))
		return ""
	}
	return models[n-1]
}

// askField 打印提示并读取一行输入。
func (r *REPL) askField(label string) (string, error) {
	// 备用屏模式：输入弹窗（里程碑 200）。
	if r.scr != nil {
		s, ok := r.readPrompt(i18n.T("pa.input_title"), label, "", isSecretField(label))
		if !ok {
			return "", fmt.Errorf("%s", i18n.T("pe.cancelled"))
		}
		return strings.TrimSpace(s), nil
	}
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
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Error, i18n.Tf("pf.abort", err.Error())))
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
	fmt.Fprintf(r.out, "%s\n", style.FG(style.Muted, i18n.Tf("pf.match_header", name)))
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

// helpText 生成 /help 文本：从 commandRegistry（命令的唯一事实源）派生，
// 按当前 i18n 语言取每条命令的说明，避免"命令加了但 help 忘了更新"。
//
// 里程碑 214：别名不再参与前缀联想（见 commandSuggestions），但仍然能精确
// 敲（/q、/exit、/h）。所以这里把别名挂在对应命令后面，保证"能用"的命令
// 在帮助里看得见，不会变成只有内部人才知道的暗号。
func helpText() string {
	// 从命令注册表派生（单一事实源），按当前语言取说明。
	var b strings.Builder
	b.WriteString(i18n.T("help.header"))
	b.WriteString("\n")
	for _, c := range commandRegistry {
		b.WriteString("  ")
		fmt.Fprintf(&b, "%-32s %s", c.Name, c.help())
		if len(c.Aliases) > 0 {
			b.WriteString(" ")
			b.WriteString(i18n.Tf("help.alias", strings.Join(c.Aliases, " ")))
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(i18n.T("help.usage"))
	b.WriteString("\n")
	return b.String()
}

// onOff 返回**本地化**的开/关字样（走 i18n）。用于给人看的消息里。
func onOff(b bool) string {
	if b {
		return i18n.T("msg.on")
	}
	return i18n.T("msg.off")
}

// boolToOnOff 返回**固定的** "on"/"off"（不本地化）。用于状态栏等要求稳定字样的地方。
func boolToOnOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// normalizeSlashCommand 把行首的全角斜杠规范成 ASCII "/"（里程碑 210）。
//
// 中文输入法下很容易打出 "／export"（U+FF0F）。这类行以前会被当成普通消息发给
// 模型，模型再用 Bash/Write 去"帮忙导出"——于是弹出权限确认框（用户实测
// "导出提示需要权限"）。命令就是命令，在判断之前先规范化；只动行首，正文里的
// 全角斜杠保持原样。
func normalizeSlashCommand(s string) string {
	if strings.HasPrefix(s, "／") {
		return "/" + strings.TrimPrefix(s, "／")
	}
	return s
}

// clipRunes 按字符（rune）截断到最多 n 个字符，超长追加 "…"。与 cmd/happy.clip 同义，
// 放在 tui 包内以免跨包依赖；按 rune 切避免中文被切半。
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// readAnswer 读取一行确认输入。
func (r *REPL) readAnswer(out *string) error {
	// 里程碑 219：上一条菜单被 Esc/Ctrl+C 取消 → 本次命令已作罢，
	// 绝不能再读一行（否则用户接着敲的 /quit 会被当成这里的答案）。
	if r.menuCancelled {
		r.menuCancelled = false
		return fmt.Errorf("已取消")
	}
	// 备用屏模式：输入同步到 scr.input 并整屏重绘（里程碑 199）。
	// readLineKeys 会直接写 os.Stdout、绕过备用屏渲染，故这里单独处理。
	if r.scr != nil {
		line, ok := r.readLineAlt(context.Background())
		if !ok {
			return fmt.Errorf("已取消")
		}
		*out = strings.TrimSpace(line)
		return nil
	}
	// 里程碑 195：真终端下走逐键读取，避免 bufio 行读在中文输入法组合态下
	// 卡死（回车被 IME 吃掉、Ctrl+C 无效）。管道/测试环境仍用 bufio（可自动化测试）。
	if r.interactive && isInteractiveInput() {
		line, ok := r.readLineRaw()
		if !ok {
			return fmt.Errorf("已取消")
		}
		*out = strings.TrimSpace(line)
		return nil
	}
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

// modeChoices 是 /mode 交互菜单展示的三模式预设（plan | build | loop）。
var modeChoices = []string{"plan", "build", "loop"}

// modeAllChoices 包含新三模式与旧五模式兼容别名，供 /mode <prefix> 展开使用。
var modeAllChoices = []string{"plan", "build", "loop", "default", "yolo", "goal"}

// permChoices 是 /perm 的合法参数（操作范围与审批策略）。
var permChoices = []string{"workspace", "global", "ask", "auto"}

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
func (r *REPL) emitStopReason(fin *core.TurnResult) {
	if fin == nil {
		return
	}
	switch fin.Reason {
	case "", "completed":
		// 正常结束
	case "max-turns":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.maxturn")))
	case "no-progress":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.noprogress")))
	case "canceled":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.cancelled")))
	case "aborted":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.userabort")))
	case "blocked":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.blocked")))
	case "goal-timeout":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.goaltime")))
	case "loop-timeout":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.looptime")))
	case "check-timeout":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.checktime")))
	case "turn-timeout":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.turnlong")))
	case "budget-exceeded":
		final := ""
		if fin.Final != "" {
			final = " " + fin.Final
		}
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.budget")+final))
	case "content-filter":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.filter")))
	case "incomplete-stop":
		r.emitln(style.FG(style.Warn, i18n.T("ev.stop.incomplete")))
	case "error":
		if fin.Final != "" {
			r.emitf("\n%s\n", style.FG(style.Warn, i18n.T("ev.partial")))
		}
		r.emitf("\n%s\n", style.FG(style.Error, i18n.Tf("ev.error", fin.Err)))
	}
}

func (r *REPL) showRunNotice(res core.TurnResult) {
	if res.Reason != "" && res.Reason != "completed" && res.Reason != r.lastFinishedReason {
		r.emitStopReason(&res)
	}
	idx := strings.Index(res.Final, core.BashChangeHeader)
	if idx < 0 {
		return
	}
	// 只补打追加的那段（正文已经由 sink 流式渲染过了）
	fmt.Fprint(r.out, style.FG(style.Warn, res.Final[idx:]))
	fmt.Fprintln(r.out)
	r.out.Flush()
}
