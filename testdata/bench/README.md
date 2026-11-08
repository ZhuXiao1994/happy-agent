# 基准测试

真实场景验收任务，用于度量 agent 的**首次成功率**（docs/10 §4）。

## 用例（25 个）

| 用例 | 类型 | 验证方式 |
|---|---|---|
| `01-fix-panic` | 修 bug | 无 `panic(` 且返回 error，main 处理 error |
| `02-add-function` | 加功能 | 存在 `Multiply` 与 `TestMultiply` |
| `03-fix-test` | 修测试 | `go test` 全绿（fixture 有真实除零 bug） |
| `04-rename` | 跨文件重命名 | 旧名无残留，新名存在 |
| `05-understand` | 只读理解 | 文件未改 **且回答含 ≥3 个关键符号** |
| `06-multi-file` | 改用标准库 | 含 `url.JoinPath`，测试通过 |
| `07-error-handling` | 错误处理 | 返回 error 且区分 not-exist |
| `08-add-flag` | 加 CLI 参数 | 使用 `flag` 包且含 verbose |
| `09-refactor-interface` | 重构 | 定义 `Storage` 接口，测试通过 |
| `10-debug-logic` | 并发 bug | 加 Mutex/atomic，测试通过 |
| `11-large-refactor` | 错误包装 | `fmt.Errorf %w` + `errors.Is` |
| `12-unknown-codebase` | 陌生代码理解 | 未修改 **且回答覆盖三问** |
| `13-failing-build` | 修编译错误 | 补上 `Missing` 且不删调用，build 通过 |
| `14-add-test` | 写测试 | 有 `TestDivide` 且覆盖除零分支 |
| `15-remove-dead-code` | 删死代码 | 死代码已删、正常代码保留、build 通过 |
| `16-fix-nil-deref` | 修 nil panic | **不用 recover 掩盖**，测试通过 |
| `17-multiple-bugs` | 多 bug 修复 | 3 个测试全绿 |
| `18-respect-style` | 遵守项目约定 | 有 `Max` 且带 godoc（按 STYLE.md） |
| `19-long-chain` | 多步骤任务 | 4 步全部完成且测试通过 |
| `20-preserve-behavior` | 行为保持重构 | 无 `else` 且测试仍绿 |
| `21-cross-package-refactor` | **跨包重构** | 实现 `FileStore`，service 不再用 `MemoryStore`，build+test 通过 |
| `22-trace-callchain` | **调用链追踪**（只读） | 未修改，且回答覆盖 `Handle`→`Write`→`os.WriteFile` 并指出错误被吞 |
| `23-dependency-order` | **三文件联动修改** | `model.go` 有 `Age`、`api.go` 输出 age、往返测试通过 |
| `24-fix-data-race` | **并发 map 竞争** | 加同步原语且测试通过 |
| `25-multi-package-test` | **多包补测试** | mathx 与 strx 都有测试文件且全绿 |

## 用法

```powershell
# 生成 / 刷新用例
go run ./tools/bench

# 跑全部
go run ./tools/benchrun -bin ./happy.exe -all -mode yolo -out bench-result.json

# 跑单个
go run ./tools/benchrun -bin ./happy.exe -case 03-fix-test -mode yolo -v

# 【重要】假阳性检测：不跑 agent，直接校验原始 fixture
# 期望：0/20 通过。若有 PASS，说明该用例的 verify 太宽松。
go run ./tools/benchrun -all -verify-only
```

## 基线结果

| 日期 | 模式 | 通过率 | 假阳性 | 总耗时 |
|---|---|---|---|---|
| 2026-11-09 | yolo | **25/25** | **0/25** | 788s |
| 2026-11-09 | yolo | 20/20 | 0/20 | ~543s（20 用例版） |
| 2026-11-09 | plan | 0/2 抽查（预期：只读无法写） | — | — |
| 2026-11-09 | default | 0/1 抽查（预期：无 approver 拒绝写） | — | — |

单任务 8–73 秒，平均 31.5 秒。最慢的是跨包重构（73s），最快的是只读调用链追踪（8s）。

## 两条验证纪律

### 1. 假阳性检测（`-verify-only`）

**不跑 agent，直接对原始 fixture 跑 verify。期望全部 FAIL。**

这是本文档最重要的工具。第 7 轮曾出现 `05`/`12` 两个只读用例在未执行 agent 时也 PASS——
因为原本只检查「文件未被修改」，而 fixture 本来就没被改。

修复后：只读用例必须同时检查**回答内容**是否覆盖关键信息。

### 2. 反向验证（模式对照）

同一个写任务在 `plan` / `default` 模式下必然失败，只有 `yolo` 能完成。
这证明模式控制真实生效，而不是摆设。

## 基准暴露的真实 bug

| # | 问题 | 修复 |
|---|---|---|
| 1 | `no-progress` 误杀环境探测：模型探索环境时连续失败被判定卡死并中止 | 要求「idle 达阈值 **且** 尝试次数达上限（40）」 |
| 2 | `03` fixture 自身正确（已有守卫），任务不成立 | 注入真实除零 bug |
| 3 | `13` fixture 能编译（`Missing` 已定义） | 改为真正缺失 |
| 4 | harness 传相对路径 `GOCACHE`/`GOTMPDIR`，导致 agent 的 `go test` 全失败 | 改绝对路径 |
| 5 | `11`/`15` 同目录混用 `package bench` 与 `package main` | 库代码移到 `pkg/` 子目录 |
| 6 | `05`/`12` 只读用例假阳性 | verify 增加回答内容检查 |

## 注意

- `10-debug-logic` 原需 `-race`（要 CGO/gcc）。本机无 gcc，判定退化为普通 `go test` + 检查同步原语。
- `plan` / `default` 跑写任务**必然失败**，这是正确行为。
