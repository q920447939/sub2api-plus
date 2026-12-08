package runtime

import (
	"sync"
	"time"
)

// 一次尝试 = 一个请求在一个账号上占着槽位的这段时间。
//
//	开始：抢到槽位（Begin）
//	失败：期间上游记了一条能归到账号身上的失败（Fail）
//	结算：释放槽位（Attempt.End）——期间失败过 → 失败；客户端取消 → 不计；否则成功
//
// 客户端取消一律不计：释放槽位时拿不到「首字到了没有」，把「等了很久才断开」算失败会把用户按 Esc 打断长输出也算进去。
// 卡住不出字的账号靠上游的首字超时（gateway.openai_first_output_timeout_seconds 等）：超时会记一条失败并换号，这里照常计入。

const attemptTTL = 30 * time.Minute // 槽位一直没释放（不该发生）时多久丢掉

type attemptKey struct {
	request string
	account int64
}

// Attempt 一次尝试
type Attempt struct {
	g       *Guard
	key     attemptKey
	model   string
	started time.Time

	mu     sync.Mutex
	cause  string // 非空 = 期间失败过
	failed bool
	lane   bool // 期间有过线路级失败（这个账号接不了这个模型）：不算账号的成败，也不能当成功
	ended  bool
}

type attempts struct {
	mu   sync.Mutex
	open map[attemptKey]*Attempt
}

// Begin 抢到槽位时调用。request 为空（拿不到请求 ID）时这次尝试的失败对不上，只能按成功 / 取消结算。
func (g *Guard) Begin(request string, accountID int64, model string) *Attempt {
	model = normModel(model)
	if g == nil || accountID <= 0 || model == "" {
		return nil
	}
	a := &Attempt{g: g, key: attemptKey{request, accountID}, model: model, started: g.now()}
	if request != "" {
		g.attempts.mu.Lock()
		if g.attempts.open == nil {
			g.attempts.open = map[attemptKey]*Attempt{}
		}
		g.attempts.open[a.key] = a // 同一请求在同一账号上再抢一次槽位（同账号重试）：以最新的为准
		g.attempts.mu.Unlock()
	}
	return a
}

// Fail 上游记了一条失败。对得上正在进行的尝试、且归得到账号身上时标记它。
func (g *Guard) Fail(request string, accountID int64, u Upstream) {
	if g == nil || request == "" || accountID <= 0 {
		return
	}
	v := g.Config().Attribution.Judge(u)
	if !v.Account && !v.Lane {
		return
	}
	g.attempts.mu.Lock()
	a := g.attempts.open[attemptKey{request, accountID}]
	g.attempts.mu.Unlock()
	if a == nil {
		return // 已经结算过（例如请求结束时汇总记的那条），不重复计
	}
	if v.Lane {
		// 线路级：账号没问题，这个组合此刻不成立。这不是账号的失败，也不能当成成功——
		// 由上游按模型冷却（带到期时间）决定什么时候再试，这里只保证不污染账号的成绩单。
		a.mu.Lock()
		a.lane = true
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	a.failed, a.cause = true, v.Cause
	a.mu.Unlock()
}

// End 释放槽位时调用；重复调用只算第一次。canceled = 客户端已经走了。
func (a *Attempt) End(canceled bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.ended {
		a.mu.Unlock()
		return
	}
	a.ended = true
	failed, cause, lane := a.failed, a.cause, a.lane
	a.mu.Unlock()

	g := a.g
	if a.key.request != "" {
		g.attempts.mu.Lock()
		if g.attempts.open[a.key] == a {
			delete(g.attempts.open, a.key)
		}
		g.attempts.mu.Unlock()
	}
	switch {
	case failed:
		g.Record(a.key.account, a.model, true, cause)
	case canceled, lane:
		// 不计：客户端走了；或者是线路级失败（以前这里会被当成一次成功，把 404 记成了账号的成功）
	default:
		g.Record(a.key.account, a.model, false, "")
	}
}

func (s *attempts) expire(before time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.open {
		if a.started.Before(before) {
			delete(s.open, k)
		}
	}
}
