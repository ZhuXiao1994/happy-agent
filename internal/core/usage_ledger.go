package core

// 本文件实现统一模型调用与成本计量账本（UsageLedger，阶段三）。
//
// 核心不变量：
//   - 所有模型调用（main / explore / summarizer / judge，含重试与被丢弃请求）统一入账；
//   - 每条记录按调用当时所属 provider/model 的独立费率当场冻结结算，切换模型后绝不用新价格重算旧用量；
//   - 不同供应商费率不可互相假设；未配置费率标 CostKnown=false，缺失用量标 UsageStatus=unknown；
//   - 实际费用与估算费用严格分栏；网络/供应商故障（infra）与模型能力失败（model）明确区分。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var usageCallSeq uint64

func nextUsageCallID() string {
	n := atomic.AddUint64(&usageCallSeq, 1)
	return fmt.Sprintf("u-%d-%d", now().UnixNano(), n)
}

// ModelRole 标识模型调用所属的角色阶段。
type ModelRole string

const (
	RoleMain       ModelRole = "main"
	RoleExplore    ModelRole = "explore"
	RoleSummarizer ModelRole = "summarizer"
	RoleJudge      ModelRole = "judge"
)

// UsageStatus 明确区分真实用量、估算用量与未知用量，绝不把缺失用量静默当 0。
type UsageStatus string

const (
	UsageKnown     UsageStatus = "known"
	UsageEstimated UsageStatus = "estimated"
	UsageUnknown   UsageStatus = "unknown"
)

// ErrorClass 区分基础设施/网络/供应商错误与模型能力失败。
type ErrorClass string

const (
	ErrNone     ErrorClass = ""
	ErrInfra    ErrorClass = "infra"    // 网络/超时/429/5xx/网关断流/HTTP 认证与额度错误
	ErrModel    ErrorClass = "model"    // 模型格式错误/空响应/审稿未过/协议违背
	ErrCanceled ErrorClass = "canceled" // 主动取消
)

// ModelPricing 是单个 provider/model 的独立费率（美元 / 百万 token）。
// Known=false 表示该供应商未明确配置费率，绝不跨供应商借用或假设单价。
type ModelPricing struct {
	InputPerMillion     float64 `json:"input_per_million,omitempty"`
	OutputPerMillion    float64 `json:"output_per_million,omitempty"`
	CacheReadPerMillion float64 `json:"cache_read_per_million,omitempty"`
	Known               bool    `json:"known"`
}

// ComputeCost 按该单价计算单次调用费用（美元）。
// 当存在缓存命中 token 且配置了 CacheReadPerMillion 时，缓存命中部分按缓存单价计费，其余输入按常规单价计费。
func (p ModelPricing) ComputeCost(inTok, outTok, cacheReadTok int) (float64, bool) {
	if !p.Known {
		return 0, false
	}
	nonCachedIn := inTok
	cached := cacheReadTok
	if cached > 0 {
		if cached > inTok {
			cached = inTok
		}
		nonCachedIn = inTok - cached
	}
	cacheRate := p.CacheReadPerMillion
	if cacheRate <= 0 {
		cacheRate = p.InputPerMillion
	}
	cost := float64(nonCachedIn)/1e6*p.InputPerMillion +
		float64(cached)/1e6*cacheRate +
		float64(outTok)/1e6*p.OutputPerMillion
	return cost, true
}

// UsageRecord 记录单次模型调用的完整计量与结果快照（费用在记录瞬间冻结，永不回溯重算）。
type UsageRecord struct {
	CallID           string       `json:"call_id,omitempty"`
	SessionID        string       `json:"session_id,omitempty"`
	TaskID           string       `json:"task_id"`
	Stage            ModelRole    `json:"stage"`
	Provider         string       `json:"provider,omitempty"`
	Model            string       `json:"model"`
	InputTokens      int          `json:"input_tokens"`
	OutputTokens     int          `json:"output_tokens"`
	CacheReadTokens  int          `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int          `json:"cache_write_tokens,omitempty"`
	UsageStatus      UsageStatus  `json:"usage_status"`
	ActualCostUSD    float64      `json:"actual_cost_usd,omitempty"`
	EstimatedCostUSD float64      `json:"estimated_cost_usd,omitempty"`
	CostKnown        bool         `json:"cost_known"`
	OverrunRisk      bool         `json:"overrun_risk,omitempty"`
	Retries          int          `json:"retries,omitempty"`
	DurationMs       int64        `json:"duration_ms"`
	ErrorClass       ErrorClass   `json:"error_class,omitempty"`
	ErrorMsg         string       `json:"error_msg,omitempty"`
	VerifyStatus     VerifyStatus `json:"verify_status,omitempty"`
	RecordedAt       time.Time    `json:"recorded_at"`
}

// StageUsageSummary 是某个角色阶段（main/explore/summarizer/judge）的聚合统计。
type StageUsageSummary struct {
	Calls            int     `json:"calls"`
	InputTokens      int     `json:"input_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	CacheReadTokens  int     `json:"cache_read_tokens,omitempty"`
	ActualCostUSD    float64 `json:"actual_cost_usd,omitempty"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd,omitempty"`
	UnknownUsage     int     `json:"unknown_usage_calls,omitempty"`
	UnknownCost      int     `json:"unknown_cost_calls,omitempty"`
	InfraErrors      int     `json:"infra_errors,omitempty"`
	ModelFailures    int     `json:"model_failures,omitempty"`
	DurationMs       int64   `json:"duration_ms"`
}

// TaskUsageSummary 是单个任务全阶段的汇总指标（供对比单模型 vs 角色化搭配）。
type TaskUsageSummary struct {
	TaskID            string                          `json:"task_id"`
	Calls             int                             `json:"calls"`
	InputTokens       int                             `json:"input_tokens"`
	OutputTokens      int                             `json:"output_tokens"`
	CacheReadTokens   int                             `json:"cache_read_tokens,omitempty"`
	ActualCostUSD     float64                         `json:"actual_cost_usd"`
	EstimatedCostUSD  float64                         `json:"estimated_cost_usd,omitempty"`
	UnknownUsageCalls int                             `json:"unknown_usage_calls,omitempty"`
	UnknownCostCalls  int                             `json:"unknown_cost_calls,omitempty"`
	InfraErrors       int                             `json:"infra_errors,omitempty"`
	ModelFailures     int                             `json:"model_failures,omitempty"`
	TotalDurationMs   int64                           `json:"total_duration_ms"`
	VerifyStatus      VerifyStatus                    `json:"verify_status,omitempty"`
	ByStage           map[ModelRole]StageUsageSummary `json:"by_stage"`
}

// UsageLedger 是并发安全的全阶段统一调用计量账本。
type UsageLedger struct {
	mu       sync.RWMutex
	records  []UsageRecord
	onRecord func(UsageRecord)
}

// NewUsageLedger 创建空用量账本。
func NewUsageLedger() *UsageLedger {
	return &UsageLedger{}
}

// SetOnRecord 注册单条模型调用入账后的即时回调（用于崩溃前即时追加独立账单日志，V113-I04）。
func (l *UsageLedger) SetOnRecord(fn func(UsageRecord)) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onRecord = fn
	l.mu.Unlock()
}

// Record 写入一条模型调用记录，并按传入的 pricing 当场冻结计算费用。
func (l *UsageLedger) Record(rec UsageRecord, pricing ModelPricing) UsageRecord {
	if l == nil {
		return rec
	}
	if rec.CallID == "" {
		rec.CallID = nextUsageCallID()
	}
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = now()
	}
	if rec.UsageStatus == "" {
		rec.UsageStatus = UsageUnknown
	}
	if cost, ok := pricing.ComputeCost(rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens); ok {
		switch rec.UsageStatus {
		case UsageKnown:
			rec.ActualCostUSD = cost
			rec.CostKnown = true
		case UsageEstimated:
			rec.EstimatedCostUSD = cost
			rec.CostKnown = false
		default:
			rec.CostKnown = false
		}
	} else {
		rec.CostKnown = false
	}

	l.mu.Lock()
	l.records = append(l.records, rec)
	cb := l.onRecord
	l.mu.Unlock()
	if cb != nil {
		cb(rec)
	}
	return rec
}

// Records 返回所有已记录条目的副本。
func (l *UsageLedger) Records() []UsageRecord {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]UsageRecord, len(l.records))
	copy(out, l.records)
	return out
}

// Len 返回当前账本中的调用记录条数。
func (l *UsageLedger) Len() int {
	if l == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.records)
}

// Reset 清空当前账本记录（新建会话、清空会话、切换工作区时调用）。
func (l *UsageLedger) Reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.records = nil
	l.mu.Unlock()
}

// ReplaceRecords 用指定记录集合替换当前账本内容（恢复或切换历史会话时调用）。
func (l *UsageLedger) ReplaceRecords(recs []UsageRecord) {
	if l == nil {
		return
	}
	cp := make([]UsageRecord, len(recs))
	copy(cp, recs)
	l.mu.Lock()
	l.records = cp
	l.mu.Unlock()
}

// LoadUsageRecords 反序列化持久化的用量记录列表。
func LoadUsageRecords(data []byte) ([]UsageRecord, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var recs []UsageRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		return nil, err
	}
	return recs, nil
}

// TaskSummary 汇总指定 taskID 的全部模型调用消耗（taskID 为空时汇总全部记录）。
func (l *UsageLedger) TaskSummary(taskID string) TaskUsageSummary {
	if l == nil {
		return TaskUsageSummary{
			TaskID:  taskID,
			ByStage: map[ModelRole]StageUsageSummary{},
		}
	}
	l.mu.RLock()
	snap := make([]UsageRecord, len(l.records))
	copy(snap, l.records)
	l.mu.RUnlock()
	return SummarizeUsageRecords(snap, taskID, time.Time{})
}

// SessionSummary 汇总指定 sessionID 的全部模型调用消耗（将任务预算与对话账单分离）。
func (l *UsageLedger) SessionSummary(sessionID string) TaskUsageSummary {
	if l == nil {
		return TaskUsageSummary{
			ByStage: map[ModelRole]StageUsageSummary{},
		}
	}
	l.mu.RLock()
	var filtered []UsageRecord
	for _, r := range l.records {
		if sessionID == "" || r.SessionID == sessionID || (r.SessionID == "" && r.TaskID == sessionID) {
			filtered = append(filtered, r)
		}
	}
	l.mu.RUnlock()
	return SummarizeUsageRecords(filtered, "", time.Time{})
}

// SummarizeUsageRecords 对任意一组 UsageRecord 按 taskID 与起始时间过滤并汇总。
// taskID 为空表示不过滤任务；since 为零值表示不过滤时间。
func SummarizeUsageRecords(records []UsageRecord, taskID string, since time.Time) TaskUsageSummary {
	sum := TaskUsageSummary{
		TaskID:  taskID,
		ByStage: map[ModelRole]StageUsageSummary{},
	}
	for _, r := range records {
		if taskID != "" && r.TaskID != taskID {
			continue
		}
		if !since.IsZero() && (r.RecordedAt.IsZero() || r.RecordedAt.Before(since)) {
			continue
		}
		sum.Calls++
		sum.InputTokens += r.InputTokens
		sum.OutputTokens += r.OutputTokens
		sum.CacheReadTokens += r.CacheReadTokens
		sum.ActualCostUSD += r.ActualCostUSD
		sum.EstimatedCostUSD += r.EstimatedCostUSD
		sum.TotalDurationMs += r.DurationMs
		if r.UsageStatus == UsageUnknown {
			sum.UnknownUsageCalls++
		}
		if !r.CostKnown {
			sum.UnknownCostCalls++
		}
		switch r.ErrorClass {
		case ErrInfra:
			sum.InfraErrors++
		case ErrModel:
			sum.ModelFailures++
		}
		if r.VerifyStatus != VerifyNone {
			sum.VerifyStatus = r.VerifyStatus
		}

		st := sum.ByStage[r.Stage]
		st.Calls++
		st.InputTokens += r.InputTokens
		st.OutputTokens += r.OutputTokens
		st.CacheReadTokens += r.CacheReadTokens
		st.ActualCostUSD += r.ActualCostUSD
		st.EstimatedCostUSD += r.EstimatedCostUSD
		st.DurationMs += r.DurationMs
		if r.UsageStatus == UsageUnknown {
			st.UnknownUsage++
		}
		if !r.CostKnown {
			st.UnknownCost++
		}
		switch r.ErrorClass {
		case ErrInfra:
			st.InfraErrors++
		case ErrModel:
			st.ModelFailures++
		}
		sum.ByStage[r.Stage] = st
	}
	return sum
}

// SetTaskVerifyStatus 将最终验收状态写入该任务最近一条记录（便于聚合报表读取）。
func (l *UsageLedger) SetTaskVerifyStatus(taskID string, vs VerifyStatus) {
	if l == nil || vs == VerifyNone {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.records) - 1; i >= 0; i-- {
		if taskID == "" || l.records[i].TaskID == taskID {
			l.records[i].VerifyStatus = vs
			return
		}
	}
}

// MarshalJSON 序列化全部用量记录。
func (l *UsageLedger) MarshalJSON() ([]byte, error) {
	return json.MarshalIndent(l.Records(), "", "  ")
}

// ClassifyError 将模型调用错误区分为取消、基础设施/供应商错误、还是模型能力失败。
func ClassifyError(err error) ErrorClass {
	if err == nil {
		return ErrNone
	}
	if errors.Is(err, context.Canceled) {
		return ErrCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrInfra
	}
	low := strings.ToLower(err.Error())
	for _, kw := range []string{
		"provider http", "connection", "timeout", "eof", "reset by peer",
		"dns", "tls", "dial", "429", "500", "502", "503", "504",
		"rate limit", "overloaded", "gateway", "首字超时", "流式响应中断", "流在中途结束",
		"重试", "无法连接",
	} {
		if strings.Contains(low, kw) {
			return ErrInfra
		}
	}
	return ErrModel
}

// ProviderInfo 是可选接口，供 Model 适配器暴露所属供应商名（core 不依赖 llm）。
type ProviderInfo interface {
	ProviderName() string
}

func providerNameOf(m Model) string {
	if m == nil {
		return ""
	}
	if pi, ok := m.(ProviderInfo); ok {
		return pi.ProviderName()
	}
	return ""
}
