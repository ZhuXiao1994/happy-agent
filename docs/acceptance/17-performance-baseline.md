# 17 · 性能基线（context 热路径 benchmark）

> 目的：给"每轮请求都要走"的上下文热路径留下**可复现的性能基线数字**，供后续改动
> 对比是否变慢。与 `15-acceptance` 的功能/安全验收互补（这里只看耗时与内存分配）。
>
> **这不是门禁**——性能随机器浮动，数字用于**相对对比**（同机改前/改后），不是绝对标准。

## 1. 测量环境

| 项 | 值 |
|---|---|
| OS | Windows NT 10.0.26200 |
| CPU | AMD Ryzen 9 7945HX (32 逻辑核) |
| Go | go1.26.3 windows/amd64 |
| 参数 | `-benchtime=2s -count=3 -benchmem`（取 3 次中位）|

复跑命令：
```powershell
$env:GOCACHE="$PWD\.gocache"; $env:GOTMPDIR="$PWD\.gotmp"
go test ./internal/core -run '^$' -bench 'Benchmark' -benchmem -benchtime=2s -count=3
```

## 2. 小规模（`bench_test.go`，100-200 条小消息）

| Benchmark | 耗时/op | 分配 |
|---|---|---|
| `BenchmarkEstimateText` | ~2.1 µs | 0 B / 0 allocs |
| `BenchmarkTokensOf`（200 条短消息） | ~16 µs | 0 B / 0 allocs |
| `BenchmarkSanitize`（100 条） | ~12 µs | 16 KB / 100 allocs |
| `BenchmarkHistorySnapshot`（100 条含 ToolCall） | ~13.5 µs | 24.8 KB / 101 allocs |
| `BenchmarkMicroCompact`（100 条） | ~63 µs | 82 KB / 2 allocs |
| `BenchmarkNeedsCompact`（100 条） | ~12 µs | 0 B / 0 allocs |

## 3. 真实规模（`bench_real_test.go`，长会话 + 大工具结果）

`realHistory(n, toolSize)`：n 条消息（每条工具结果约 toolSize 字节，中文混排）。

| Benchmark | 规模 | 耗时/op | 分配 |
|---|---|---|---|
| `BenchmarkRealTokensOf` | 50 条 | ~75 µs | 0 B / 0 allocs |
| `BenchmarkRealTokensOf` | 200 条 | ~358 µs | 0 B / 0 allocs |
| `BenchmarkRealTokensOf` | 500 条 | ~862 µs | 0 B / 0 allocs |
| `BenchmarkRealSnapshot` | 50 条 | ~8 µs | 16 KB / 51 allocs |
| `BenchmarkRealSnapshot` | 200 条 | ~33 µs | 68 KB / 201 allocs |
| `BenchmarkRealSnapshot` | 500 条 | ~82 µs | 159 KB / 501 allocs |
| `BenchmarkRealMicroCompact` | 400 条（≈3000B/工具结果）| ~90 µs | 106 KB / 1 alloc |

## 4. 读法与观察

- **`tokensOf` 是随消息数线性增长的热路径**：50→200→500 条约为 75→358→862 µs，
  大致线性（单条约 1.7 µs）。它每轮组装请求时都要跑一遍（用于预算/压缩判定）。
  `NeedsCompact`（100 条 ~12 µs）本身很轻，真正的成本在它内部对全文的 token 估算。
  **500 条约 0.86 ms**——相对一次 LLM 请求（网络+推理，通常数百 ms～数秒）可忽略，
  但若将来消息规模再上一个量级（数千条），值得考虑"增量维护 token 计数"而非每轮全量重算。
- **Snapshot 的分配随条目数线性**（51/201/501 allocs），每次快照拷贝一份历史。
  500 条 82 µs，可接受；若成为瓶颈可改结构共享（copy-on-write）。
- **MicroCompact 在大输入下反而每 op 只 1 alloc**（复用一个 Compactor），实现良好。
- **`estimateText` 有 ASCII 快速路径**（纯 ASCII 直接 `len/4`，不逐 rune），
  这是 `tokensOf` 在小消息下 0 alloc、低耗时的原因。

## 5. 结论

当前热路径性能**健康、无异常**：
- 无内存泄漏迹象（各 benchmark allocs 稳定、不随迭代增长）。
- token 估算 0 分配；快照/压缩分配与规模成正比、可预期。
- **没有需要立即优化的点**。记录基线以便将来对比；若后续上下文规模显著变大，
  优先看 `tokensOf` 的增量维护化（见 §4 第一条）。

> 备注：仅 `internal/core` 有 benchmark，覆盖的正是每轮必走的热路径（token 估算、历史快照、
> MicroCompact、NeedsCompact、Sanitize）。其他包（tools/repomap 等）暂无 benchmark，
> 如需可后续补（工具执行多为 I/O 密集，benchmark 意义不如 CPU 热路径大）。
