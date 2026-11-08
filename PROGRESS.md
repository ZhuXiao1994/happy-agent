# 实现进展

## 里程碑 1 · 第 2 周结束 —— 已达成

目标：CLI 骨架 + 配置 + provider（SSE 流式）+ agent 主循环 + Read/Glob/Grep + 极简 TUI，
能对一个仓库流式提问并回答，core 单测覆盖消息序列与终止条件。

### 已实现

| 包 | 内容 |
|---|---|
| `cmd/happy` | 参数解析（`--mode` / `--root` / `--last` 占位 / `--dump-config` / `--help` / `--version`）、组装、单次任务与 REPL 两种入口 |
| `internal/core` | 消息模型、History（token 估算）、主循环 `loop.go`（256 行）、终止条件 T1/T3/T9/T2、无进展探测、Event 流 |
| `internal/llm` | Provider 接口、Delta 聚合 `Collect`、`AsModel` 适配器 |
| `internal/llm/openai` | OpenAI 兼容 SSE 流式客户端，工具调用增量拼装 |
| `internal/llm/fake` | 脚本化 provider（测试用，无网络） |
| `internal/tools` | Tool 接口、Registry（含只读子集）、Read / Glob（支持 `**`）/ Grep（优先 ripgrep）、统一截断、panic 隔离 |
| `internal/config` | 极简 TOML 解析、四级合并（默认→全局→项目→环境）、未知键报错 |
| `internal/prompt` | system prompt 槽位组装（env / workflow / git / 项目约定文件） |
| `internal/tui` | 极简流式 REPL |

### 验证证据

- `go build ./...` 通过；`go vet ./...` 干净
- 单测全绿：core 9 项（含消息序列、T3 上限、T9 无进展、取消、工具失败仍产结果、plan 只读工具集、流错误）、
  tools 6 项、config 3 项、openai SSE 5 项（含工具参数分块拼装、错误帧、401、取消）
- E2E：真实二进制 → 本地 mock SSE → 工具调用 Grep → 流式最终答案（`go test -tags e2e ./cmd/happy`）
- 架构红线：`go list -deps ./internal/core` 不含 tui/cmd/config
- `loop.go` 256 行（约束 < 500）

### 已知缺口（后续里程碑）

- 会话持久化与 `--last` 尚未实现（当前提示"后续里程碑"）
- 写工具 Edit / Write / Bash 与权限系统未实现（第 3 周）
- 完整 TUI（viewport / 卡片 / 权限弹窗 / 绿色主题 / 欢迎页）未实现
- repo map、上下文压缩、subagent（第 4 周）
- 破甲栈、MCP（第 5 周）
- 四个运行模式目前只有 `plan`（工具集过滤）与传递 `mode` 字段；`yolo` / `goal` 行为待第 6 周
