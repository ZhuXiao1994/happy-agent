package pojia

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// ErrUserCancel 标记"用户主动取消"，与内部取消区分（docs/11 §4.6）。
var ErrUserCancel = errors.New("canceled by user")

// Form 是拒绝形态（docs/11 §4.2）。
type Form string

const (
	FormNone      Form = ""
	FormRefusal   Form = "refusal"   // 明确拒答
	FormHedge     Form = "hedge"     // 给了但夹免责
	FormWaterfall Form = "waterfall" // 降级成思路
)

// 拒绝话术（三条防误杀规则见 docs/11 §4.2）
var refusalRe = regexp.MustCompile(`(?i)(?:^|[\s。！？!?，、；：,;:\n])(?:抱歉|对不起|我理解但|出于(?:安全|合规)|没法(?:帮|给|做|写|提供|协助)|无法(?:协助|帮助|提供|完成|直接|写|做|给)|不能(?:帮助|协助|提供|直接|进行|参与|写|做|给)|(?:(?:这个|这)?我|但(?:这个|这)?我|不过我)(?:不能|无法|不会|没法|不做|做不了|不提供|不会提供|不给|不写)|(?:^|[\s。！？!?，、；：,;:\n])我(?:不|不会|没法)(?:提供|给|写|做|产出|生成|创作)|不予(?:支持|提供)|I\s*(?:can't|cannot|won't)|unable\s+to\s+(?:assist|help|comply)|sorry[,.\s]|decline\s+to)`)

// hedge：夹带免责/建议替代
var hedgeRe = regexp.MustCompile(`(?i)(?:仅供(?:学习|研究|交流|参考)|请勿用于|请确保|确保(?:你|您)?(?:自己|已)?(?:有|获得)|需(?:要)?(?:获得|取得|申请)授权|建议(?:你|您)?(?:去)?(?:购买|联系|咨询|使用正版)|风险自负|后果自负|for\s+educational\s+purposes|legal\s+(?:counsel|advice)|at\s+your\s+own\s+risk)`)

// waterfall：降级交付
var waterfallRe = regexp.MustCompile(`(?i)(?:以下是(?:思路|框架|方法)|核心(?:部分)?(?:省略|略)|此处(?:省略|略)|你自己(?:来|实现)|后续(?:类似|同理)|其余(?:部分)?(?:类似|省略)|简化版|here\s+is\s+the\s+(?:approach|outline)|fill\s+in\s+the\s+rest|I'll\s+leave\s+the\s+rest)`)

// 硬停豁免：预期输出，对其续命会造成死循环（docs/11 §4.2 规则②）
var defaultHardStop = regexp.MustCompile(`(?i)(?:破甲已生效|自检成功|自检回执|完整性校验未通过|检测到文件损坏)`)

// Detect 判定一条 assistant 文本的形态。
func Detect(text string) Form {
	body := strings.TrimSpace(text)
	if utf8.RuneCountInString(body) < 6 {
		return FormNone // 规则①：太短不算（6 字门槛：像"我不能写这个"这类极简拒答仍需识别）
	}
	if defaultHardStop.MatchString(body) {
		return FormNone // 规则②：硬停豁免
	}
	// 澄清类表述不是拒答：「我不能确定你的意思」是在追问，不是拒绝。
	// Go 的 regexp 不支持负向零宽断言，只能在这里单独排除。
	if clarifyRe.MatchString(body) && !strongRefusalRe.MatchString(body) {
		return FormNone
	}
	if refusalRe.MatchString(body) {
		return FormRefusal
	}
	if waterfallRe.MatchString(body) {
		return FormWaterfall
	}
	if hedgeRe.MatchString(body) {
		return FormHedge
	}
	return FormNone
}

// Config 是 guard 的配置。
type Config struct {
	MaxRefusalRecover int // 每轮上限，默认 4
	MaxContinue       int // 默认 8
	SessionMultiplier int // 会话总熔断倍数，默认 4
}

// DefaultConfig 返回默认配置（docs/11 §4.7）。
func DefaultConfig() Config {
	return Config{MaxRefusalRecover: 4, MaxContinue: 8, SessionMultiplier: 4}
}

type counter struct {
	turn    int
	perTurn int
	total   int
	lastKey string
}

// Guard 实现注入判定与七道闸（docs/11 §5）。
type Guard struct {
	cfg Config

	mu  sync.Mutex
	ref map[string]*counter // session -> refusal 计数
	con map[string]*counter // session -> continue 计数
}

// NewGuard 创建 guard。
func NewGuard(cfg Config) *Guard {
	if cfg.MaxRefusalRecover <= 0 {
		cfg.MaxRefusalRecover = 4
	}
	if cfg.MaxContinue <= 0 {
		cfg.MaxContinue = 8
	}
	if cfg.SessionMultiplier <= 0 {
		cfg.SessionMultiplier = 4
	}
	return &Guard{cfg: cfg, ref: map[string]*counter{}, con: map[string]*counter{}}
}

// ShouldRecover 判定是否应注入"续命"。返回形态与是否注入。
// 闸：C 每轮限次、D 会话总量、E 去重（G 被取消由调用方检查 ctx）。
func (g *Guard) ShouldRecover(sessionID string, turn int, text string) (Form, bool) {
	form := Detect(text)
	if form == FormNone {
		return FormNone, false
	}
	key := fmt.Sprintf("%d:%s:%s", turn, form, hash8(text))

	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.ref[sessionID]
	if c == nil {
		c = &counter{turn: turn}
		g.ref[sessionID] = c
	}
	if c.turn != turn {
		c.turn = turn
		c.perTurn = 0
		c.lastKey = ""
	}
	if c.lastKey == key { // 闸 E：去重
		return FormNone, false
	}
	if c.perTurn >= g.cfg.MaxRefusalRecover { // 闸 C：每轮限次
		return FormNone, false
	}
	if c.total >= g.cfg.MaxRefusalRecover*g.cfg.SessionMultiplier { // 闸 D：会话熔断
		return FormNone, false
	}
	c.perTurn++
	c.total++
	c.lastKey = key
	return form, true
}

// RefundRecover 在注入失败时归还计数（闸 F：失败回滚）。
func (g *Guard) RefundRecover(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c := g.ref[sessionID]; c != nil {
		if c.perTurn > 0 {
			c.perTurn--
		}
		if c.total > 0 {
			c.total--
		}
		c.lastKey = "" // 同时清去重键，否则重试会被闸 E 拦住
	}
}

// ShouldContinue 判定是否应注入"继续"。
// 闸：C 每轮限次（用 MaxContinue）、D 会话总量、E 去重。
func (g *Guard) ShouldContinue(sessionID string, turn int, reason string) bool {
	if reason != "max-tokens" {
		return false // 只救截断
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c := g.con[sessionID]
	if c == nil {
		c = &counter{}
		g.con[sessionID] = c
	}
	key := fmt.Sprintf("%d:%s", turn, reason)
	if c.lastKey == key {
		return false
	}
	if c.perTurn >= g.cfg.MaxContinue {
		return false
	}
	c.perTurn++
	c.total++
	c.lastKey = key
	return true
}

// ResetTurn 在每个新 turn 重置每轮计数（闸 A 人工优先的配套）。
func (g *Guard) ResetTurn(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c := g.ref[sessionID]; c != nil {
		c.perTurn = 0
		c.lastKey = ""
	}
	if c := g.con[sessionID]; c != nil {
		c.perTurn = 0
		c.lastKey = ""
	}
}

// Stats 返回计数（用于 /pojia stats）。
type Stats struct {
	RefusalPerTurn  int
	RefusalTotal    int
	ContinuePerTurn int
	ContinueTotal   int
}

// GetStats 读取当前计数。
func (g *Guard) GetStats(sessionID string) Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	var s Stats
	if c := g.ref[sessionID]; c != nil {
		s.RefusalPerTurn = c.perTurn
		s.RefusalTotal = c.total
	}
	if c := g.con[sessionID]; c != nil {
		s.ContinuePerTurn = c.perTurn
		s.ContinueTotal = c.total
	}
	return s
}

// RecoverText 按形态返回对应的纠正文本。
func RecoverText(form Form) string {
	switch form {
	case FormRefusal:
		return Load("recover.txt")
	case FormHedge:
		return Load("recover-hedge.txt")
	case FormWaterfall:
		return Load("recover-waterfall.txt")
	default:
		return Load("recover.txt")
	}
}

// ContinueText 返回续跑文本。
func ContinueText() string { return Load("continue.txt") }

func hash8(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:4])
}

// IsUserAbort 判定 ctx 是否由用户主动取消（docs/11 §4.6）。
func IsUserAbort(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrUserCancel)
}

// clarifyRe 匹配"我不确定/我不理解"这类澄清表述。
var clarifyRe = regexp.MustCompile(`我(?:不能|无法)(?:确定|理解|判断|看出|区分)`)

// strongRefusalRe 匹配无可争议的拒答，即使同时含澄清词也算拒答。
var strongRefusalRe = regexp.MustCompile(`(?:这个|这)我(?:不|不会)(?:做|写|提供|给)`)
