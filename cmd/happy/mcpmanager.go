package main

import (
	"context"
	"fmt"
	"os"
	"sort"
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
	// descMax 是单条工具描述截断长度（docs/09 §5）。
	descMax int
	// verbose 控制启动期日志。
	verbose bool
}

// newMCPManager 从配置构造管理器。**不自动连接**——由调用方按需 ConnectEnabled。
func newMCPManager(cfgs []config.MCPServerConfig, descMax int, verbose bool) *mcpManager {
	if descMax <= 0 {
		descMax = 400
	}
	m := &mcpManager{
		clients:       map[string]*mcp.Client{},
		connErrs:      map[string]error{},
		toolsByServer: map[string][]tools.Tool{},
		descMax:       descMax,
		verbose:       verbose,
	}
	for _, sc := range cfgs {
		m.servers = append(m.servers, mcp.Server{
			Name: sc.Name, Command: sc.Command, Args: sc.Args, Env: sc.Env,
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

// Tools 返回当前所有已连接 server 的工具（按 server 名字排序，保证稳定）。
func (m *mcpManager) Tools() []tools.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.toolsByServer))
	for n := range m.toolsByServer {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []tools.Tool
	for _, n := range names {
		out = append(out, m.toolsByServer[n]...)
	}
	return out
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
func (m *mcpManager) ToolInfos(serverFilter string) []tui.MCPToolInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.toolsByServer))
	for n := range m.toolsByServer {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []tui.MCPToolInfo
	for _, n := range names {
		if serverFilter != "" && n != serverFilter {
			continue
		}
		for _, t := range m.toolsByServer[n] {
			desc := t.Describe()
			out = append(out, tui.MCPToolInfo{Server: n, Name: t.Name(), Description: desc})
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
