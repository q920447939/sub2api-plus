//go:build unit

package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 上游账号页的账号行补充：调度状态（和调度总览同一个口径）和近 24 小时主要失败原因。

type boardFailures struct {
	top map[int64]TopFailure
	err error
}

func (f boardFailures) TopFailures(context.Context, time.Time) (map[int64]TopFailure, error) {
	return f.top, f.err
}

// boardState 账号 10 有 60 次成功；账号 11 近 24 小时 30 次全失败
func boardState(now time.Time) *state {
	bad := TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Errors: 30}}
	return &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), bad)}
}

func TestAttachStatesFillsStateAndReason(t *testing.T) {
	s := &Service{Failures: boardFailures{top: map[int64]TopFailure{11: {Reason: "上游余额不足", Count: 30, Total: 30}}}}
	rows := []AccountRow{{ID: 10}, {ID: 11}}
	s.attachStates(context.Background(), boardState(time.Now()), rows)
	if rows[0].State != StateNormal || rows[0].FailReason != "" {
		t.Fatalf("账号 10 应该是常规调度、没有失败原因：%+v", rows[0])
	}
	if rows[1].State != StateFailing || rows[1].FailReason != "上游余额不足" {
		t.Fatalf("账号 11 应该是调用失败多、原因是上游余额不足：%+v", rows[1])
	}
}

func TestAttachStatesFailureLookupError(t *testing.T) {
	s := &Service{Failures: boardFailures{err: errors.New("db down")}}
	rows := []AccountRow{{ID: 10}, {ID: 11}}
	s.attachStates(context.Background(), boardState(time.Now()), rows)
	if rows[1].State != StateFailing {
		t.Fatalf("查失败原因出错时状态照常给：%+v", rows[1])
	}
	if rows[0].FailReason != "" || rows[1].FailReason != "" {
		t.Fatalf("查失败原因出错时原因留空：%+v", rows)
	}
}

func TestAttachStatesWithoutFailureStore(t *testing.T) {
	rows := []AccountRow{{ID: 10}, {ID: 11}}
	(&Service{}).attachStates(context.Background(), boardState(time.Now()), rows)
	if rows[0].State != StateNormal || rows[1].State != StateFailing || rows[1].FailReason != "" {
		t.Fatalf("没接失败原因来源时只给状态：%+v", rows)
	}
}

func TestAttachStatesNoRows(t *testing.T) {
	// 没有账号行时直接返回，不碰分配结果，也不能 panic
	(&Service{}).attachStates(context.Background(), nil, nil)
}
