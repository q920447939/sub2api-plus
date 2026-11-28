//go:build unit

package runtime

import (
	"testing"
	"time"
)

// Avoiding 给粘性会话换号用：只看这个账号 × 模型是不是正在暂停分配。

func TestAvoidingFollowsPause(t *testing.T) {
	g, now, _ := newGuard(t)
	if g.Avoiding(1, "m") {
		t.Fatal("没有任何记录时不该算暂停")
	}
	record(g, 1, 2, 10) // 12 次里失败 10 次（83%）→ 暂停分配 30 秒
	if !g.Avoiding(1, " M ") {
		t.Fatal("暂停期间应该返回 true（模型名大小写、空格不影响）")
	}
	if g.Avoiding(1, "") {
		t.Fatal("不知道模型时不判断")
	}
	if g.Avoiding(2, "m") || g.Avoiding(1, "other") {
		t.Fatal("别的账号、别的模型不受影响")
	}
	*now = now.Add(31 * time.Second)
	if g.Avoiding(1, "m") {
		t.Fatal("暂停结束后进入恢复期，老会话可以回来")
	}
}

func TestAvoidingOffWhenDisabled(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 2, 10)
	c := DefaultConfig()
	c.Enabled = false
	g.SetConfig(c)
	if g.Avoiding(1, "m") {
		t.Fatal("故障保护关闭后不该再拦老会话")
	}
	var nilGuard *Guard
	if nilGuard.Avoiding(1, "m") {
		t.Fatal("nil 不该 panic，也不该算暂停")
	}
}
