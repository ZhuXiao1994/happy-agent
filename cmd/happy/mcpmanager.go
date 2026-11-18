package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"happy-agent/internal/config"
	"happy-agent/internal/mcp"
	"happy-agent/internal/tools"
	"happy-agent/internal/tui"
)

// mcpManager 是 MCP server 的运行时管理器（docs/09 §2/§4，T4 /mcp 命令族）。
//
// 职责：
//   - 持有全部已配置的 MCP server（保持配置顺序）；
//   - 维护"当前已连接"的 client 集合，以及每个 server 的连接错误；
//   - 提供运行时开关（/mcp on|off <name>）：连接/断开 + 从工具注册表增删对应工具；
//   - 汇总所有已连接 server 的工具（供 buildWorkspace 重建注册表时取用）。
//
// 为什么需要它：启动时是"一次性连接所有 enabled server"，但 /mcp 要求运行时可开关。
// 把连接状态收敛到这个对象里，buildWorkspace 每次重建都从 mgr.Tools() 取当前真实工具，
// 与工作区切换（T5）自然复用同一套"重建注册表"逻辑。
type mcpManager struct {
	mu sync.Mutex
	// servers 是按配置顺序保存的 server 定义（含未连接的）。
	servers []mcp.Server
	// clients 是当前已连接的 server：name -> client。
	clients map[string]*mcp.Client
	// connErrs 记录每个 server 最近一次连接失败的原因（连接成功则清除）。
	connErrs map[string]error
	// toolsByServer 缓存每个已连接 server 的工具（桥接后的 tools.Tool）。
	toolsByServer map[string][]tools.Tool
	// budgetInfos 记录最近一次预算剪枝结果（每工具估算 token + 是否降级），
	// 供 /mcp tools 展示"总预算 / 已用 / 降级数"诊断（docs/09 §5）。
	budgetInfos []mcp.ToolBudgetInfo
	// descMax 是单条工具描述截断长度（docs/09 §5）。
	descMax int
	// budget 是所有 MCP 工具描述 + schema 的估算 token 总预算（docs/09 §5，默认 4000）。
	budget int
	// userText 是用户最近一条消息（近似"被提及过的工具"判定依据，docs/09 §5）。
	// 由 SetUserText 在每轮请求前更新；空则所有工具都按未提及处理。
	userText string
	// verbose 控制启动期日志。
	verbose bool
}

// newMCPManager 从配置构造管理器。**不自动连接**——由调用方按需 ConnectEnabled。
// budget 为 MCP 工具描述总量预算（≤0 用默认 4000）。
func newMCPManager(cfgs []config.MCPServerConfig, descMax, budget int, verbose bool) *mcpManager {
	if descMax <= 0 {
		descMax = 400
	}
	if budget <= 0 {
		budget = 4000
	}
	m := &mcpManager{
		clients:       map[string]*mcp.Client{},
		connErrs:      map[string]error{},
		toolsByServer: map[string][]tools.Tool{},
		descMax:       descMax,
		budget:        budget,
		verbose:       verbose,
	}
	for _, sc := range cfgs {
		m.servers = append(m.servers, mcp.Server{
			Name: sc.Name, Command: sc.Command, Args: sc.Args, Env: sc.Env,
			URL: sc.URL, Headers: sc.Headers,
			Prefix: sc.Prefix, Enabled: sc.Enabled,
		})
	}
	return m
}

// findServer 返回指定名字的 server 定义。
func (m *mcpManager) findServer(name string) (mcp.Server, bool) {
	for _, s := range m.servers {
		if s.Name == name {
			return s, true
		}
	}
	return mcp.Server{}, false
}

// ConnectEnabled 连接配置里所有 enabled 且尚未连接的 server（启动时调用）。
// 单个 server 起不来不拖垮主程序（docs/09 §2）。
func (m *mcpManager) ConnectEnabled(ctx context.Context) {
	m.mu.Lock()
	var toConnect []mcp.Server
	for _, s := range m.servers {
		if s.Enabled {
			if _, ok := m.clients[s.Name]; !ok {
				toConnect = append(toConnect, s)
			}
		}
	}
	m.mu.Unlock()
	for _, s := range toConnect {
		if err := m.connect(ctx, s); err != nil {
			// 启动期连接失败只记录、不阻断（可在 /mcp 里看到并重试）。
			if m.verbose {
				fmt.Fprintf(os.Stderr, "[mcp] %s 启动失败: %v\n", s.Name, err)
			}
		}
	}
}

// Connect 运行时连接一个 server（/mcp on）。已连接则返回错误。
func (m *mcpManager) Connect(ctx context.Context, name string) error {
	s, ok := m.findServer(name)
	if !ok {
		return fmt.Errorf("没有名为 %q 的 MCP server", name)
	}
	m.mu.Lock()
	_, connected := m.clients[name]
	m.mu.Unlock()
	if connected {
		return fmt.Errorf("server %q 已经连接", name)
	}
	return m.connect(ctx, s)
}

// connect 真正建立连接并缓存工具（内部用，不加"是否已连接"判断）。
func (m *mcpManager) connect(ctx context.Context, s mcp.Server) error {
	client, err := mcp.Connect(ctx, s)
	if err != nil {
		m.mu.Lock()
		m.connErrs[s.Name] = err
		m.mu.Unlock()
		return err
	}
	bridge := mcp.NewBridge(client, s.Prefix, m.descMax)
	tls := bridge.Tools()
	m.mu.Lock()
	m.clients[s.Name] = client
	m.toolsByServer[s.Name] = tls
	delete(m.connErrs, s.Name)
	m.mu.Unlock()
	if m.verbose {
		fmt.Fprintf(os.Stderr, "[mcp] %s 已连接，注册 %d 个工具\n", s.Name, len(tls))
	}
	return nil
}

// Disconnect 运行时断开一个 server（/mcp off），并移除其工具缓存。
func (m *mcpManager) Disconnect(name string) error {
	m.mu.Lock()
	client, ok := m.clients[name]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("server %q 未连接", name)
	}
	_ = client.Close()
	m.mu.Lock()
	delete(m.clients, name)
	delete(m.toolsByServer, name)
	delete(m.connErrs, name)
	m.mu.Unlock()
	return nil
}

// Tools 返回当前所有已连接 server 的工具（按 server 名字排序，保证稳定），
// 并施加**全局描述总量预算**（docs/09 §5 / T3）：超预算时把未被提及的工具降级为 brief。
//
// 注意：每次调用都会按当前 userText 重新剪枝并更新 budgetInfos。buildWorkspace 每次
// 重建注册表都会取一次 Tools()，所以预算结果会随用户消息刷新而更新。
func (m *mcpManager) Tools() []tools.Tool {
	m.mu.Lock()
	names := make([]string, 0, len(m.toolsByServer))
	for n := range m.toolsByServer {
		names = append(names, n)
	}
	sort.Strings(names)
	var all []tools.Tool
	for _, n := range names {
		all = append(all, m.toolsByServer[n]...)
	}
	userText := m.userText
	budget := m.budget
	m.mu.Unlock()

	kept, infos := mcp.BudgetTools(all, budget, userText)

	m.mu.Lock()
	m.budgetInfos = infos
	m.mu.Unlock()
	return kept
}

// SetUserText 记录用户最近一条消息，作为"被提及工具"的判定依据（docs/09 §5）。
// 在下一次 Tools()（即下一次注册表重建）时生效。
func (m *mcpManager) SetUserText(text string) {
	m.mu.Lock()
	m.userText = text
	m.mu.Unlock()
}

// BudgetInfos 返回最近一次预算剪枝的每工具快照（供 /mcp tools 诊断）。
func (m *mcpManager) BudgetInfos() []mcp.ToolBudgetInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]mcp.ToolBudgetInfo, len(m.budgetInfos))
	copy(out, m.budgetInfos)
	return out
}

// Budget 返回配置的总描述预算（token）。
func (m *mcpManager) Budget() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.budget
}

// Status 返回全部 server 的状态快照（供 `/mcp` 列表展示）。
func (m *mcpManager) Status() []tui.MCPStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]tui.MCPStatus, 0, len(m.servers))
	for _, s := range m.servers {
		st := tui.MCPStatus{Name: s.Name, Configured: true}
		if _, ok := m.clients[s.Name]; ok {
			st.Connected = true
			st.ToolCount = len(m.toolsByServer[s.Name])
		}
		if e, ok := m.connErrs[s.Name]; ok {
			st.Error = e.Error()
		}
		out = append(out, st)
	}
	return out
}

// ToolInfos 返回当前已注册的 MCP 工具清单（供 `/mcp tools` 展示）。
// serverFilter 非空时只返回该 server 的工具。
// 描述取工具当前实际 Describe()（已反映预算剪枝后的 brief 状态），并附估算 token 与降级标记。
func (m *mcpManager) ToolInfos(serverFilter string) []tui.MCPToolInfo {
	m.mu.Lock()
	names := make([]string, 0, len(m.toolsByServer))
	for n := range m.toolsByServer {
		names = append(names, n)
	}
	sort.Strings(names)
	// 建 (server, origName) -> budgetInfo 索引，用于附带 token / brief。
	idx := map[string]mcp.ToolBudgetInfo{}
	for _, bi := range m.budgetInfos {
		idx[bi.Server+"\x00"+bi.Name] = bi
	}
	var out []tui.MCPToolInfo
	for _, n := range names {
		if serverFilter != "" && n != serverFilter {
			continue
		}
		for _, t := range m.toolsByServer[n] {
			desc := t.Describe()
			info := tui.MCPToolInfo{Server: n, Name: t.Name(), Description: desc}
			// 用包装名 <prefix>__<orig> 反查预算信息：这里用 Description 的前缀判断降级。
			if strings.Contains(desc, "·精简]") {
				info.Brief = true
			}
			out = append(out, info)
		}
	}
	m.mu.Unlock()

	// 附带 token：按 (server, 从包装名解析出的原始名) 匹配 budgetInfo。
	for i := range out {
		orig := out[i].Name
		if sep := strings.LastIndex(orig, "__"); sep >= 0 {
			orig = orig[sep+2:]
		}
		if bi, ok := idx[out[i].Server+"\x00"+orig]; ok {
			out[i].Tokens = bi.Tokens
			out[i].Brief = out[i].Brief || bi.Brief
		}
	}
	return out
}

// Close 断开所有连接（程序退出时调用）。
func (m *mcpManager) Close() {
	m.mu.Lock()
	clients := make([]*mcp.Client, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.clients = map[string]*mcp.Client{}
	m.toolsByServer = map[string][]tools.Tool{}
	m.mu.Unlock()
	for _, c := range clients {
		_ = c.Close()
	}
}
