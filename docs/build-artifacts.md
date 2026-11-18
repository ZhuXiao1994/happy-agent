# 构建产物与 build/ 目录

> 约定（2026-11-18）：**所有构建产物统一输出到 `build/`**，不放仓库根目录。
> `build/` 整体被 `.gitignore` 忽略（`/build/`），产物可随时重建，不提交。

## 构建命令

```powershell
go build -o build/happy.exe    ./cmd/happy        # 主程序
go build -o build/benchrun.exe ./tools/benchrun   # 基准测试跑分
go build -o build/imeprobe.exe ./cmd/imeprobe     # 中文输入法候选窗诊断（仅 Windows）
```

## 产物说明

| 文件 | 是什么 | 源码 |
|---|---|---|
| `happy.exe` | 主程序（TUI agent） | `cmd/happy` |
| `benchrun.exe` | 基准跑分：把 `testdata/bench/01..25` 复制到临时目录→跑 happy→校验。产出"首次成功率"数据 | `tools/benchrun/main.go` |
| `imeprobe.exe` | 诊断工具：对比三种读键方式下中文输入法候选窗的表现（mode1/2/3），排查 conhost 候选框丢失。**不是主程序的一部分** | `cmd/imeprobe/main.go`（`//go:build windows`） |

## 注意：部分开发脚本仍默认读根目录的 happy.exe

以下脚本里写的是 `$root/happy.exe`（根目录），`gate.ps1` 也把 happy.exe 建在根目录再删除：

- `tools/ab-driver.ps1`、`tools/ab-focus.ps1`、`tools/ab.ps1`、`tools/ab-sample.ps1`
- `tools/batchrun.ps1`、`tools/stability.ps1`
- `tools/gate.ps1`

**当前状态**：产物统一放 `build/`，但上述脚本**尚未同步改路径**。若要用这些脚本，
临时把二进制放到根目录，或改脚本里的 `$happy` / `go build -o` 目标为 `build/`。
后续统一时，把这些脚本路径改到 `build/` 即可。

> `README.md` 的快速开始已更新为 `go build -o build/happy.exe`。
> `docs/acceptance/15-acceptance.md` 里的复跑命令仍写 `go build -o happy.exe`（历史记录，未改）。

## 附：沙箱环境里 happy 报"数据目录 ~/.happy 不可写 / 双击闪退"

**现象**：在受限沙箱/工作区环境下启动 `happy.exe`，报
`数据目录 C:\Users\<u>\.happy 不可用：... Access is denied`，或双击后窗口一闪就退（退出码 1）。

**根因（2026-11-18 排查结论，非 happy 代码 bug）**：
沙箱启动的程序以 **Low 完整性级别（Low IL）** 运行，**只能写同样被标记为 Low 完整性
（`Mandatory Label\Low Mandatory Level`）的对象**。
- 工作区目录（如 `build/`，happy.exe 所在处）已被沙箱标为 Low IL → 能写；
- 用户数据目录 `~/.happy` 默认是 Medium IL → 沙箱进程写不进 → happy 启动即报错退出。

**判别方法**：`icacls <dir>` 若看到 `Mandatory Label\Low Mandatory Level` 则可被沙箱写入；否则不行。
用普通 `pwsh`/`cmd`（系统签名进程，走受信通道）能写不代表 happy.exe 能写——要用未签名程序实测。

**修法（让 `~/.happy` 可被沙箱进程写）**：
```powershell
# 用 cmd 执行，避免 PowerShell 把 (OI)(CI) 当语法
cmd /c "icacls `"%USERPROFILE%\.happy`" /setintegritylevel (OI)(CI)Low"
```
设低完整性后，沙箱里的 happy.exe 即可正常写 `~/.happy`，不再闪退。
副作用：该目录降为 Low IL（仍是你的私有数据，安全影响很小）。

> 这一条与"数据根固定 `~/.happy`"是两回事：数据根逻辑没问题，是**运行环境的完整性级别**
> 挡住了写入。换到不受此限制的普通桌面环境跑，`~/.happy` 天然可写，无需此设置。

