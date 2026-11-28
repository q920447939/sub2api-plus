//go:build unit

package runtime

import "testing"

func TestConfigEqual(t *testing.T) {
	a := DefaultConfig()
	a.Normalize()
	b := a
	if !a.Equal(b) {
		t.Fatal("一样的配置应该相等")
	}

	// nil 和空名单算一样（旧配置里没有这个字段）
	b.Attribution = Attribution{IgnoreStatuses: nil, CountStatuses: []int{}}
	if !a.Equal(b) {
		t.Fatal("nil 和空名单应该算一样")
	}

	b = a
	b.Attribution.IgnoreStatuses = []int{403}
	if a.Equal(b) {
		t.Fatal("状态码名单不同应该不相等")
	}

	b = a
	b.EscalateMinutes = 30
	if a.Equal(b) {
		t.Fatal("标量参数不同应该不相等")
	}

	// 旧配置没有的新参数，补齐默认值后和默认配置一样
	old := DefaultConfig()
	old.EscalateMinutes, old.Attribution = 0, Attribution{} // 升级前保存的配置：只缺这两项新参数
	old.Normalize()
	if d := DefaultConfig(); !old.Equal(d) {
		t.Fatalf("补齐后应该等于默认配置：%+v vs %+v", old, d)
	}
}
