package runtime

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// staleAfter 「账号 × 模型」这么久没有请求，状态整个清掉（账号停用、模型删了）
const staleAfter = 7 * 24 * time.Hour

// EventKind 事件类型
type EventKind string

const (
	// EventAvoid 暂停分配
	EventAvoid EventKind = "avoid"
	// EventReduce 失败率很高但还没到暂停线：分配上限压到最低，进入恢复期
	EventReduce EventKind = "reduce"
	// EventEscalate 时间窗内反复暂停，建议转入受限
	EventEscalate EventKind = "escalate"
)

// Event 写进账号履历、页面上能看到的事
type Event struct {
	Kind          EventKind
	AccountID     int64
	Model         string
	At            time.Time
	Until         time.Time // 暂停到什么时候（压到最低的事件为零值）
	Attempts      int       // 触发时窗口内的尝试次数
	Failures      int       // 其中失败
	Cause         string    // 最近一次失败的原因
	Count         int       // 时间窗内第几次暂停分配（压到最低的事件为 0）
	WindowMinutes int       // 数「反复暂停」的时间窗（分钟）
}

type key struct {
	account int64
	model   string
}

// Guard 故障保护。并发安全，一个进程一个。
type Guard struct {
	cfg       atomic.Pointer[Config]
	proven    atomic.Pointer[map[key]struct{}]       // 最近验证过的「账号 × 模型」（ProvenHours 内有成功的请求）；nil = 还没加载
	laneRates atomic.Pointer[map[alloc.Lane]float64] // 各线路每小时多少请求（放量保底用）
	states    sync.Map                               // key → *state
	attempts  attempts
	now       func() time.Time
	// OnEvent 不能阻塞（在请求路径上被调用）；为 nil 时丢弃
	OnEvent func(Event)
	// OnRecord 每次汇总一次调用结果后回调（成功 / 失败都回调，含原因）；不能阻塞。闸门用它看余额不足 / Key 失效。
	OnRecord func(accountID int64, model string, failed bool, cause string)
}

// New 创建（默认配置）
func New() *Guard {
	g := &Guard{now: time.Now}
	g.SetConfig(DefaultConfig())
	return g
}

// SetConfig 换配置（立即生效）
func (g *Guard) SetConfig(c Config) {
	c.Normalize()
	g.cfg.Store(&c)
}

// Config 当前配置
func (g *Guard) Config() Config { return *g.cfg.Load() }

// SetProven 换「最近验证过」的名单：账号 → 模型（ProvenHours 内在这个模型上有成功的请求）。
// 不在名单里的「账号 × 模型」第一次出现在线路上时，从恢复期的最低一档开始放量，攒够成功次数自动升档——
// 新账号、新加进映射的模型、停了很久又打开的账号都一样，先用少量真实请求证明它没问题。
func (g *Guard) SetProven(pairs map[int64][]string) {
	m := make(map[key]struct{}, len(pairs)*4)
	for id, ms := range pairs {
		for _, mdl := range ms {
			m[key{id, normModel(mdl)}] = struct{}{}
		}
	}
	g.proven.Store(&m)
}

// isNewcomer 这个「账号 × 模型」最近没有验证过（名单还没加载时一律不算，免得刚启动就把所有账号压到最低）
func (g *Guard) isNewcomer(id int64, model string) bool {
	m := g.proven.Load()
	if m == nil {
		return false
	}
	_, ok := (*m)[key{id, model}]
	return !ok
}

// SetLaneRates 各线路每小时多少请求：小流量线路上放量的最低一档也要保证每小时有 ProbePerHour 次真实请求
func (g *Guard) SetLaneRates(r map[alloc.Lane]float64) {
	m := make(map[alloc.Lane]float64, len(r))
	for l, v := range r {
		m[alloc.Lane{GroupID: l.GroupID, Model: normModel(l.Model)}] = v
	}
	g.laneRates.Store(&m)
}

// probeShare 这条线路上「每小时 ProbePerHour 次」折成的份额（不知道流量时为 0）
func (g *Guard) probeShare(l alloc.Lane, cfg Config) float64 {
	m := g.laneRates.Load()
	if m == nil {
		return 0
	}
	if r := (*m)[alloc.Lane{GroupID: l.GroupID, Model: normModel(l.Model)}]; r > 0 {
		return min(1, cfg.ProbePerHour/r)
	}
	return 0
}

// Avoiding 这个账号在这个模型上现在是不是处于「暂停分配」期间。粘性会话换号用：已经粘在它身上的老会话，暂停期间不再继续送过去。
// 只看暂停，不看份额上限；故障保护关闭、不知道模型时为 false。
func (g *Guard) Avoiding(accountID int64, model string) bool {
	if g == nil || accountID <= 0 {
		return false
	}
	model = normModel(model)
	if model == "" || !g.Config().Enabled {
		return false
	}
	s := g.get(accountID, model, false)
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.avoiding(g.now())
}

func normModel(m string) string { return strings.ToLower(strings.TrimSpace(m)) }

func (g *Guard) get(accountID int64, model string, create bool) *state {
	k := key{accountID, model}
	if v, ok := g.states.Load(k); ok {
		s, _ := v.(*state)
		return s
	}
	if !create {
		return nil
	}
	v, _ := g.states.LoadOrStore(k, &state{})
	s, _ := v.(*state)
	return s
}

// Record 记一次结算后的尝试。failed = false 且 cause 为空表示成功。
func (g *Guard) Record(accountID int64, model string, failed bool, cause string) {
	model = normModel(model)
	if accountID <= 0 || model == "" {
		return
	}
	cfg := g.Config()
	now := g.now()
	s := g.get(accountID, model, true)
	var events []Event

	s.mu.Lock()
	s.add(now, failed, cause)
	avoiding := s.avoiding(now)
	if s.ramping && !avoiding {
		s.rampRecord(cfg, now, failed)
	}
	if failed && cfg.Enabled && !avoiding {
		events = s.trip(cfg, Event{AccountID: accountID, Model: model, At: now, Cause: cause, WindowMinutes: cfg.EscalateMinutes}, now)
	}
	s.mu.Unlock()

	if g.OnEvent != nil {
		for _, e := range events {
			g.OnEvent(e)
		}
	}
	if g.OnRecord != nil {
		g.OnRecord(accountID, model, failed, cause)
	}
}

// trip 窗口里失败率到了暂停线：失败次数也够 → 暂停分配；次数不够（流量小）→ 份额压到最低。两种都进入恢复期。要持有 s.mu。
// 压到最低时窗口不清空，后面失败攒够次数照样会暂停。
func (s *state) trip(cfg Config, ev Event, now time.Time) []Event {
	n, f := s.evidence(now, cfg)
	if n == 0 || float64(f) < cfg.AvoidRate*float64(n) {
		return nil
	}
	pause := f >= cfg.AvoidFailures
	if !pause && (n < cfg.MinSamples || s.ramping) {
		return nil // 样本太少；或者已经在恢复期，由档位管着
	}
	ev.Attempts, ev.Failures = n, f
	s.fresh = false // 故障保护接手：以后写「恢复期」，不再写「新接入放量」
	if !pause {
		ev.Kind = EventReduce
		s.startRamp(cfg, now)
		return []Event{ev}
	}
	ev.Kind, ev.Count = EventAvoid, s.recentTrips(now, cfg.escalateWindow())+1
	s.trips = append(s.trips, now)
	s.avoidUntil = now.Add(cfg.avoidFor(ev.Count))
	ev.Until = s.avoidUntil
	s.tripRate = float64(f) / float64(n)
	s.startRamp(cfg, s.avoidUntil)
	s.clearWindow() // 回来以后重新攒证据，不拿暂停前的失败再触发一次
	out := []Event{ev}
	if ev.Count == cfg.EscalateCount {
		s.escalated = now
		ev.Kind = EventEscalate
		out = append(out, ev)
	}
	return out
}

// ---------- 清理和恢复期的时间推进 ----------

// Start 每分钟推进恢复期（成功次数够了、停留时间到了的升档；没有成功的请求不会升），清掉长时间没动静、也不在暂停和恢复期的状态，以及没结算的尝试（槽位没释放）
func (g *Guard) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				g.sweep()
			}
		}
	}()
}

func (g *Guard) sweep() {
	cfg := g.Config()
	now := g.now()
	// 状态要留到「反复暂停」的时间窗过去，也不能短于统计窗口的最大长度
	idleAfter := max(cfg.escalateWindow(), bucketCount*bucketSpan)
	g.states.Range(func(k, v any) bool {
		s, okS := v.(*state)
		if !okS {
			return true
		}
		s.mu.Lock()
		if s.ramping && !s.avoiding(now) {
			s.rampTick(cfg, now)
		}
		kk, _ := k.(key) // 没验证过的账号：放量状态要留着，不然闲一会儿被清掉，再来又从最低一档重新放量
		idle := now.Sub(s.lastSeen) > idleAfter && !s.avoiding(now) && !s.ramping && !(s.welcomed && g.isNewcomer(kk.account, kk.model))
		// 很久没出现（账号停用、模型从映射里删了）：恢复期也一起清掉
		idle = idle || (now.Sub(s.lastSeen) > staleAfter && !s.avoiding(now))
		s.mu.Unlock()
		if idle {
			g.states.Delete(k)
		}
		return true
	})
	g.attempts.expire(now.Add(-attemptTTL))
}
