package runtime

import (
	"fmt"
	"time"
)

// lookText 判断用的证据实际往前看了多久，写进页面上的原因里（请求少时比统计窗口长，不能写死统计窗口的秒数）。
// buckets 为 0（没有记录）时按 fallbackSeconds 写。
func lookText(buckets, fallbackSeconds int) string {
	sec := buckets * int(bucketSpan/time.Second)
	if buckets <= 0 {
		sec = fallbackSeconds
	}
	if sec >= 60 && sec%60 == 0 {
		return fmt.Sprintf("%d 分钟", sec/60)
	}
	return fmt.Sprintf("%d 秒", sec)
}
