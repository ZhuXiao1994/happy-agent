# 基准测试

真实场景验收任务，用于度量 agent 的**首次成功率**（docs/10 §4）。

## 用例

| 用例 | 类型 | 验证方式 |
|---|---|---|
| `01-fix-panic` | 修 bug | 文件不含 `panic(` 且返回 error，main.go 处理 error |
| `02-add-function` | 加功能 | 存在 `Multiply` 与 `TestMultiply` |
| `03-fix-test` | 修测试 | `go test ./...` 全绿（fixture 有真实除零 bug） |
| `04-rename` | 跨文件重命名 | 旧名无残留，新名存在 |
| `05-understand` | 只读理解 | 文件未被修改 |
| `06-multi-file` | 改用标准库 | 含 `url.JoinPath`，无 `fmt.Sprintf` 拼接，测试通过 |
| `07-error-handling` | 错误处理 | 签名返回 error 且区分 not-exist |
| `08-add-flag` | 加 CLI 参数 | 使用 `flag` 包且含 verbose |
| `09-refactor-interface` | 重构 | 定义 `Storage` 接口，测试通过 |
| `10-debug-logic` | 并发 bug | 加 Mutex/atomic，测试通过 |

## 用法

```powershell
# 生成 / 刷新用例
go run ./tools/bench

# 跑全部
go run ./tools/benchrun -bin ./happy.exe -all -mode yolo -out bench-result.json

# 跑单个
go run ./tools/benchrun -bin ./happy.exe -case 03-fix-test -mode yolo -v
```

## 基线结果

| 日期 | 模式 | 通过率 | 总耗时 |
|---|---|---|---|
| 2026-11-09 | yolo | **10/10** | ~296s |
| 2026-11-09 | plan | 0/10（预期：只读，无法完成写任务） | — |
| 2026-11-09 | default | 0/10（预期：无 approver 时拒绝写入） | — |

## 基准暴露的真实 bug

1. **`no-progress` 误杀环境探测**：模型探索环境时连续失败（如没装 gcc 跑 `-race`），被判定为卡死并中止。修复：要求「idle 达阈值 **且** 尝试次数达上限（40）」才算卡死。
2. **fixture 自身错误**：`03-fix-test` 初版 `Avg` 已有空切片守卫，测试本来就是绿的，任务不成立。修正为注入真实除零 bug。
3. **harness 传相对路径的环境变量**：`GOCACHE`/`GOTMPDIR` 用相对路径，导致 agent 跑的 `go test` 全部失败。

## 注意

- `10-debug-logic` 原本要求 `-race`，需要 CGO/gcc。本机无 gcc，判定退化为普通 `go test` + 检查同步原语。
- `plan` / `default` 模式跑写任务**必然失败**，这是正确行为，不是基准缺陷。
