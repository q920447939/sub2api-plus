package dispatch

import (
	"context"
	"log"
	"time"
)

// gateWriter 把闸门证据异步落库：
//  1. 内存已经由 AccountGate 更新（热路径和 Explain 立即看到）；
//  2. 队列写库（多实例 / 重启后仍在）。队列满了丢弃并记日志，绝不阻塞请求。

type gateWriter struct {
	gate *AccountGate
	repo *Repository
	ch   chan GateEvidence
}

func newGateWriter(gate *AccountGate, repo *Repository) *gateWriter {
	return &gateWriter{gate: gate, repo: repo, ch: make(chan GateEvidence, 256)}
}

func (w *gateWriter) Start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-w.ch:
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := w.repo.SaveGateEvidence(wctx, ev); err != nil {
					log.Printf("[plus.dispatch] 闸门证据落库失败 account=%d kind=%s: %v", ev.AccountID, ev.Kind, err)
				}
				cancel()
			}
		}
	}()
}

func (w *gateWriter) observe(ev GateEvidence) {
	select {
	case w.ch <- ev:
	default:
		log.Printf("[plus.dispatch] 闸门证据队列已满，丢弃一条（内存已生效）account=%d", ev.AccountID)
	}
}
