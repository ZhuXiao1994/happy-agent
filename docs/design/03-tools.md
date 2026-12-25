# 03 · 工具系统

> 工具是 agent 的手脚。本文档定义工具集合、并行策略、输出截断、以及"怎么写一个模型能正确使用的工具"。
> **核心论断：工具数量与 agent 质量成反比。** 6 个精心设计的工具 > 20 个功能齐全的工具。

## 1. 工具清单（v1 封版）

| 工具 | 副作用 | 并行 | 默认权限 | 用途 |
|---|---|---|---|---|
| `Read` | 无 | ✅ | Allow | 读文件（带行号，强制分页） |
| `Glob` | 无 | ✅ | Allow | 按模式找文件 |
| `Grep` | 无 | ✅ | Allow | 按内容搜索（调 ripgrep） |
| `Edit` | 🔴 有 | ❌ | Ask | 精确字符串替换 |
| `Write` | 🔴 有 | ❌ | Ask | 新建/整文件覆盖 |
| `Bash` | 🔴 有 | ❌ | Ask | 执行命令 |

**刻意不做的**：

| 不做 | 理由 |
|---|---|
| `DeleteFile` | 走 `Bash` 的 `rm`，让权限系统统一拦截，少一个危险面 |
| `WebSearch` / `FetchURL` | v1 不做。联网会引入大量噪声上下文，且不是编码核心路径 |
| `MultiEdit` | 模型一次调多个 `Edit` 效果更好，且能并行（虽然我们不并行，但便于观察失败） |
| `ApplyPatch`（unified diff） | `Edit` 的 str_replace 更可靠，diff 格式模型经常搞错上下文行 |
| `TodoWrite` / 任务列表 | 用系统提示词要求模型在回答里输出计划即可，不需要工具 |
| `AskUser` | 需要澄清时直接输出文本，用户自然会回答 |

> 如果要加新工具，必须先在真实任务里观察到"缺少它导致失败"至少 3 次。凭想象添加工具是本项目最容易犯的错误。

## 2. Tool 接口

见 `01-architecture.md` §4.2。补充：

### 2.1 Schema 生成

用结构体 + tag 生成 JSON Schema，**不手写 JSON**：

```go
type ReadArgs struct {
    Path   string `json:"path" desc:"Path to the file. Relative to the working directory."`
    Offset int    `json:"offset,omitempty" desc:"Line number to start reading from (1-based). Default 1."`
    Limit  int    `json:"limit,omitempty" desc:"Maximum number of lines to read. Default 200, max 2000."`
}
```

`desc` 会进入 schema 的 `description` 字段。**这个字段是模型理解工具的唯一依据，写得差工具就废了。** 见 §6。

### 2.2 描述要给模型看，不是给人看

```go
// ❌ 人话，模型看不懂
"读取文件内容"

// ✅ 指示性语言，包含约束和反例
"Read a file from the filesystem. Always use this before editing a file.
Returns numbered lines. Reads up to 200 lines by default; use offset to
continue reading. Do NOT read an entire large file at once."
```

## 3. 并行与串行策略

### 3.1 分批算法

模型可能一次返回多个 tool_call。`planner.go` 负责把它们分批：

```go
// 规则：连续的只读工具可以合并成一批并发执行；
//       遇到写工具就切断，写工具单独成批并串行。
func (p *Planner) Execute(ctx context.Context, calls []ToolCall) []ToolResult {
    results := make([]ToolResult, len(calls))
    for start := 0; start < len(calls); {
        end := start
        if p.registry[calls[start].Name].Parallel() {
            // 收集连续的可并行的调用
            for end < len(calls) && p.registry[calls[end].Name].Parallel() {
                end++
            }
        } else {
            end = start + 1   // 写工具单独执行
        }
        p.runBatch(ctx, calls[start:end], results[start:end])
        start = end
    }
    return results
}
```

**为什么写工具必须串行**：两个并发 `Edit` 打到同一个文件会互相覆盖；并发 `Bash` 的副作用顺序不确定，模型无法推理。

**为什么只读工具可以并行**：它们只读，无竞态；而且模型的调用往往成组出现（一次读 5 个文件），串行会让延迟线性增长。

### 3.2 并发度与超时

| 参数 | 默认 | 说明 |
|---|---|---|
| 并发度 | 4 | 超过 4 通常没有收益，反而可能触发系统资源问题 |
| `Read`/`Glob`/`Grep` 超时 | 30s | |
| `Edit`/`Write` 超时 | 10s | 纯本地 IO |
| `Bash` 超时 | 120s | 可被 args 覆盖，上限 600s |

**单批内任何一个工具超时，不影响其他工具**。超时的工具返回 `IsError` 结果，循环继续。

### 3.3 取消传播

用户 Ctrl+C 时：
1. 取消 ctx
2. 正在跑的 `Bash` 需要**杀死整个进程树**（Windows 上 `taskkill /T /F`，Linux 上 kill 进程组）
3. 已完成的工具结果**保留**（不做回滚，除非用户显式要求，见 `08-session.md` §3）
4. 未执行的工具生成 "canceled by user" 的 ToolResult，保证消息序列合法

> 步骤 4 很重要。如果直接丢弃未执行的调用，历史里会出现 assistant 有 tool_call 但没有对应 tool 消息的情况，下一次请求直接 400。

## 4. 输出截断

工具输出是上下文爆炸的主要来源。`truncate.go` 提供统一策略，**所有工具必须走它**。

### 4.1 三种截断模式

```go
type Mode int

const (
    // Head：保留开头。用于错误信息、搜索结果（模型关心前几条）。
    Head Mode = iota
    // Tail：保留结尾。用于命令输出（看构建结果、测试结果，结尾最重要）。
    Tail
    // HeadTail：头尾都留，中间省略。用于日志、大文件。
    HeadTail
)
```

### 4.2 各工具的截断参数

| 工具 | 模式 | 上限 | 说明 |
|---|---|---|---|
| `Read` | 硬限制 | 单次 ≤ 2000 行 / 80KB | 超出直接报错，要求用 offset 分页 |
| `Bash` | `HeadTail` | 头 100 行 + 尾 200 行 | 命令输出结尾最重要（错误在最后） |
| `Grep` | `Head` | 最多 250 条匹配 / 单行 250 字符 | 超出时提示"结果过多，请缩小范围" |
| `Glob` | `Head` | 最多 200 个文件 | |
| `Edit` | 不截断 | 返回 diff，限制 50 行 | 超长 diff 只显示前 50 行 |

### 4.3 截断提示必须可操作

```
... [truncated 4823 lines, 1.2MB] ...

To see more, use Read with offset=5200, or Grep to narrow down.
```

**不要只写 "output truncated"**。模型需要知道"怎么继续获取"。

### 4.4 行号格式

`Read` 返回的行号格式固定为 `    42→content`（右对齐 6 位 + 箭头 + 内容）。理由：
- 箭头字符不会和代码内容混淆
- 模型在 `Edit` 时能准确引用行号做说明
- 固定宽度便于 UI 对齐渲染

## 5. 错误反馈设计

（`02-agent-loop.md` §5.2 的展开）

每个工具的错误信息必须包含三部分：

```
<什么失败了>
<观察到的事实，帮助模型判断>
<下一步建议>
```

### 5.1 各工具的典型错误

**Read**
```
Error: file not found: src/parsr.go
The file "src/parsr.go" does not exist. Did you mean one of these?
  src/parser.go
  src/parser_test.go
Possible cause: typo in filename.
```

**Edit**
```
Error: old_string not found in src/parser.go
The string you provided does not appear in the file (searched 412 lines).
The closest match at line 88 differs by:
   expected: "if err != nil {\n\tpanic(err)\n}"
   actual:   "if err != nil {\n\treturn err\n}"
Hint: This might already be fixed. Use Read with offset=80 to check current content.
```

> **Edit 的 old_string 不匹配是最常见失败。** 提供"最接近的匹配 + 差异"能显著提升模型自我纠正成功率。

**Edit（不唯一）**
```
Error: old_string is not unique in src/parser.go
It appears 3 times, at lines 45, 112, 203.
Hint: include more surrounding context (2-3 lines before and after) to make it unique.
```

**Bash**
```
Error: command failed with exit code 1
stdout:
  Running tests...
  --- FAIL: TestParse (0.01s)
      parser_test.go:42: expected 3, got 4

stderr:
  (empty)

The command ran in: C:\Users\me\project
Hint: The test failure is a logic error, not a build error. Read parser_test.go:42.
```

**Grep**
```
No matches found for "authenticateUser" (searched 142 files in 0.3s).
Pattern is a regular expression. Try a broader pattern like "auth" or
use Glob to find files first.
```

## 6. 工具描述模板

以下是实际写进 schema 的描述，**照抄不要改**（`prompt/tools_rules.go` 也引用这些）：

```
Read
  name: Read
  description: |
    Reads a file from the local filesystem. You MUST read a file before
    editing it. Returns content with line numbers prefixed (cat -n format).
    By default reads 200 lines from the beginning. Use offset to read
    further sections. Prefer reading specific ranges over whole files.

    Do NOT use this to read binary files, images, or very large files.
    For finding files by name use Glob. For searching content use Grep.

Edit
  name: Edit
  description: |
    Performs exact string replacement in a file. The old_string must match
    EXACTLY, including indentation and whitespace, and must be UNIQUE in the
    file. Include 2-3 lines of surrounding context to ensure uniqueness.
    Use this instead of Write for modifying existing files — it is much more
    reliable and only changes what you specify.

Write
  name: Write
  description: |
    Writes content to a file, creating it if it does not exist, overwriting
    if it does. For modifying existing files, prefer Edit. You MUST Read a
    file before overwriting it with Write.

Bash
  name: Bash
  description: |
    Executes a shell command and returns its output. On Windows the shell is
    PowerShell; on Unix it is bash. Commands run in the project root by
    default. Avoid using this for file operations that Read/Edit/Write/Glob/
    Grep can do — use the dedicated tools instead. Prefer non-interactive
    commands. Output is truncated: the head and tail are kept.

Glob
  name: Glob
  description: |
    Finds files matching a glob pattern (e.g. "**/*.go", "src/**/*.ts").
    Returns paths sorted by modification time, newest first.

Grep
  name: Grep
  description: |
    Searches file contents with a regular expression (ripgrep semantics).
    Returns matching lines with file paths and line numbers. Use this to
    find where something is defined or used before reading files.
```

### 6.1 描述里的三个关键技巧

1. **祈使句 + 大写强调**：`You MUST read a file before editing it.` 比 "建议先读取" 有效得多。
2. **显式引导到其他工具**：`For finding files by name use Glob.` 防止模型用一个工具硬干所有事。
3. **说明反例**：`Do NOT use this to read binary files.` 明确划界。

## 7. Bash 工具的特殊处理

`Bash` 是唯一能造成不可逆破坏的工具，需要额外防御。

### 7.1 平台分派

```go
func shellFor(goos string) (exe string, args []string) {
    switch goos {
    case "windows":
        // 优先 pwsh，回退 powershell，再回退 cmd
        if _, err := exec.LookPath("pwsh.exe"); err == nil {
            return "pwsh.exe", []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command"}
        }
        return "powershell.exe", []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command"}
    default:
        return "bash", []string{"-lc"}
    }
}
```

### 7.2 进程树管理

```go
// Windows：设置 CREATE_NEW_PROCESS_GROUP，取消时用 taskkill /T /F
cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
// Unix：设置 Setpgid，取消时 kill(-pgid, SIGKILL)
cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
```

**只 kill 父进程不够**。`npm test` 之类的命令会派生一堆子进程，不杀进程树会留下僵尸。

> **实现校正（里程碑 177 / 209）**：
> - Windows 上**没有**用 `CREATE_NEW_PROCESS_GROUP`；实际是普通 `exec.Command`，
>   超时后显式杀树（不能用 `exec.CommandContext`——它只 Kill 主进程，会把孙进程
>   再孤儿化，详见 `acceptance/15` §…）。
> - **首选 Job Object**（`internal/tools/job_windows.go`）：子进程启动后立即
>   `AssignProcessToJobObject` 到带 `KILL_ON_JOB_CLOSE` 的作业，超时/取消时
>   `TerminateJobObject`，内核整组终止、不枚举进程（毫秒级）。
>   实测 `taskkill /T /F` 在 455 进程的机器上要 **5.5~9 秒**，同步等它既慢，
>   又容易因超时预算不足而留孤儿。
> - `taskkill /T /F /PID` 保留为**兜底**：Job 创建/分配失败（例如进程已在
>   不允许嵌套作业的老式 Job 里）时使用，预算 10s。
> - **输出临时目录**（里程碑 220）：Bash 的 stdout/stderr 落到一个隐藏临时目录
>   （`.happy-bash-*`），候选顺序为 工作区 → 系统临时目录 → `~/.happy/tmp` →
>   当前目录。全部不可写时把**每个候选各自的错误**一起返回。早期只有前三档
>   （没有数据目录），在受限环境里三处都被拒，连只读命令都跑不了；而且只留
>   最后一个错误，屏幕上只有 `mkdir .\happy-bash-...: Access is denied`，
>   看不出另外两处为什么失败（用户截图）。

### 7.3 编码问题（Windows 特有）

PowerShell 默认输出编码可能是 GBK/CP936。先尽量让子进程输出 UTF-8：

```go
cmd.Env = append(os.Environ(),
    "PYTHONIOENCODING=utf-8",
    "GOFLAGS=-mod=mod",
)
// PowerShell 前置设置：
// [Console]::OutputEncoding = [Text.Encoding]::UTF8
// $OutputEncoding = [Text.Encoding]::UTF8
```

但**不能假设一定拿到 UTF-8**——`cmd /c type`、老版 `findstr` 等工具无视上面的设置、照旧输出 GBK。读取输出时若发现不是合法 UTF-8，就做真实转码：

- **实现**：`internal/tools/decode_windows.go` 调 Windows 自带 `MultiByteToWideChar`（codepage 936=GBK，失败退 54936=GB18030）把 ANSI 字节解成 UTF-16 再转 UTF-8。**零外部依赖**（stdlib `syscall`），符合项目红线，因此不再需要 `golang.org/x/text`。
- **防误判**：GBK 对某些高位字节组合会宽松地映射到 Unicode 私用区（U+E000–U+F8FF），这是乱码而非中文，出现即判解码失败。
- **回退**：解码失败时保留一段"这不是合法 UTF-8、请勿据此判断内容"的警告，而不是把乱码当真内容交给模型。
- **非 Windows**：`decode_other.go` 为空桩（Unix 工具基本都输出 UTF-8）。
- **测试**：单测 `s13_test.go`（GBK 解码为「中文」/ 乱码回退 / UTF-8 不动）+ 端到端 `gbk_e2e_test.go`（真跑 `cmd /c chcp 936 & echo 中文测试`，断言返回「中文测试」）。

### 7.4 交互式命令防护

模型可能生成 `git commit`（会打开编辑器）、`npm init`（会等输入）之类的命令，导致挂死到超时。

维护一个**黑名单 + 自动加非交互参数**的映射：

```go
var nonInteractive = map[string]string{
    "git":  "GIT_EDITOR=true GIT_TERMINAL_PROMPT=0",
    "npm":  "CI=1",
    "pnpm": "CI=1",
    "gh":   "GH_PROMPT_DISABLED=1",
}
```

配合 `stdin = /dev/null`（Windows 上给 `os.DevNull`）。**Bash 工具永远不提供 stdin**，模型无法交互。

## 8. 工具测试要求

每个工具必须有真实文件系统测试（用 `t.TempDir()`），覆盖：

| 工具 | 必须测的情况 |
|---|---|
| `Read` | 不存在、目录、超大文件、offset 越界、空文件、CRLF、无 BOM 的 UTF-8、带 BOM 的 UTF-8、GBK 文件 |
| `Edit` | 不匹配、多处匹配、完全匹配、跨行长字符串、目标文件被外部修改、权限不足 |
| `Write` | 新建、覆盖、目录不存在（应报错而非自动创建）、路径逃逸（应被 guard 拦截） |
| `Bash` | 退出码非 0、超时、输出超长、进程树清理、中文输出、Windows 路径 |
| `Glob` | 无匹配、隐藏文件、大目录性能、`**` 递归 |
| `Grep` | 无匹配、二进制文件跳过、超多匹配截断、非法正则 |

**GBK/CRLF/BOM 这三个 Windows 场景必须在第一个迭代就测**，因为后续代码都建立在这些基础行为上。
