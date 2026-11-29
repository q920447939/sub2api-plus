//go:build unit

package dispatch

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// 新接入放量压低份额上限，在分配结果里和故障降权长得一样（闸门开着、上限小于 1、份额低于基准）：
// 页面上必须分开——放量是正常流程，标成「故障降权」运营会以为这个账号出了故障。
func TestNewcomerRampIsNotFaultDeweighting(t *testing.T) {
	ramp := AllocRow{AccountID: 1, Weight: 1, Gate: "open", Cap: 0.05, Pct: 5, BasePct: 33.3,
		Steps: []alloc.Step{{Layer: "故障保护", Note: runtime.NewcomerNote + "第 2/4 档，分配上限 5.0%"}}}
	if got := guardState(ramp); got != "" {
		t.Fatalf("新接入放量不是故障降权，得到 %q", got)
	}
	if !isNewcomerRamp(ramp) {
		t.Fatal("应该认出这是新接入放量")
	}
	fault := ramp
	fault.Steps = []alloc.Step{{Layer: "故障保护", Note: "恢复期第 1/4 档，分配上限 1.0%"}}
	if got := guardState(fault); got != StateReduced {
		t.Fatalf("恢复期压低的仍是故障降权，得到 %q", got)
	}
	if isNewcomerRamp(fault) {
		t.Fatal("故障后的恢复期不是新接入放量")
	}
}
