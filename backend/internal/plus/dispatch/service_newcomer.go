package dispatch

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// isNewcomerRamp 这一行的份额上限是「新接入放量」给的，不是故障保护压低的。
// 放量在分配结果里和故障降权长得一样（闸门开着、上限小于 1、份额低于基准），要靠解释里的开头分开：
// 放量是正常流程，标成「故障降权」运营会以为这个账号出了故障。
func isNewcomerRamp(r AllocRow) bool {
	for _, s := range r.Steps {
		if strings.HasPrefix(s.Note, runtime.NewcomerNote) {
			return true
		}
	}
	return false
}
