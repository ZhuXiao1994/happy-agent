# happy-agent 使用手册

> 本手册面向日常使用者，说明**怎么配置、按什么场景选模式、怎么安全授权、如何查看/恢复任务，以及 CLI / TUI / Web 三端真实能力与边界**。
>
> - 快速安装与构建命令见 [`build-artifacts.md`](build-artifacts.md)（唯一构建与发版命令源）
> - 模式状态机、完整 6 行权限矩阵与 PassGate 技术规范见 [`design/24-modes-reference.md`](design/24-modes-reference.md)
> - 当前版本基准与已知限制见 [`status.md`](status.md)

---

## 1. 配置与优先级

配置文件二选一或同时使用，完整可取消注释模板见 [`../config.example.toml`](../config.example.toml)：

- **全局配置**：`~/.happy/config.toml`（Windows 为 `C:\Users\<你>\.happy\config.toml`）
- **项目配置**：`<工作区>/.happy/settings.toml`（仅对该工作区生效）

> 数据根目录固定为 `~/.happy`（不再读取 `HAPPY_HOME` 环境变量）。配置文件拼错键名会在启动时立即报错并给出行号。

### 配置合并优先级（后者覆盖前者）

1. 内置默认值（`mode = "build"`、`approval = "ask"`、`boundary = "workspace"`、`modes.loop.max_rounds = 5`、`modes.loop.max_minutes = 20`；注意：未显式指定 `approval` 时，直接以 `--mode loop` 启动仍兼容默认 `auto` 批准档位）
2. 全局 `~/.happy/config.toml`
3. 项目 `<工作区>/.happy/settings.toml`
4. 环境变量：
   - 供应商与模型：`HAPPY_PROVIDER`、`HAPPY_MODEL`、`HAPPY_BASE_URL`、`HAPPY_API_KEY`
   - 运行模式与审批：`HAPPY_MODE`、`HAPPY_APPROVAL`
   - 通知与日志/语言：`HAPPY_NOTIFY_ENABLED`、`HAPPY_NOTIFY_CHANNEL`、`HAPPY_NOTIFY_MIN_SECONDS`、`HAPPY_LANG`、`HAPPY_LOG`
5. 命令行参数（`--mode`、`--approval`、`--boundary`、`--provider`、`--workspace`、`--check` 等）

验证配置与环境是否就绪：

```powershell
happy --dump-config
happy --doctor
```

### 常用配置片段

```toml
default_provider = "deepseek"
mode = "build"      # plan | build | loop（兼容旧别名 default / yolo / goal）
approval = "ask"    # ask | auto | read-only（不建议把 full 写入持久配置）

[providers.deepseek]
kind = "openai"
base_url = "https://api.deepseek.com/v1"
model = "deepseek-chat"
api_key_env = "DEEPSEEK_API_KEY"
# 可选：用于真实费用估算（不填则账单标 cost_known=false，不伪造 0 费用）
# price_in_per_m = 0
# price_out_per_m = 0
# price_cache_read_per_m = 0

[modes.loop]
max_rounds = 5      # 默认 5，上限 20
max_minutes = 20

[limits]
max_turns = 200
max_output = 8192
max_budget_usd = 0  # 0 = 不限制

# 可选：按角色分派模型（main / explore / summarizer / judge）
# [roles.judge]
# provider = "deepseek"
# model = "deepseek-chat"
# thinking = "medium"
```

> **旧别名兼容**：`default → build + ask`、`yolo` / `--yolo → build + auto`、`goal → legacy loop`（保留原 `self`/`check` 语义，不静默强加 Judge）。新脚本请统一使用 `--mode` 与 `--approval`。

---

## 2. 常见真实使用场景

### 场景 A：学习与技术调研（如学习 Java / RAG）
1. **调研与出计划**：用 `plan` 模式（强制只读，0 弹窗），让模型阅读资料、梳理概念、输出学习路线，不会改动任何文件。
   ```powershell
   happy --workspace "C:\path\to\study-notes" --mode plan
   ```
2. **动手写练习**：切到 `build` 模式（`workspace` + `ask` 或确认目录安全后用 `auto`），在允许的工作目录构建可运行 demo。`build` 是单次执行，**0 次额外 Judge 调用**，速度快、省 token。

### 场景 B：日常修复与常规开发
- 推荐组合：**`build` + `workspace` + `ask`**（高频改文件时可切 `auto`）；**不要把 `full` 当作日常默认**。
- 改完后可手动运行测试、用 `/diff` 看改动，不满意用 `/undo` 回滚（注意：`/undo` 仅回滚 `Edit`/`Write` 改动，不回滚 `Bash` 改动）。
- 注意：`build` 结束仅代表模型自然完成（`VerifyNone`），**不应把普通 `build` 成功当作 `loop` 证据级 `PASS`**。

### 场景 C：生产交付级验证迭代（`loop` + `--check`）
- 推荐组合：**`loop` + `workspace` + 显式 `--approval` + 明确的程序化验收命令**。
- **务必指定目标项目工作区**：先在普通终端运行 `pwsh -File tools/install-local.ps1` 将 `happy` 安装到 `PATH`，执行业务任务时传 `--workspace "目标项目目录"`（或先 `cd` 到目标项目目录），避免误在 `happy-agent` 仓库根目录运行。
- **关键做法**：把真实可执行的验证命令**同时写进任务验收描述和 `--check` 参数**，并显式指定 `--approval` 与 `--verbose`（用于确认最终 `验证状态=PASS`）：
  ```powershell
  # Go 项目示例（明确工作区与审批档位，加 --verbose 输出最终验证状态）
  happy --workspace "C:\path\to\your-go-repo" --mode loop --approval auto --verbose --check "go test ./..." "修复并发回归问题；验收：go test ./... 全部通过"

  # Java (Maven) 项目示例
  happy --workspace "C:\path\to\your-java-repo" --mode loop --approval auto --verbose --check "mvn test" "补齐权限校验单测；验收：mvn test 全部通过"
  ```
- **Web 端配置 Check 的操作路径**：在 `happy --web` 页面底部输入栏点击 **`Loop`** 切到 Loop 模式 → 点击紧邻右侧出现的轮数按钮（默认显示 **`×5`**）展开配置浮层 → 在 **「客观校验命令（可选 · check+judge）」** 输入框填入命令（如 `go test ./...` 或 `mvn test`）→ 点击右侧 **「应用」**（同一浮层上方可切换 `×3 / ×5 / ×8` 或填 `1–20` 点 **「应用」** 调整后续新任务的最大轮数）。
- **不要指望泛化自然语言自动识别非 Go 项目的全量测试范围**：如果任务只写“跑完所有测试”却没有给出具体命令，对 Go 项目 PassGate 会强制校验是否覆盖 `./...`；对非 Go 命令无法证明全量覆盖时，PassGate 会诚实降级为 **`UNKNOWN`** 而非假绿 `PASS`。
- 验收流程：**Check 失败先回退主模型修复（本轮不调 Judge），Check 通过后才调只读 Judge 核对需求、约束与测试改动审计**。

### 场景 D：非代码任务 / 方案与文档打磨
- 使用 `loop` 且不配置 `--check`：主模型产出初稿后，独立只读 Judge 核对实质缺陷（`issues:`）与可选润色（`optional:`）。
- 必达项全部满足且仅剩 `optional:` 建议时会立即提前收敛；通过后明确标记为 **`review-only`（审查通过，未运行程序化检查）**，与程序化测试通过明确区分。

---

## 3. 权限、目录授权与安全边界

> 完整 6 行决策矩阵与代码实现细节见 [`design/24-modes-reference.md`](design/24-modes-reference.md#2-正交权限矩阵ask--auto--global--plan)，此处只讲日常怎么按、边界在哪。

- **模式与权限正交**：`plan` 强制只读（隐藏写工具 + 硬拒写 + 只读命令白名单，0 弹窗）；`build` 与 `loop` 共用你选择的审批策略（`ask` / `auto` / `read-only` / 会话级 `full`）与路径边界（`workspace` / `global`）。**切换模式绝不会偷偷提权**。
- **「本目录允许」（`ChoiceAlwaysDir`）**：在 `ask` 弹窗选择“本目录允许”后，仅放行该工作区内非系统保护目录的普通写操作；**不豁免工作区外写入、敏感命令、硬禁止命令与 Bash**。当前已授权目录可在 TUI 输入 `/perm` 或在 Web 权限菜单中查看。
- **`full`（完全自动）与默认审批边界说明**：
  - 未显式指定 `--approval` / `approval` / `HAPPY_APPROVAL` 时，直接启动 `--mode loop` 仍兼容默认 `auto` 批准档位；生产或敏感任务建议始终显式写出 `--approval ask` 或 `--approval auto`。
  - `full` 是高风险档位，开启后会绕过 `auto` 下原本需要人工审批的高风险项（`global` 越界写、不可逆/敏感/副作用不确定命令、`EnvVarPaths`、MCP 外部工具）。通过 TUI `/perm full` 或 Web 权限菜单切换不会自动写入配置文件，但**如果手工把 `full` 写入配置文件 / `HAPPY_APPROVAL`，或恢复一个原为 `full` 审批的检查点且未显式收紧，重启或续跑后仍可能继续以 `full` 生效**（不能假定重启必然回落）；恢复任务如需降权，请显式传入 `--approval ask` 或 `--approval auto`。
  - **工具级权限守卫绝不是操作系统沙箱**，不要把 `full` 当作学习或生产默认档位。
- **任何档位都严格拦截的硬底线**（含 `auto` 与 `full`）：
  - 硬禁止危险命令（如 `rm -rf /`、`curl | sh`、`sudo` 等）；
  - 系统保护目录写入（如 `C:\Windows`、`Program Files` 等）；
  - `workspace` 边界下的工作区越界写（包括 Bash 路径参数、符号链接与 Windows Junction）；
  - `plan` 模式下的所有写操作与非只读命令。
- **快照回滚与限制（重要）**：
  - **只有 `Edit` 与 `Write` 工具**在修改文件前自动创建快照，支持 `/diff` 查看未回滚改动、`/undo [N]` 回滚最近 N 轮（恢复只读属性，按工作区隔离）、`/clean` 清理超过 14 天且未被 undo 引用的旧快照。
  - **`Bash` 工具不创建快照**：程序仅在执行前后通过目录指纹比对检测并告知文件变化，**`/undo` 不能回滚 `Bash` 命令产生的文件改动**；依赖回滚保障时请优先配合 git 或让模型使用 `Edit`/`Write`。

---

## 4. Loop 验证状态、停止原因与恢复

### 四态验证结果 vs 停止原因

- **`PASS`**：所有必达项与约束均满足且具备当前版本有效证据（配置了 `--check` 则要求程序化命令退出码 0 + 真实日志，否则为 `review-only`）。
- **`FAIL`**：程序化检查明确失败，或存在未修复的必达项缺陷（`issues`），或连续重复失败触及停滞收敛（同一失败签名连续 2 轮触发一次根因重分析，连续 3 轮停止 `no-progress`）。
- **`UNKNOWN`**：证据不足、缺少必需程序化测试日志、存在歧义条件（如 `OR` / shell 控制链 / 无法证明覆盖范围的非 Go 全量测试），或 Judge 返回修订但未给可执行问题。**宁可标 `UNKNOWN`，绝不伪造 `PASS`**。
- **`BLOCKED`**：权限拒绝、用户拒绝/中止、外部环境或前置条件阻塞导致无法继续。

停止原因（`StopReason`）独立记录为什么停下来（例如自然完成、预算超限、轮次/时长上限、用户取消、用户拒绝、`no-progress` 等），**所有非正常终止都会保留当前已写出的内容，不静默丢弃**。

> **重要：CLI 退出码 `0` 不代表 Loop 验收通过。**
> 单次任务只有在发生进程级错误（`Reason="error"`）或检查点写盘失败（`Reason="checkpoint-persist-failed"`）时才返回退出码 `1`；即便最终验证状态为 `UNKNOWN`、`FAIL` 或 `BLOCKED`，进程退出码仍为 `0`。
> **自动化脚本不能只检查退出码**，请加 `--verbose` 检查 `stderr` 中的 `[loop] 优化轮数=... 结束原因=... 验证状态=PASS`（或核对检查点中的 `VerifyStatus`）。

### 中断恢复与常见应对

普通对话历史恢复用 `--last` / `/resume` / `/last`；**未完成 `loop` 任务检查点恢复用 `--resume-task` / `/resume-task`**：

```powershell
# 查看最新检查点状态（TUI 内）
/resume-task --inspect

# 恢复最近检查点（CLI，建议显式指定工作区、审批收紧与 --verbose）
happy --workspace "C:\path\to\your-repo" --approval ask --verbose --resume-task
```

遇到保护性拦截时，根据实际原因显式确认后再续跑（不静默绕过）：

| 拦截原因 | 应对方式 |
|---|---|
| 恢复前工作区文件被外部改过（漂移） | 先确认外部改动无害，再加 `--allow-drift` |
| 上次中断在文件写入或工具半完成阶段 | 核对磁盘状态后，再加 `--force-resume`（TUI 亦支持 `--force`） |
| 中断的 `--check` 标记为 `manual-confirm`（有副作用风险） | 确认可安全重跑后，再加 `--confirm-check-retry` |
| 触发预算上限（`limits.max_budget_usd`） | 提高预算或显式加 `--confirm-budget`（CLI）后继续 |
| 达到 `loop` 轮次上限（默认 5） | 当前 CLI/TUI 恢复直接读取检查点原有 `MaxRounds`；修改配置 `modes.loop.max_rounds`（上限 20）、TUI `/mode loop N` 或 Web 配置浮层**只影响新发起的任务，不能直接提高已有检查点的轮数上限**。原任务耗尽轮数后，需先调整上限再发起新任务 |
| 恢复时权限收紧（含原 `full` 检查点） | 未显式配置/传参收紧时，原 `auto`/`full` 检查点会保留原权限继续生效；恢复时显式传 `--approval ask` 或 `--approval auto`（或在配置中显式写 `approval = "ask"` / `mode = "plan"`）可触发严格向下钳位，绝不提权 |

---

## 5. CLI / TUI / Web 三端能力对照与不支持项

### 5.1 CLI 参数一览（对照 `cmd/happy/main.go` 与 `happy --help`）

| 参数 | 作用 |
|---|---|
| `happy` | 启动交互式 TUI（欢迎页 + REPL） |
| `happy --web` / `happy web` | 启动浏览器 Web 前端（仅监听 `127.0.0.1`；支持 `--web=<port>`、`--no-browser`） |
| `happy "任务"` | 单次任务模式，完成后退出 |
| `--mode <m>` | `plan` / `build` / `loop`（兼容别名：`default` / `yolo` / `goal`；非法值拒绝） |
| `--approval <a>` | `ask` / `auto` / `read-only` / `full`（与模式、边界正交） |
| `--plan` | 等价于 `--mode plan`（兼容旧开关 `--yolo` 仍映射到 `build + auto`） |
| `--boundary <b>` | 路径边界：`workspace`（默认）/ `global` |
| `--workspace <path>` | 指定工作区根目录（不存在或非目录启动即报错） |
| `--provider <name>` | 指定已配置的供应商 |
| `--check "<cmd>"` | 配置 `loop` 的程序化验证命令（绑定 CWD、退出码与日志证据） |
| `--check-retry <policy>` | 检查中断重试策略：`repeatable` / `manual-confirm` |
| `--resume-task [id\|path]` | 恢复未完成任务检查点（配合 `--allow-drift` / `--force-resume` / `--confirm-check-retry` / `--confirm-budget`） |
| `--last` | 恢复上次活跃会话 |
| `--pojia` / `--no-pojia` | 开启 / 关闭破甲（默认关闭；另有 `--pojia-detect` 供实验脚本使用） |
| `--doctor` / `--dump-config` | 环境自检（含域名解析与 TUN 代理检测）/ 打印合并后配置 |
| `--verbose` | 输出调试信息到 stderr |
| `--help` / `--version` | 帮助 / 版本信息 |

### 5.2 TUI 交互命令（对照 `internal/tui/cmdcomplete.go` 与 `repl.go`）

| 命令 | 作用 |
|---|---|
| `/mode [plan\|build\|loop]` | 切换模式（无参弹菜单）；`/mode loop [N] [评审焦点]` 设置轮数与焦点（兼容 `default`/`yolo`/`goal`） |
| `/perm [workspace\|global\|ask\|auto\|full]` | 无参查看当前边界、审批策略与已授权目录；带参切换边界（`ws` 为 `workspace` 别名）或审批策略 |
| `/model [refresh\|<模型名>]` | 查看/切换当前供应商模型（无参弹缓存列表） |
| `/provider` | 查看/新增/编辑/禁用/删除/设默认供应商 |
| `/think [off\|low\|medium\|high\|max]` | 设置思考深度（无参弹菜单） |
| `/mcp [list\|tools\|on\|off]` | 查看或开关 MCP server 与工具 |
| `/cd <path>` / `/workspace [path]` | 切换或列出工作区目录 |
| `/upload <path>` | 上传外部文件作为输入（目前支持文本类） |
| `/compact` | 手动压缩上下文 |
| `/diff` / `/undo [N]` / `/clean` | 查看未回滚改动 / 回滚最近 N 轮 / 清理过期快照（**仅覆盖 `Edit`/`Write` 快照，不回滚 `Bash` 改动**） |
| `/sessions` / `/trash` / `/resume <id前缀>` / `/last [序号\|id前缀]` | 会话列表、30 天回收站、按 ID 恢复、跨工作区切回最近会话 |
| `/resume-task [id\|path] [flags]` | 恢复任务检查点（支持 `--inspect`/`--status`、`--allow-drift`、`--force`/`--force-resume`、`--confirm-check-retry`） |
| `/new` / `/clear` / `/export [md\|json\|csv] [路径]` | 另开新会话 / 原地清空当前会话内容 / 导出会话 |
| `/lang [zh\|en]` / `/notify [on\|off\|min\|channel\|sound\|test]` | 切换中英文界面 / 配置完成与审批通知 |
| `/pojia [on\|off\|stats]` | 开关破甲或查看注入统计 |
| `/help`（别名 `/h`） / `/quit`（别名 `/exit`、`/q`） | 帮助 / 退出 |

- **快捷键**：`Enter` 发送、`Ctrl+J` 换行、`↑`/`↓` 空闲翻历史或运行中滚动、`Ctrl+C` 第一次取消当前任务 / 第二次退出、`Ctrl+D` 退出。
- **命令联想与 Tab**：行首 `/` 且无空格时显示候选，仅匹配规范命令名（别名如 `/q`、`/exit`、`/h` 需精确输入）；唯一匹配补全完整命令，多候选补到最长公共前缀。

### 5.3 Web 前端能力（`happy --web` / `happy web`）

- 仅监听 `127.0.0.1`（防远程访问），适合在 Windows 下规避旧 conhost 中文输入法问题。
- 支持项目树切换、底部输入栏 `Plan / Build / Loop` 三模式切换、统一权限菜单（Boundary + `Ask / Auto / Full` + `!` 说明浮层 + 已授权目录）、`Loop` 配置浮层（点击 `Loop` → 点击紧邻右侧的 `×5` 轮数按钮，可设 `×3 / ×5 / ×8` 或自定义 `1–20` 轮及「客观校验命令」后点「应用」）、每条提问与回复独立勾选参与上下文、`tok/s` 与真实提示词缓存命中率、三套主题、会话导出与回收站。

### 5.4 明确不支持项与已知边界（避免误踩）

1. **TUI 未实现 `/perm read-only`**：REPL 的 `/perm` 只接受 `workspace`/`ws`/`global`/`ask`/`auto`/`full`；交互中切只读请用 `/mode plan`。若需正交只读，请用 CLI `--approval read-only`、配置文件 `approval = "read-only"` 或 `HAPPY_APPROVAL=read-only`。
2. **CLI 没有 `--loop-rounds` flag**：CLI 下读取配置 `modes.loop.max_rounds`（默认 5，上限 20）；按次修改请用 TUI `/mode loop N` 或 Web `#loop-menu`。
3. **`--web` 不能与单次任务同时传**：传入会直接报参数错误退出。
4. **单次非交互 CLI 安全红线**：`happy --mode build --approval ask "任务"` 在非交互模式下会强制默认拒绝工作区写操作，绝不从管道 stdin 静默放行；自动化脚本需显式指定 `--approval auto`。
5. **`/resume-task` 不在 TUI `/` 前缀联想清单中**：直接精确输入 `/resume-task` 即可正常执行；Web 端检查点恢复已有后端接口（`GET /api/checkpoint`、`POST /api/checkpoint/resume`），但前端可视化弹窗暂未开放。
6. **破甲默认关闭且仅限内容层**：需显式 `--pojia` 或 `/pojia on`；破甲不影响任何代码级权限、路径守卫或危险命令拦截。

---

## 6. 常见排错

- **连接失败 / 超时 / 401 / 429**：先跑 `happy --doctor`。连接错误、5xx、429 会自动最多重试 3 次（总预算 3 分钟），并检测域名是否落入 `198.18.0.0/15`（常见 TUN 代理特征）。
- **流中断或空响应**：SSE 中途断开会保留已收到内容并明确报错（不会静默当成完成）；返回空内容会报 `empty-response`。
- **Windows 下提示低完整性或目录只读无法写入**：不要在沙箱低完整性目录下直接编译运行；请改在普通终端执行 `pwsh -File tools/install-local.ps1` 安装 Medium 完整性双产物（详见 [`build-artifacts.md`](build-artifacts.md)）。
- **改了 Web 前端但页面没变化**：前端静态文件通过 `go:embed` 打进二进制，改动 `cmd/happy/webui/` 后必须重新构建。
- **程序异常崩溃**：堆栈会脱敏后写入 `~/.happy/crash-*.log`（最多保留 10 个），反馈问题时附上对应日志即可。
- **会话与快照保留周期**：快照默认保留 14 天（`/clean` 清理）；会话保留最近 50 个或 30 天，删除的会话在 `/trash` 保留 30 天。
