package dispatch

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// PolicyRegistry 执行层和页面共用的系统层注册表：
//
//	线路冷却 → 闸门（余额 / Key）→ 故障保护
//
// 只做收紧（alloc.guard 保证），所以顺序只影响「谁先看到什么」，不会互相放宽。
// Avoiding 只委托故障保护：闸门和冷却如果把整条线路都判成「暂停」，上游会清空候选名单直接 503。

type reasoner interface {
	Reason(l alloc.Lane, accountID int64) *Reason
}

type PolicyRegistry struct {
	Repo  *Repository   // Refresh 读库（冷却、闸门状态）
	cold  *LaneCooldown // 线路冷却（Explain / 写入方直接用）
	gate  *AccountGate  // 余额 / Key 闸门
	guard *runtime.Guard
	sys   []alloc.Layer // 除 guard 外的系统层，按顺序
}

// NewPolicy 组装系统层。extra 按传入顺序排在冷却之后、故障保护之前。
func NewPolicy(guard *runtime.Guard, cold *LaneCooldown, extra ...alloc.Layer) *PolicyRegistry {
	p := &PolicyRegistry{guard: guard, cold: cold}
	if cold != nil {
		p.sys = append(p.sys, cold)
	}
	for _, l := range extra {
		if g, ok := l.(*AccountGate); ok {
			p.gate = g
		}
		p.sys = append(p.sys, l)
	}
	return p
}

func (p *PolicyRegistry) Name() string { return "调度策略" }

func (p *PolicyRegistry) Apply(l alloc.Lane, es []alloc.Entry, n *alloc.Notes) {
	if p == nil {
		return
	}
	prev := make([]alloc.Entry, len(es))
	for _, layer := range p.sys {
		copy(prev, es)
		layer.Apply(l, es, n)
		alloc.Clamp(prev, es) // 组合层内部也逐层钳制：后一层不能放宽前一层
		n.Layer(layer.Name())
	}
	if p.guard != nil {
		copy(prev, es)
		p.guard.Apply(l, es, n)
		alloc.Clamp(prev, es)
		n.Layer(p.guard.Name())
	}
}

// Avoiding 只认故障保护（见文件头：全部暂停会变成 503）
func (p *PolicyRegistry) Avoiding(accountID int64, model string) bool {
	return p != nil && p.guard != nil && p.guard.Avoiding(accountID, model)
}

// Describe 这条线路上这个账号的完整原因链（优先级从高到低由调用方排序）
func (p *PolicyRegistry) Describe(l alloc.Lane, accountID int64) []Reason {
	if p == nil {
		return nil
	}
	var out []Reason
	for _, layer := range p.sys {
		if r, ok := layer.(reasoner); ok {
			if x := r.Reason(l, accountID); x != nil {
				out = append(out, *x)
			}
		}
	}
	// 故障保护只有 alloc.Layer 接口，不实现 reasoner；份额被压低的说明已经作为 step 记进 Trace，
	// 这里补的是需要单独上色的三种：暂停分配 / 放量中 / 反复失败。
	if p.guard != nil {
		if st, ok := p.guard.Status(accountID, l.Model); ok {
			if x := guardReason(st, p.guard.Now()); x != nil {
				out = append(out, *x)
			}
		}
	}
	return out
}

// guardReason 故障保护现在对「账号 × 模型」做了什么（没有需要单独展示的返回 nil）。
func guardReason(st runtime.Status, now time.Time) *Reason {
	win := fmt.Sprintf("最近 %d 次请求失败 %d 次", st.Attempts, st.Failures)
	switch {
	case st.AvoidUntil != nil && st.AvoidUntil.After(now):
		return &Reason{Code: ReasonGuardAvoid,
			Detail: fmt.Sprintf("近期故障集中（%s），暂停分配至 %s", win, st.AvoidUntil.Local().Format("15:04")),
			Until:  st.AvoidUntil}
	case st.Ramping:
		what := "恢复期"
		if st.Fresh {
			what = "新接入放量"
		}
		return &Reason{Code: ReasonGuardRamp,
			Detail: fmt.Sprintf("%s第 %d/%d 档，分配上限 %.0f%%，攒够成功次数自动升档", what, st.Tier, st.Tiers, st.TierCap*100)}
	case st.EscalatedAt != nil:
		return &Reason{Code: ReasonGuardEscalate,
			Detail: fmt.Sprintf("时间窗内已暂停分配 %d 次，建议人工查看", st.AvoidsHour)}
	}
	return nil
}

// SetGateConfig 换闸门配置（和故障保护一起随规则刷新，保存配置时也走这里）。
// 漏掉这一句时，热路径、Explain、Board 永远用写死的 DefaultGateConfig：管理端关不掉保护，也切不到 block。
func (p *PolicyRegistry) SetGateConfig(cfg GateConfig) {
	if p == nil || p.gate == nil {
		return
	}
	p.gate.SetConfig(cfg)
}

// Refresh 随规则一起每 10 秒刷新（rulesLoader 调用）；失败保留上一次状态。
func (p *PolicyRegistry) Refresh(ctx context.Context) {
	if p == nil || p.Repo == nil {
		return
	}
	if p.cold != nil {
		if list, err := p.Repo.ListActiveCooldowns(ctx); err != nil {
			log.Printf("[plus.dispatch] 读取线路冷却: %v", err)
		} else {
			p.cold.Set(list)
		}
	}
	if p.gate != nil {
		if list, err := p.Repo.LoadGateStates(ctx); err != nil {
			log.Printf("[plus.dispatch] 读取闸门证据: %v", err)
		} else {
			p.gate.Set(list)
		}
	}
}
