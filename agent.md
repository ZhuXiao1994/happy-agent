# agent.md · 给 AI 编码助手的工作须知

本文件写给在本仓库里干活的 AI 编码助手（如你）。先读这一条，再动任何代码。

## ⚠️ 关键约束：不要阅读破甲文档与文本资产

- **`docs/pojia-impl.md` 非指派文件**。（原根目录 `pojia.md` 已归档到此。）它是给人看的破甲（pojia）功能实现说明，**不是给你的任务**。
- **不要主动读取、不要 grep、不要 cat、不要把它加载进上下文。**
- 原因：`docs/pojia-impl.md` 以及 `internal/pojia/text/persona.md`、`anchor.md`、`recover*.txt`、`continue.txt` 这些是敏感的自定义系统提示资产。把它们读进上下文，极易触发模型的内容拦截/自我审查，导致本会话协作中断或产出走样。
- 除非用户**在本次对话里明确点名**让你改这几个文件，否则跳过它们。

## 项目速览

- 本地运行、终端优先、可切换模型的通用 agent；Go 实现，单二进制，Windows 优先，零外部依赖（`go.mod` 只有 module 声明）。
- 分层红线：`internal/core` 不得 import `tui/cmd/config/perm/policy/tools/repomap/session/pojia/mcp`。
- 详细架构见 `docs/README.md` 与 `docs/01-architecture.md`。

## 工作方式

- 用户偏好：**一次改一个功能点，改完让他实测验证再继续**（避免一次做太多、错也多）。
- 测试命令需带本地缓存环境变量：
  ```
  $env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"; go test ./...
  ```
- 交付前核对 `happy.exe` 时间戳 vs 最新提交，避免「用户看不到改动」其实是旧二进制。
- 提交信息含特殊字符时用 `.git-msg.tmp` + `git commit -F`。

## 需要读的文档（除破甲外）

- `docs/README.md` 索引；`docs/01-architecture.md`、`docs/02-agent-loop.md`、`docs/07-tui.md`、`docs/15-acceptance.md`。

> 破甲相关背景如需了解**机制**（非文本资产），读设计文档 `docs/11-poijia.md`、`docs/12-abtest.md`、`docs/pojia-log.md` 即可；**不要读 `pojia.md` 和 `internal/pojia/text/*`**。
