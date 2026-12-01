package dispatch

import (
	"context"
	"database/sql"
	"log"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/hook"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Register 装配（Composition Root）：注册检测器、启动后台任务、挂管理端路由、把钩子接到上游选号。
func Register(db *sql.DB, v1, admin *gin.RouterGroup) {
	ctx := context.Background()
	repo := NewRepository(db)
	llm := newIQCompleter()
	library := &FingerprintLibrary{}

	// 检测器注册表：新增一种检测办法只需要在这里加一行
	registry := NewRegistry(
		&FingerprintDetector{LLM: llm, Library: library},
		GradedDetector{LLM: llm},
		ArchiveDetector{LLM: llm},
	)

	catalog := SQLCatalog{DB: db}
	traffic := &TrafficLoader{Store: SQLTraffic{DB: db}}
	snap := &Snapshotter{Catalog: catalog, Traffic: traffic, TTL: time.Minute}
	planner := Planner{Registry: registry}

	// 故障保护：抢槽位 / 上游失败的结果在内存里统计，作为分配表的系统层；避开事件异步写进账号履历
	timeline := newTimelineWriter(repo)
	timeline.start(ctx)
	guard := runtime.New()
	guard.OnEvent = timeline.OnEvent
	// 重启不清零：把库里的故障保护 / 放量状态装回来（必须在执行层第一次加载规则之前）
	auto := &AutoService{Repo: repo, DB: db, Snap: snap, Guard: guard}
	if n := auto.Restore(ctx); n > 0 {
		log.Printf("[plus.dispatch] 装回 %d 个故障保护 / 放量状态", n)
	}
	guard.Start(ctx)

	// 执行层：分配引擎（人工基准 + 系统层）+ 规则刷新（顺带刷新故障保护的配置）
	engine := hook.New(guard)
	timeline.locked = engine.AccountLocked                 // 账号被人工锁定时，履历写「没有调整」
	service.SetPlusAttemptObserver(attemptObserver{guard}) // 放在引擎之后：事件回调要用上面的 locked
	runner := &hook.Runner{Engine: engine, Loader: rulesLoader{repo: repo, guard: guard}}
	runner.Start(ctx)
	service.SetPlusDispatchFilter(dispatchFilter{engine})

	detect := &DetectionLoader{Config: repo, Setup: repo, Runs: repo, Ignores: repo, Reg: registry}
	exec := &Executor{Runs: repo, Setup: repo, Registry: registry, Channel: DirectChannel{Catalog: catalog},
		OnFinish: detect.Invalidate}
	sched := &Scheduler{Config: repo, Setup: repo, Runs: repo, Planner: planner, Snap: snap, Exec: exec, Audit: repo, Timeline: repo}

	preview := &Previewer{Store: repo}
	svc := &Service{Config: repo, Setup: repo, Runs: repo, Ignores: repo, Rules: repo, AuditDB: repo,
		Channel: channelstatus.NewRepository(db), Registry: registry, Planner: planner, Snap: snap, Detect: detect, Sched: sched,
		Library: library, Preview: preview, Guard: guard, Timeline: repo, Snoozes: repo, Locks: repo, Failures: repo, OnRules: runner.Wake, LastSeen: lastSeenQuery(db)}
	// 上游余额和实际倍率：用账号自己的 Key 只读读取它的上游（官方地址不读），到点才读
	svc.Billing = &BillingService{Store: repo, HTTP: newBillingHTTP(), IsOfficial: service.PlusIsOfficialAPIBaseURL, DB: db,
		Config: func(ctx context.Context) BillingConfig {
			cfg, _, err := repo.LoadConfig(ctx)
			if err != nil {
				return DefaultBillingConfig()
			}
			return cfg.Billing
		}}
	(&Handler{S: svc}).Register(admin)
	preview.Register(v1)

	traffic.Ignored = func(ctx context.Context) []string {
		cfg, _, err := repo.LoadConfig(ctx)
		if err != nil {
			cfg = DefaultConfig()
		}
		return svc.healthRules(ctx, cfg).IgnoredCategories
	}

	sched.Start(ctx)
	library.Start(ctx)
	svc.Billing.Start(ctx)
	// 自动分配：按真实流量算权重、状态落库
	auto.Engine, auto.Billing, auto.Wake = engine, svc.Billing, runner.Wake
	auto.Config = func(ctx context.Context) Config {
		cfg, _, err := repo.LoadConfig(ctx)
		if err != nil {
			return DefaultConfig()
		}
		return cfg
	}
	auto.Start(ctx)
	svc.Auto = auto
	go refreshTraffic(ctx, traffic, snap)
	log.Printf("[plus.dispatch] 上游调度台已启动（%d 种检测方式）", len(registry.Specs()))
}

// dispatchFilter 把钩子引擎接到上游选号（service 和 hook 互不依赖，在这里转一下请求结构）
type dispatchFilter struct{ *hook.Engine }

func (f dispatchFilter) FilterAccounts(ctx context.Context, q service.PlusDispatchQuery, ids []int64, supports []bool) ([]bool, []int, bool) {
	return f.Engine.FilterAccounts(ctx, hook.Request{GroupID: q.GroupID, Model: q.Model}, ids, supports)
}

var _ service.PlusDispatchFilter = dispatchFilter{}

// refreshTraffic 每 2 分钟重算最近两个小时的流量小时桶（第一次回填 8 天）
func refreshTraffic(ctx context.Context, tl *TrafficLoader, snap *Snapshotter) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		if err := tl.Refresh(ctx, time.Now()); err != nil {
			log.Printf("[plus.dispatch] refresh traffic: %v", err)
		} else {
			snap.Invalidate()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// lastSeenQuery 各账号近 2 小时内最近一次请求的时间
func lastSeenQuery(db *sql.DB) func(ctx context.Context) map[int64]time.Time {
	return func(ctx context.Context) map[int64]time.Time {
		out := map[int64]time.Time{}
		rows, err := db.QueryContext(ctx, `SELECT account_id, MAX(created_at) FROM usage_logs
			WHERE created_at >= NOW() - INTERVAL '2 hours' AND account_id > 0 GROUP BY 1`)
		if err != nil {
			log.Printf("[plus.dispatch] last seen: %v", err)
			return out
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id int64
				at time.Time
			)
			if rows.Scan(&id, &at) == nil {
				out[id] = at
			}
		}
		return out
	}
}
