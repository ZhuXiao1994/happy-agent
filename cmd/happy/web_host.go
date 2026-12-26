package main

// Web 宿主入口与路由总表（docs/design/20-gui-options.md 阶段 1）：
// `happy --web` 启动本地 HTTP 服务 + 浏览器前端。
//
// 文件分工：
//   - web_host.go      宿主结构、路由总表、安全中间件、状态快照与 HTTP 工具
//   - web_sse.go       SSE 事件总线、增量合并、吞吐率(tok/s)与 core.Event 翻译
//   - web_rounds.go    轮次级上下文管理、发送/停止/历史/压缩/撤销/导出
//   - web_providers.go 供应商与模型缓存、对话配置(mode/think/lang/pojia/boundary)、通知、MCP
//   - web_projects.go  项目树、跨项目会话、项目/会话回收站、工作区浏览、文件上传
//   - web_approval.go  perm.Approver 实现与前端权限确认队列

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"happy-agent/internal/core"
	"happy-agent/internal/notify"
)

//go:embed webui
var webUIFS embed.FS

func init() {
	// Windows 注册表常缺失 .mjs / .woff2 映射，显式注册确保 ES Module 与字体不被拦。
	_ = mime.AddExtensionType(".js", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".woff2", "font/woff2")
}

const webCSPHeader = "default-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data: https:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'"

const (
	webClientBuf      = 2048     // 单个 SSE 客户端的事件缓冲；满了断开让它重连重放
	webTurnBufMax     = 4000     // 当前轮事件缓冲上限（重连重放用；文本增量会合并）
	webToolContentMax = 64 << 10 // 推给前端的工具输出上限（大内容不进 DOM，§6.1-4）
	webUploadMax      = 64 << 20 // 单次上传总量上限
	webUploadFileMax  = 20 << 20 // 单文件上限（与 /upload 一致）
	webPingInterval   = 20 * time.Second
)

// webHost 持有 Web 宿主的全部运行时状态。
type webHost struct {
	live *liveSession

	baseCtx context.Context
	quit    chan struct{}
	quitMu  sync.Once

	mu             sync.Mutex
	clients        map[*webClient]struct{}
	webNotifyReady bool // 是否有活跃浏览器客户端已授权 Notification API（用于自动去重）
	turnBuf        []webEvent
	running        bool
	pending        map[string]*webApproval
	order          []string // pending 的插入顺序
	seq            int64
	lastUser       string

	// 速度测量（扣除工具执行耗时后的模型输出吞吐 tok/s）
	tokPerSec     float64
	stepStart     time.Time
	toolActive    int
	toolSpanStart time.Time
	turnToolDur   time.Duration

	// 提示词缓存命中率（实时最近一步 + 本轮累计；-1 表示无样本）
	cacheHitPct     int
	lastCacheRead   int
	lastInputTokens int
	turnInputTokens int
	turnCacheRead   int

	// 轮次级上下文控制（Web 专有；TUI 恒默认参与，不受影响）
	roundsSynced      bool
	baseMsgs          []core.Message // 首条真实用户消息之前的合成消息（如 /compact 摘要）
	pendingAttachMsgs []core.Message // 已 /upload 但尚未发出下一轮提问的附件消息
	rounds            []*webRound
	roundSeq          int64

	// OS 进程完整性与工作区可写性探针缓存（key = root + "|" + allowProbe）
	envProbeKey   string
	envProbeCache EnvWriteStatus
}

func newWebHost(live *liveSession) *webHost {
	return &webHost{
		live:        live,
		baseCtx:     context.Background(),
		quit:        make(chan struct{}),
		clients:     map[*webClient]struct{}{},
		pending:     map[string]*webApproval{},
		cacheHitPct: -1,
	}
}

// Shutdown 请求退出 Serve（幂等）。
func (h *webHost) Shutdown() { h.quitMu.Do(func() { close(h.quit) }) }

// homeDir 优先从当前 store.Dir 反推数据根（兼容测试隔离目录），兜底用全局 happyHome()。
func (h *webHost) homeDir() string {
	h.live.mu.Lock()
	st := h.live.store
	h.live.mu.Unlock()
	if st != nil && st.Dir != "" {
		return filepath.Dir(filepath.Dir(st.Dir))
	}
	return happyHome()
}

func (h *webHost) isRunning() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running
}

// ───────────────────────── 状态快照 ─────────────────────────

type webState struct {
	Version         string                `json:"version"`
	Workspace       string                `json:"workspace"`
	WorkspaceName   string                `json:"workspaceName"`
	Branch          string                `json:"branch"`
	Provider        string                `json:"provider"`
	Model           string                `json:"model"`
	Providers       []string              `json:"providers"`
	Mode            string                `json:"mode"`
	Approval        string                `json:"approval"`
	SavedApproval   string                `json:"savedApproval"`
	LegacyGoal      bool                  `json:"legacyGoal,omitempty"`
	Boundary        string                `json:"boundary"`
	GrantedDirs     []string              `json:"grantedDirs"`
	Thinking        string                `json:"thinking"`
	Lang            string                `json:"lang"`
	Pojia           bool                  `json:"pojia"`
	Notify          notify.Settings       `json:"notify"`
	Goal            string                `json:"goal"`
	LoopRounds      int                   `json:"loopRounds"`
	LoopFocus       string                `json:"loopFocus"`
	LoopCheck       string                `json:"loopCheck"`
	Usage           core.TaskUsageSummary `json:"usage"`
	Running         bool                  `json:"running"`
	SessionFile     string                `json:"sessionFile"`
	ContextTokens   int                   `json:"contextTokens"`
	ContextSize     int                   `json:"contextSize"`
	TokPerSec       float64               `json:"tokPerSec"`
	CacheHitPct     int                   `json:"cacheHitPct"`
	LastCacheRead   int                   `json:"lastCacheRead"`
	LastInputTokens int                   `json:"lastInputTokens"`
	Turns           int                   `json:"turns"`
	Steps           int                   `json:"steps"`
	TTFTms          int64                 `json:"ttftMs"`
	ModelMs         int64                 `json:"modelMs"`
	ToolMs          int64                 `json:"toolMs"`
	SnapshotErr     string                `json:"snapshotErr,omitempty"`
	RecordErr       string                `json:"recordErr,omitempty"`
	UsageErr        string                `json:"usageErr,omitempty"`
	EvidenceErr     string                `json:"evidenceErr,omitempty"`
	CheckpointErr   string                `json:"checkpointErr,omitempty"`
	EnvWrite        EnvWriteStatus        `json:"envWrite"`
}

func (h *webHost) state() webState {
	l := h.live
	ms := l.ModelStatus()
	ws := l.WorkspaceInfo()
	st := l.SessionStats()
	h.mu.Lock()
	running := h.running
	tps := h.tokPerSec
	lastPct := h.cacheHitPct
	lastCacheRead := h.lastCacheRead
	lastIn := h.lastInputTokens
	h.mu.Unlock()
	s := webState{
		Version:         strings.TrimSpace(buildVersion),
		Workspace:       ws.Root,
		WorkspaceName:   ws.Name,
		Provider:        ms.Current,
		Model:           ms.Model,
		Providers:       ms.Choices,
		Mode:            l.CanonicalMode(),
		Approval:        string(l.ApprovalLevel()),
		SavedApproval:   string(l.SavedApprovalLevel()),
		LegacyGoal:      l.LegacyGoal(),
		Boundary:        l.Boundary(),
		GrantedDirs:     nonNil(l.GrantedDirs()),
		Thinking:        l.Thinking(),
		Lang:            l.Lang(),
		Pojia:           l.Pojia(),
		Notify:          l.NotifySettings(),
		Goal:            l.GoalObjective(),
		LoopRounds:      l.LoopRounds(),
		LoopFocus:       l.LoopFocus(),
		LoopCheck:       l.LoopCheckCmd(),
		Usage:           l.UsageSummary(),
		Running:         running,
		SessionFile:     h.currentSessionFile(),
		ContextTokens:   l.ContextTokens(),
		ContextSize:     ms.ContextSize,
		TokPerSec:       tps,
		LastCacheRead:   lastCacheRead,
		LastInputTokens: lastIn,
		Turns:           st.Turns,
		Steps:           st.Steps,
		ModelMs:         st.ModelDur.Milliseconds(),
		ToolMs:          st.ToolDur.Milliseconds(),
	}
	if lastPct >= 0 {
		s.CacheHitPct = lastPct
	} else if s.Usage.InputTokens > 0 {
		s.CacheHitPct = core.CacheHitPercent(s.Usage.InputTokens, s.Usage.CacheReadTokens)
	} else {
		s.CacheHitPct = -1
	}
	if st.TTFTSeen {
		s.TTFTms = st.TTFT.Milliseconds()
	}
	if s.Workspace != "" {
		s.Branch = gitBranch(s.Workspace)
	}
	if err := l.SnapshotError(); err != nil {
		s.SnapshotErr = err.Error()
	}
	if err := l.RecordError(); err != nil {
		s.RecordErr = err.Error()
	}
	if err := l.UsageError(); err != nil {
		s.UsageErr = err.Error()
	}
	if err := l.EvidenceError(); err != nil {
		s.EvidenceErr = err.Error()
	}
	if err := l.CheckpointError(); err != nil {
		s.CheckpointErr = err.Error()
	}
	allowProbe := s.Mode != "plan"
	probeKey := s.Workspace + "|" + strconv.FormatBool(allowProbe)
	h.mu.Lock()
	cached := h.envProbeKey == probeKey
	envSt := h.envProbeCache
	h.mu.Unlock()
	if !cached {
		envSt = inspectEnvWriteStatus(s.Workspace, allowProbe)
		h.mu.Lock()
		h.envProbeKey = probeKey
		h.envProbeCache = envSt
		h.mu.Unlock()
	}
	s.EnvWrite = envSt
	return s
}

func (h *webHost) currentSessionFile() string {
	h.live.mu.Lock()
	defer h.live.mu.Unlock()
	if h.live.writer == nil {
		return ""
	}
	return h.live.writer.ID()
}

func (h *webHost) pushState() {
	b, err := json.Marshal(h.state())
	if err != nil {
		return
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	h.publish(webEvent{"state", m})
}

func (h *webHost) toast(level, text string) {
	h.publish(webEvent{"toast", map[string]any{"level": level, "text": text}})
}

// ───────────────────────── HTTP 路由与中间件 ─────────────────────────

func (h *webHost) handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webUIFS, "webui")
	fileServer := http.FileServer(http.FS(static))

	mux.HandleFunc("GET /{$}", h.handleIndex)
	mux.Handle("GET /md-test.html", fileServer)
	mux.Handle("GET /assets/", fileServer)
	mux.Handle("GET /vendor/", fileServer)

	mux.HandleFunc("GET /api/events", h.auth(h.handleEvents))
	mux.HandleFunc("GET /api/state", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, h.state())
	}))
	mux.HandleFunc("GET /api/history", h.auth(h.handleHistory))
	mux.HandleFunc("POST /api/send", h.auth(h.handleSend))
	mux.HandleFunc("POST /api/context", h.auth(h.idle(h.handleRoundContext)))
	mux.HandleFunc("POST /api/cancel", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"canceled": h.live.CancelTurn()})
	}))
	mux.HandleFunc("POST /api/approve", h.auth(h.handleApprove))

	mux.HandleFunc("POST /api/mode", h.auth(h.idle(h.handleMode)))
	mux.HandleFunc("POST /api/think", h.auth(h.handleThink))
	mux.HandleFunc("POST /api/lang", h.auth(h.handleLang))
	mux.HandleFunc("POST /api/notify", h.auth(h.handleNotify))
	mux.HandleFunc("POST /api/notify/test", h.auth(h.handleNotifyTest))
	mux.HandleFunc("POST /api/notify/client", h.auth(h.handleNotifyClient))
	mux.HandleFunc("POST /api/pojia", h.auth(h.idle(h.handlePojia)))
	mux.HandleFunc("POST /api/boundary", h.auth(h.idle(h.handleBoundary)))
	mux.HandleFunc("POST /api/approval", h.auth(h.idle(h.handleApproval)))

	mux.HandleFunc("GET /api/providers", h.auth(h.handleProviders))
	mux.HandleFunc("POST /api/provider", h.auth(h.idle(h.handleProvider)))
	mux.HandleFunc("POST /api/providers/add", h.auth(h.idle(h.handleProviderAdd)))
	mux.HandleFunc("POST /api/providers/update", h.auth(h.idle(h.handleProviderUpdate)))
	mux.HandleFunc("POST /api/providers/delete", h.auth(h.idle(h.handleProviderDelete)))
	mux.HandleFunc("POST /api/providers/disable", h.auth(h.idle(h.handleProviderDisable)))
	mux.HandleFunc("POST /api/providers/default", h.auth(h.idle(h.handleProviderDefault)))
	mux.HandleFunc("POST /api/providers/models", h.auth(h.handleProviderModels))
	mux.HandleFunc("GET /api/models", h.auth(h.handleModels))
	mux.HandleFunc("POST /api/model", h.auth(h.idle(h.handleModel)))
	mux.HandleFunc("GET /api/roles", h.auth(h.handleRoles))
	mux.HandleFunc("POST /api/roles", h.auth(h.idle(h.handleRoleSave)))
	mux.HandleFunc("GET /api/usage", h.auth(h.handleUsage))
	mux.HandleFunc("GET /api/checkpoint", h.auth(h.handleCheckpointGet))
	mux.HandleFunc("POST /api/checkpoint/resume", h.auth(h.idle(h.handleCheckpointResume)))

	mux.HandleFunc("GET /api/projects", h.auth(h.handleProjects))
	mux.HandleFunc("POST /api/project/new", h.auth(h.idle(h.handleProjectNew)))
	mux.HandleFunc("POST /api/project/delete", h.auth(h.idle(h.handleProjectDelete)))
	mux.HandleFunc("POST /api/session/switch", h.auth(h.idle(h.handleSessionSwitch)))

	mux.HandleFunc("GET /api/sessions", h.auth(h.handleSessions))
	mux.HandleFunc("POST /api/resume", h.auth(h.idle(h.handleResume)))
	mux.HandleFunc("POST /api/new", h.auth(h.idle(h.handleNew)))
	mux.HandleFunc("POST /api/sessions/delete", h.auth(h.idle(h.handleDeleteSession)))

	mux.HandleFunc("GET /api/trash", h.auth(h.handleTrashList))
	mux.HandleFunc("POST /api/trash/restore", h.auth(h.idle(h.handleTrashRestore)))
	mux.HandleFunc("POST /api/trash/purge", h.auth(h.idle(h.handleTrashPurge)))
	mux.HandleFunc("POST /api/trash/empty", h.auth(h.idle(h.handleTrashEmpty)))

	mux.HandleFunc("GET /api/workspaces", h.auth(h.handleWorkspaces))
	mux.HandleFunc("POST /api/workspace", h.auth(h.idle(h.handleWorkspace)))

	mux.HandleFunc("POST /api/undo", h.auth(h.idle(h.handleUndo)))
	mux.HandleFunc("POST /api/compact", h.auth(h.idle(h.handleCompact)))
	mux.HandleFunc("GET /api/changes", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"items": nonNil(h.live.PendingChanges())})
	}))
	mux.HandleFunc("GET /api/mcp", h.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"items": nonNil(h.live.MCPStatuses())})
	}))
	mux.HandleFunc("POST /api/mcp", h.auth(h.idle(h.handleMCP)))
	mux.HandleFunc("POST /api/upload", h.auth(h.idle(h.handleUpload)))
	mux.HandleFunc("GET /api/export", h.auth(h.handleExport))
	return h.guardHost(mux)
}

// guardHost 只接受回环 Host 头，挡住 DNS rebinding。
func (h *webHost) guardHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if hh, _, err := net.SplitHostPort(host); err == nil {
			host = hh
		}
		host = strings.Trim(host, "[]")
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", webCSPHeader)
		next.ServeHTTP(w, r)
	})
}

// auth 仅对非 GET 请求校验同源，防止外部网页跨站调用本地接口；本地直连无需令牌或登录。
func (h *webHost) auth(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			if o := r.Header.Get("Origin"); o != "" && !strings.HasSuffix(o, "://"+r.Host) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "非法来源"})
				return
			}
		}
		fn(w, r)
	}
}

func (h *webHost) idle(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.isRunning() {
			writeJSON(w, http.StatusConflict, map[string]any{"error": errWebBusy.Error()})
			return
		}
		fn(w, r)
	}
}

func (h *webHost) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := webUIFS.ReadFile("webui/index.html")
	if err != nil {
		http.Error(w, "前端资源缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// ───────────────────────── HTTP 工具与启动循环 ─────────────────────────

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误: " + err.Error()})
		return false
	}
	return true
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func isPortLiteral(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	p, err := strconv.Atoi(s)
	return err == nil && p >= 0 && p <= 65535
}

func parseWebPort(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 0 || p > 65535 {
		return 0, fmt.Errorf("--web 只接受端口号（0~65535），例如 --web=7788；收到 %q", s)
	}
	return p, nil
}

func (h *webHost) Serve(ctx context.Context, port int, openBrowserFlag bool) error {
	h.baseCtx = ctx
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("无法监听 127.0.0.1:%d: %w", port, err)
	}
	url := "http://" + ln.Addr().String() + "/"
	srv := &http.Server{Handler: h.handler(), ReadHeaderTimeout: 10 * time.Second}

	fmt.Fprintf(os.Stderr, "\n  happy Web 已启动\n\n     %s\n\n  在浏览器中打开上面的链接即可使用。Ctrl+C 取消当前任务，连按两次退出。\n\n", url)
	if openBrowserFlag {
		if err := openBrowser(url); err != nil {
			fmt.Fprintf(os.Stderr, "  （自动打开浏览器失败：%v，请手动复制链接）\n", err)
		}
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
	case <-h.quit:
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	h.Shutdown()
	_ = h.live.CancelTurn()
	sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	return nil
}
