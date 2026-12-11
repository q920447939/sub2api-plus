package dispatch

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/hook"
)

// 用例只依赖这些端口，实现在 repo_*.go（原生 SQL），单测可以替换。

// ConfigStore 全局配置
type ConfigStore interface {
	LoadConfig(ctx context.Context) (Config, int64, error)
	SaveConfig(ctx context.Context, cfg Config, expectVer int64) (int64, error)
}

// SetupStore 检测项 / 计划
type SetupStore interface {
	ListItems(ctx context.Context) ([]Item, error)
	SaveItem(ctx context.Context, it Item) (int64, error)
	DeleteItem(ctx context.Context, id int64) error
	ListPlans(ctx context.Context) ([]Plan, error)
	SavePlan(ctx context.Context, p Plan) (int64, error)
	DeletePlan(ctx context.Context, id int64) error
}

// RunFilter 检测记录查询
type RunFilter struct {
	ItemID    int64
	PlanID    int64
	AccountID int64
	CredKeys  []string
	Model     string
	Outcome   string
	Since     time.Time
	Limit     int
	BeforeID  int64
}

// RunStat 一段时间内的检测次数和花费（检测项 × 账号 × 模型 × 结果）
type RunStat struct {
	ItemID    int64  `json:"item_id"`
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
	Outcome   string `json:"outcome"`
	N         int    `json:"n"`
	Tokens    int64  `json:"tokens"`
}

// RunStore 检测记录 + 队列
type RunStore interface {
	Enqueue(ctx context.Context, r Run) (int64, bool, error) // 同一 检测项 × 凭证 × 模型 已在排队 / 运行时不重复排
	// EnqueueBatch 手动批量检测：单事务插入一批（允许同一 账号 × 模型 重复），返回每行 id
	EnqueueBatch(ctx context.Context, runs []Run) ([]int64, error)
	ClaimDuePlans(ctx context.Context, now time.Time, limit int) ([]Plan, error)
	StartQueued(ctx context.Context, limit int) ([]Run, error)
	CountRunning(ctx context.Context) (int, error)
	CountQueued(ctx context.Context) (int, error)
	OldestQueued(ctx context.Context) (time.Time, error)
	FinishRun(ctx context.Context, id int64, res ExecResult, durationMs int) error
	FailStale(ctx context.Context, startedBefore time.Time, msg string) (int64, error)
	GetRun(ctx context.Context, id int64) (*Run, error)
	ListRuns(ctx context.Context, f RunFilter) ([]Run, error)
	// RecentRuns 每个 检测项 × 凭证 × 模型 最近 perKey 条已结束的记录（不含题面和回答）
	RecentRuns(ctx context.Context, perKey int) ([]Run, error)
	RunStats(ctx context.Context, since time.Time) ([]RunStat, error)
	LastRunAt(ctx context.Context) (map[string]time.Time, error) // 检测项|凭证|模型 → 最近一次排队时间
	// PruneRuns 清理检测记录：存档成功的作品每个 检测项 × 凭证 × 模型 只留最近 keepWorks 份（不看时间），其余的按时间清理
	PruneRuns(ctx context.Context, before time.Time, keepWorks int) error
}

// AllocHistoryStore 线路份额历史（自动分配每次写库时留下的快照，用于页面画曲线）
type AllocHistoryStore interface {
	AllocHistory(ctx context.Context, groupID int64, model string, since time.Time) ([]AllocHistoryPoint, error)
}

// Ignore 标为误报
type Ignore struct {
	CredKey   string    `json:"-"`
	Model     string    `json:"model"`
	ItemID    int64     `json:"item_id"`
	UpToRun   int64     `json:"up_to_run"`
	Operator  string    `json:"operator"`
	CreatedAt time.Time `json:"created_at"`
}

// IgnoreStore 误报标记
type IgnoreStore interface {
	ListIgnores(ctx context.Context) ([]Ignore, error)
	SetIgnore(ctx context.Context, ig Ignore, actor Actor) error
	DeleteIgnore(ctx context.Context, credKey, model string, itemID int64) error
}

// Rule 人工基准（account × group × model），执行层和预计都按它算份额（见 lanes.go、alloc 包）
type Rule struct {
	AccountID   int64       `json:"account_id"`
	GroupID     int64       `json:"group_id"`
	Model       string      `json:"model"`  // 空 = 这个分组里它的全部模型
	Weight      float64     `json:"weight"` // 基准权重；0 = 零权重（不分份额，排在名单最后）
	Hard        bool        `json:"hard"`   // 权重 0 时全停：连零权重也不接
	LockedUntil *time.Time  `json:"locked_until,omitempty"`
	Pct         *float64    `json:"pct,omitempty"`         // 保存时它在这个分组预计承接的百分比（展示用）
	Source      string      `json:"source"`                // manual | auto
	ExpiresAt   *time.Time  `json:"expires_at,omitempty"`  // 人工设定到期自动失效（空 = 一直有效）
	Detail      *AutoDetail `json:"auto_detail,omitempty"` // 自动权重是怎么算出来的
	RecordID    *int64      `json:"record_id,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
}

// Auto 不是人设的（自动权重；旧版的初始基线也算）：人工设定永远优先于它
func (r Rule) Auto() bool { return r.Source != SourceManual }

// 规则的来源
const (
	SourceManual  = "manual"  // 人在调权弹层里设的
	SourceAuto    = "auto"    // 系统按真实流量算的自动权重（plus_dispatch_auto）
	SourceMigrate = "migrate" // 旧版：切换到分配表时按近 7 天实际占比写的初始值（迁移 273 已删掉，读到时按自动权重对待）
)

func (r Rule) key() ruleKey { return ruleKey{r.AccountID, r.GroupID, r.Model} }

type ruleKey struct {
	Account int64
	Group   int64
	Model   string
}

// RuleState 记录里某个分组「改之前 / 改之后」的设置；nil = 正常
//
// 切换到分配表之前的记录存的是 share（线路上的比例），语义不同：读出来时 share 映射到 weight 只为了展示
// （暂停 = ≤0、比例看 pct），并标 Legacy，这样的记录不能恢复原样。
type RuleState struct {
	Weight float64  `json:"weight"`
	Hard   bool     `json:"hard"`
	Pct    *float64 `json:"pct,omitempty"`
	Legacy bool     `json:"legacy,omitempty"`
}

// UnmarshalJSON 兼容切换前的记录（只有 share）
func (s *RuleState) UnmarshalJSON(b []byte) error {
	var raw struct {
		Weight *float64 `json:"weight"`
		Share  *float64 `json:"share"`
		Hard   bool     `json:"hard"`
		Pct    *float64 `json:"pct"`
		Legacy bool     `json:"legacy"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*s = RuleState{Hard: raw.Hard, Pct: raw.Pct, Legacy: raw.Legacy}
	switch {
	case raw.Weight != nil:
		s.Weight = *raw.Weight
	case raw.Share != nil:
		s.Weight, s.Legacy = *raw.Share, true
	}
	return nil
}

// RecordGroup 一次调整在一个分组上的变化
type RecordGroup struct {
	GroupID int64      `json:"group_id"`
	From    *RuleState `json:"from"`
	To      *RuleState `json:"to"`
}

// Legacy 切换到分配表之前的记录
func (r Record) Legacy() bool {
	for _, g := range r.Groups {
		if (g.From != nil && g.From.Legacy) || (g.To != nil && g.To.Legacy) {
			return true
		}
	}
	return len(r.Side) > 0
}

// RecordSide 同组里被连带改动的其他账号（只有切换到分配表之前的记录有：现在调一个账号只改它自己的权重）
type RecordSide struct {
	AccountID int64      `json:"account_id"`
	GroupID   int64      `json:"group_id"`
	Model     string     `json:"model"`
	From      *RuleState `json:"from"`
	To        *RuleState `json:"to"`
}

// RecordPredict 保存时的预计
type RecordPredict struct {
	GroupID int64   `json:"group_id"`
	Now     float64 `json:"now"`
	Next    float64 `json:"next"`
}

// Record 调整记录
type Record struct {
	ID         int64           `json:"id"`
	AccountID  int64           `json:"account_id"`
	Model      string          `json:"model"`
	Kind       string          `json:"kind"` // adjust | restore | undo
	Note       string          `json:"note"`
	Groups     []RecordGroup   `json:"groups"`
	Side       []RecordSide    `json:"side"`
	Predicted  []RecordPredict `json:"predicted"`
	UndoneAt   *time.Time      `json:"undone_at,omitempty"`
	OperatorID *int64          `json:"-"`
	Operator   string          `json:"operator"`
	CreatedAt  time.Time       `json:"created_at"`
}

// RuleStore 权重设置 + 调整记录
type RuleStore interface {
	ListRules(ctx context.Context) ([]Rule, error)
	// ApplyRecord 事务内：写记录 + 把规则改成 next（只动 touched 里的键），可选把 undoID 标为已恢复
	ApplyRecord(ctx context.Context, rec Record, touched []ruleKey, next []Rule, undoID int64) (int64, error)
	ListRecords(ctx context.Context, accountID int64, limit int) ([]Record, error)
	GetRecord(ctx context.Context, id int64) (*Record, error)
	hook.RulesLoader
}

// AuditEntry 操作记录
type AuditEntry struct {
	ID         int64     `json:"id"`
	OperatorID *int64    `json:"operator_id,omitempty"`
	Operator   string    `json:"operator"`
	Action     string    `json:"action"`
	TargetType string    `json:"target_type"` // weight | detect | config
	TargetID   string    `json:"target_id"`
	Summary    string    `json:"summary"`
	Before     any       `json:"before,omitempty"`
	After      any       `json:"after,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// AuditFilter 操作记录查询
type AuditFilter struct {
	TargetType string
	Keyword    string
	Page       int
	PageSize   int
}

// AuditStore 操作记录
type AuditStore interface {
	AddAudit(ctx context.Context, e AuditEntry) error
	ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, int64, map[string]int64, error)
	OperatorEmail(ctx context.Context, userID int64) string
	PruneAudit(ctx context.Context, before time.Time) error
}

// GateStore 余额 / Key 闸门的证据和人工确认
type GateStore interface {
	LoadGateStates(ctx context.Context) ([]GateState, error)
	SaveGateEvidence(ctx context.Context, ev GateEvidence) error
	DeleteGateEvidence(ctx context.Context, accountID int64) error
	SaveGateAck(ctx context.Context, accountID int64, until time.Time, operatorID int64, operator string) error
	DeleteGateAck(ctx context.Context, accountID int64) error
}

var _ GateStore = (*Repository)(nil)
