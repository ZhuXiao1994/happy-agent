# 构建、打包、安装与发版速查

> 约定：**仓库内构建产物统一输出到 `build/`**（已被 `.gitignore` 忽略），本机日常运行安装到 `%USERPROFILE%\.local\bin\happy.exe`。
> 修改 `cmd/happy/webui/` 后必须重新构建，否则 `go:embed` 仍打包旧前端。

## 常用命令（直接复制使用）

### 1. 本地双产物打包安装（日常开发 / 发版推荐）

> **请在普通用户终端执行**（不要在低完整性 IDE 沙箱终端中执行）。

```powershell
pwsh -File tools/install-local.ps1
```

效果：同时构建 `build/happy.exe` 与 `%USERPROFILE%\.local\bin\happy.exe`，在 Windows 上自动将完整性级别设为 `Medium Mandatory Level`，并检查 `where.exe happy` 是否优先命中非沙箱目录。

可选参数：

```powershell
pwsh -File tools/install-local.ps1 -InstallDir "D:\bin"   # 自定义安装目录
pwsh -File tools/install-local.ps1 -SkipBuildCopy         # 仅更新安装目录副本
```

### 2. 仅构建仓库内产物（不安装到 `~/.local/bin`）

```powershell
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
go build -o build/happy.exe    ./cmd/happy        # 主程序（含 TUI 与 Web 前端）
go build -o build/benchrun.exe ./tools/benchrun   # 基准测试跑分
go build -o build/imeprobe.exe ./cmd/imeprobe     # 中文输入法候选窗诊断（仅 Windows）
```

### 3. 带版本号与构建时间打包（`-ldflags`）

```powershell
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
$ver = git describe --tags --always --dirty
$ts  = Get-Date -Format o
go build -ldflags "-X main.buildVersion=$ver -X main.buildTime=$ts" -o build/happy.exe ./cmd/happy
```

### 4. 门禁与测试

```powershell
pwsh -File tools/gate.ps1              # 本地完整门禁：9 项（Build/Vet/gofmt/红线/loop 行数/脚本卫生/丢弃返回值/全量测试/e2e）
pwsh -File tools/gate.ps1 -SkipE2E     # 快速门禁（跳过 e2e）

# 仅跑单元测试
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
go test ./... -count=1
```

## 产物清单

| 文件 | 用途 | 源码 |
|---|---|---|
| `build/happy.exe` | 仓库内构建主程序（TUI + `--web` 浏览器前端） | `cmd/happy` |
| `%USERPROFILE%\.local\bin\happy.exe` | 本机 `PATH` 优先命中的安装副本（`Medium` 完整性） | `cmd/happy`（经 `tools/install-local.ps1`） |
| `build/benchrun.exe` | 基准跑分：复制 `testdata/bench/01..25` 到临时目录→跑 `happy`→校验 | `tools/benchrun/main.go` |
| `build/imeprobe.exe` | 诊断工具：对比三种读键方式下中文输入法候选窗表现（仅 Windows） | `cmd/imeprobe/main.go` |

## Windows 构建与打包必避坑

1. **改完 `cmd/happy/webui/` 必须重编**：前端静态资源通过 `go:embed` 打进单二进制，交付前核对 `build/happy.exe` 与 `%USERPROFILE%\.local\bin\happy.exe` 时间戳是否晚于最新提交。
2. **文件被占用**：Windows 下正在运行的 `happy.exe` 会锁定可执行文件导致 `go build` 失败；重编前先退出旧的 `happy` 进程。
3. **低完整性（Low IL）沙箱陷阱**：在低完整性沙箱目录里直接编译的产物可能继承 `Low Mandatory Level`，运行时写 `~/.happy` 会报 `Access is denied` 或双击闪退。请在普通终端执行 `pwsh -File tools/install-local.ps1`。
4. **本地 Go 缓存**：统一使用 `$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"`，避免临时目录权限问题。

## 发版 / 打板标准流程

1. 跑完整门禁：`pwsh -File tools/gate.ps1`（确认 **9/9 通过**）。
2. 提交代码：提交信息含特殊字符时写入 `.git-msg.tmp`，执行 `git commit -F .git-msg.tmp`，提交后删除 `.git-msg.tmp`。
3. 打附注标签：`git tag -a vX.Y.Z -m "vX.Y.Z: <摘要>"`。
4. 推送远端：`git push origin master && git push origin vX.Y.Z`。
   - 若遇 GitHub HTTP/2 `TLS connect error: unexpected eof`，可临时加 `-c http.version=HTTP/1.1`（不改全局 git 配置）。
5. 本地重编安装：在普通终端运行 `pwsh -File tools/install-local.ps1`，核对双产物时间戳、大小、`Mandatory Label\Medium Mandatory Level` 与 `where.exe happy` 命中顺序。

## 附录

### 部分开发脚本仍默认读根目录 `happy.exe`

以下脚本里仍写 `$root/happy.exe`（`gate.ps1` 跑 e2e 时也会临时建在根目录并在结束后删除）：

- `tools/ab-driver.ps1`、`tools/ab-focus.ps1`、`tools/ab.ps1`、`tools/ab-sample.ps1`
- `tools/batchrun.ps1`、`tools/stability.ps1`
- `tools/gate.ps1`

若手动运行上述脚本，请先将二进制临时放到根目录，或同步修改脚本内的路径到 `build/`。

### 沙箱环境报 `~/.happy 不可写 / 双击闪退`

**根因**：受限沙箱进程以 `Low Mandatory Level` 运行，默认无法写入 `Medium IL` 的 `~/.happy`。可用 `icacls <dir>` 检查是否包含 `Low Mandatory Level`。

**修法**（仅在确实需要在低完整性沙箱内运行未签名 `happy.exe` 时使用）：

```powershell
# 用 cmd 执行，避免 PowerShell 把 (OI)(CI) 当语法
cmd /c "icacls `"%USERPROFILE%\.happy`" /setintegritylevel (OI)(CI)Low"
```

普通桌面终端运行 `tools/install-local.ps1` 产出的 `Medium IL` 二进制不需要上述设置。
