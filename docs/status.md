# 当前项目状态

> 本文件是项目当前版本、冻结规则与已知限制的**唯一权威入口**；其他文档不再各自维护版本号或“全部通过”声明。历史设计、验收记录和开发讨论不代表当前计划。
>
> - **当前基准版本**：`v1.14.4`（commit `cc2e55f05cae689ac67a3fa8f6615ed774c4cd79` / `cc2e55f`，2026-12-27）
> - **封板验收卡片与近期证据**：[`33` (`v1.14.4` 封板卡片)](acceptance/33-v1.14.4-release-acceptance-card.md) · [`30` (`v1.14`)](acceptance/30-v1.14-mode-convergence-acceptance-report.md) · [`31` (`v1.14.1`)](acceptance/31-v1.14.1-evidence-gate-acceptance-report.md) · [`32` (`v1.14.2`)](acceptance/32-v1.14.2-pass-gate-hardening-acceptance-report.md)

## 当前阶段

项目进入**功能冻结和真实使用验证阶段**。

冻结期间不新增产品功能，不实现 T12/T13、Skills、Hooks 或原生 GUI。只处理会阻塞日常使用、造成数据损失、破坏安全边界或导致崩溃的缺陷，以及文档收敛。

## 冻结规则

- 真实编码任务优先使用 happy
- 切换到其他 agent 时记录原因
- 新想法只登记，不立即实现
- 每次只修一个阻塞问题，并运行完整测试
- 不因为模拟基准题已经通过就继续扩充功能

## 真实使用记录表

优先在日常真实任务中手工累积 **5–10 条**记录（不新增统计程序，不自行触发未授权付费模型调用）；真实费用未配置单价或无账单时直接写`未知`。

> **已有小样本参考**：[`30` §4.1](acceptance/30-v1.14-mode-convergence-acceptance-report.md#41-真实低成本模型小样本实测用户授权) 记录了 2026-12-26 一组用户授权的真实 OpenKodo 小样本（3 个临时 Go 任务，用于验证 Build vs Loop 架构行为），**仅作单次观测参考，不可当作成功率或成本统计**。

| 日期 | 项目 / 任务类型 | 模式 | 主 / Judge 模型 | 耗时 | 输入 / 输出 token | 真实费用 | 验证命令 / 结果 | 人工接管 / 切换原因 |
|---|---|---|---|---|---|---|---|---|
| 2026-12-26 | `orderapp` 临时 Go 工程 · 简单修复与跨模块 `DeleteOrder`（小样本，见 [`30` §4.1](acceptance/30-v1.14-mode-convergence-acceptance-report.md#41-真实低成本模型小样本实测用户授权)） | `build` / `loop` | `openkodo / deepseek-v4.1-flash-1214`（同模型） | `25.1s–31.4s`（build） / `104.1s`（loop） | build `13.6k–17.9k` / `623–1088`；loop `41.5k` / `2686` | 未知（`cost_known=false`） | `go test` 全绿；loop `PASS`（`programmatic+review`） | 无（受限目录初启改用 `.gotmp/`） |
|  |  |  |  |  |  |  |  |  |

切换原因使用固定分类：`模型效果`、`扩展缺失`、`交互体验`、`稳定性`、`权限摩擦`、`习惯`。

## 当前已知状态与限制

- **可用形态**：核心 agent、6 个内置工具、权限与快照、会话持久化、MCP、TUI 与 **Web 前端（`happy --web` / `happy web`，零外部依赖）** 均可运行。
- **已交付主干（`v1.14` → `v1.14.4`）**：
  - 三模式（`plan` / `build` / `loop`）与正交批准策略（`read-only` / `ask` / `auto` / 会话级 `full`）收敛；
  - Loop 生产交付契约与统一 PassGate 收口（显式验证种类 `test`/`build`/`check`/`unknown`、多命令 AND、最新匹配证据优先、模型引用与程序日志分离、`v1.14.4` 通用全量测试作用域 `Scope=["@all"]` 约束，见 [`24-modes-reference.md`](design/24-modes-reference.md)）。
- **验证边界与已知限制**：
  - `v1.14.4`（`cc2e55f`）在作者 Windows 本机通过 `pwsh -File tools/gate.ps1`（9/9）与 5 包定向回归；外部 Linux 复验中历次 10 条独立反例、103 个顶级定向用例、CLI 模拟模型正反向测试、Build/Vet/核心 `-race` 均通过，但 Linux 全包仍存在既有平台相关失败与非确定性旧并发探针失败，且 Windows 本地完整门禁未由外部独立环境复跑。
  - 真实付费模型仅有 [`30` §4.1](acceptance/30-v1.14-mode-convergence-acceptance-report.md#41-真实低成本模型小样本实测用户授权) 记录的 1 组用户授权 OpenKodo 小样本（不能当作多模型成功率或成本统计）；大规模真实模型评测尚未执行。
  - 现有 25 题基准已通过但已饱和，不再作为功能扩张依据；CLI 暂未提供独立 `--loop-rounds` flag（读配置 `modes.loop.max_rounds`，TUI/Web 可按次修改）。
- **后续方向**：是否继续维护与投入，取决于真实使用占比与切换原因。

## 文档分工

- `README.md`：5 分钟快速上手与入口导航
- `docs/usage.md`：用户使用手册（配置优先级、真实场景、CLI/TUI/Web 命令对照与排错）
- `docs/build-artifacts.md`：构建、打包、本地双产物安装、门禁与发版速查（唯一构建命令源）
- `docs/README.md`：文档总导航（使用 / 开发 / 历史三入口）
- `docs/status.md`：唯一当前状态、版本基准与冻结规则
- `docs/design/24-modes-reference.md`：三模式、正交权限与 PassGate 唯一权威参考
- `docs/acceptance/16-impl-architecture.md`：代码实现结构、入口与修改定位
- `docs/acceptance/15,17,26–33`：历史验收报告、性能基线与 `v1.14.4` 封板验收卡片
- `PROGRESS.md`、`docs/TODO-NEW.md`、`docs/design/01,10,14,21,23,25`：历史记录与决策溯源（不进 AI 默认上下文）
