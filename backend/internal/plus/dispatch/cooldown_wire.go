package dispatch

import (
	"context"
	"log"
	"strings"
	"time"
)

// cooldownWriter 把上游线路级错误写进冷却副本：
//  1. 先更新内存（热路径和 Explain 立即看到）；
//  2. 再异步落库（多实例 / 重启后仍在）。队列满了丢弃并记日志，绝不阻塞请求。

type cooldownWriter struct {
	layer *LaneCooldown
	repo  *Repository
	ch    chan CooldownEntry
}

func newCooldownWriter(layer *LaneCooldown, repo *Repository) *cooldownWriter {
	return &cooldownWriter{layer: layer, repo: repo, ch: make(chan CooldownEntry, 256)}
}

func (w *cooldownWriter) Start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-w.ch:
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := w.repo.UpsertCooldown(wctx, e); err != nil {
					log.Printf("[plus.dispatch] 线路冷却落库失败 account=%d model=%s: %v", e.AccountID, e.Model, err)
				}
				cancel()
			}
		}
	}()
}

// Notify 上游判定为线路级错误后调用（来自 service 包的回调，不能阻塞）
func (w *cooldownWriter) Notify(accountID int64, model, upstreamModel, code string, status int, until time.Time) {
	model = strings.TrimSpace(model)
	if accountID <= 0 || model == "" {
		return
	}
	e := CooldownEntry{AccountID: accountID, Model: model, UpstreamModel: upstreamModel,
		Code: ReasonCode(code), Status: status, Until: until, ObservedAt: time.Now()}
	if e.Until.IsZero() {
		e.Until = e.ObservedAt.Add(10 * time.Minute)
	}
	w.layer.Put(e)
	select {
	case w.ch <- e:
	default:
		log.Printf("[plus.dispatch] 线路冷却写入队列已满，丢弃一条（内存已生效）account=%d model=%s", accountID, model)
	}
}
