//go:build unit

package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

func lockTestEvent(kind runtime.EventKind, account int64) runtime.Event {
	now := time.Now()
	return runtime.Event{Kind: kind, AccountID: account, Model: "m", At: now, Until: now.Add(30 * time.Second),
		Attempts: 10, Failures: 10, Cause: "上游 503", Count: 1, WindowMinutes: 60}
}

// 账号被人工锁定时，系统并没有暂停它，履历不能写成「暂停分配」
func TestTimelineWriterNotesLockedAccount(t *testing.T) {
	w := newTimelineWriter(nil)
	w.locked = func(id int64) bool { return id == 7 }

	for _, kind := range []runtime.EventKind{runtime.EventAvoid, runtime.EventReduce, runtime.EventEscalate} {
		w.OnEvent(lockTestEvent(kind, 7))
		got := <-w.ch
		if got.Kind != string(kind) || !strings.Contains(got.Summary, "已人工锁定") || !strings.Contains(got.Summary, "没有") {
			t.Fatalf("%s：锁定账号的履历要写明没有调整：%+v", kind, got)
		}
		if strings.Contains(got.Summary, "，暂停分配") || !strings.Contains(string(got.Detail), `"locked":true`) {
			t.Fatalf("%s：不能写成已经暂停，明细要记 locked：%+v", kind, got)
		}
	}
}

func TestTimelineWriterKeepsNormalWordingWhenNotLocked(t *testing.T) {
	w := newTimelineWriter(nil)
	w.locked = func(id int64) bool { return id == 7 }
	w.OnEvent(lockTestEvent(runtime.EventAvoid, 8))
	got := <-w.ch
	if !strings.Contains(got.Summary, "暂停分配 30 秒") || strings.Contains(got.Summary, "人工锁定") || !strings.Contains(string(got.Detail), `"locked":false`) {
		t.Fatalf("没锁定的账号文案不变：%+v", got)
	}

	w2 := newTimelineWriter(nil) // 没接锁定查询时也不能 panic
	w2.OnEvent(lockTestEvent(runtime.EventAvoid, 7))
	if got := <-w2.ch; strings.Contains(got.Summary, "人工锁定") {
		t.Fatalf("没接锁定查询按没锁处理：%+v", got)
	}
}
