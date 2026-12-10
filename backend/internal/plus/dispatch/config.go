package dispatch

import (
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// Config 全局配置（单行 + 乐观锁）
type Config struct {
	Detect      bool `json:"detect"`      // 定时检测
	Apply       bool `json:"apply"`       // 权重设置生效（关掉时设置保留，线上按原来的规则分流量）
	Concurrency int  `json:"concurrency"` // 主动检测的全局并发
	FaultRuns   int  `json:"fault_runs"`  // 检测请求连续出错几次算「测不了」
	WorksKeep   int  `json:"works_keep"`  // 存档题每个 账号 × 模型 保留最近几份作品（只按份数，不按天数；生成失败的记录按 30 天清理）
	AuditDays   int  `json:"audit_days"`  // 操作日志保留天数
	// SameAsChannel 健康分和「渠道状态」用同一套规则（读渠道状态的配置）；关掉时用下面自己的
	SameAsChannel bool                `json:"same_as_channel"`
	Rules         channelstatus.Rules `json:"rules"`
	// Runtime 故障保护（只在「权重设置生效」打开时起作用）
	Runtime runtime.Config `json:"runtime"`
	// TimelineDays 账号履历保留天数
	TimelineDays int `json:"timeline_days"`
	// Billing 上游余额和实际倍率（用账号自己的 Key 只读读取上游）
	Billing BillingConfig `json:"billing"`
	// Auto 自动分配：按真实流量（等待时间、失败、成本）算每条线路上各账号的权重
	Auto AutoConfig `json:"auto"`
	// Gate 余额 / Key 闸门：明确读到余额用完或 Key 失效时停止给它分配
	Gate GateConfig `json:"gate"`
}

func DefaultConfig() Config {
	return Config{Detect: true, Apply: true, Concurrency: 4, FaultRuns: 3, WorksKeep: 20, AuditDays: 30,
		SameAsChannel: true, Rules: channelstatus.DefaultRules(), Runtime: runtime.DefaultConfig(), TimelineDays: 180,
		Billing: DefaultBillingConfig(), Auto: DefaultAutoConfig(), Gate: DefaultGateConfig()}
}

func (c *Config) normalize() error {
	d := DefaultConfig()
	if c.Concurrency <= 0 || c.Concurrency > 32 {
		c.Concurrency = d.Concurrency
	}
	if c.FaultRuns <= 0 || c.FaultRuns > 50 {
		c.FaultRuns = d.FaultRuns
	}
	if c.WorksKeep <= 0 {
		c.WorksKeep = d.WorksKeep
	}
	if c.WorksKeep > 500 {
		c.WorksKeep = 500
	}
	if c.AuditDays <= 0 {
		c.AuditDays = d.AuditDays
	}
	if c.AuditDays > 3650 {
		c.AuditDays = 3650
	}
	if c.TimelineDays <= 0 {
		c.TimelineDays = d.TimelineDays
	}
	if c.TimelineDays > 3650 {
		c.TimelineDays = 3650
	}
	c.Runtime.Normalize()
	c.Billing.Normalize()
	c.Auto.Normalize()
	c.Gate.Normalize()
	r := &c.Rules
	if r.UpMin == 0 && r.WarnMin == 0 && r.MinSample == 0 {
		*r = channelstatus.DefaultRules()
	}
	r.Normalize() // 旧配置的缓存权重去掉后按比例换算
	if err := r.Validate(); err != nil {
		return fmt.Errorf("%w：%v", ErrInvalid, err)
	}
	return nil
}
