//go:build unit

package hook

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

func supp(ids ...int64) []alloc.Candidate {
	out := make([]alloc.Candidate, len(ids))
	for i, id := range ids {
		out[i] = alloc.Candidate{AccountID: id, Supports: true}
	}
	return out
}

func on(rules ...alloc.BaseRule) *Engine {
	e := New()
	e.Replace(rules)
	e.SetEnabled(true)
	return e
}

func TestZeroWeightStaysAtTailAndHardPauseDrops(t *testing.T) {
	e := on(alloc.BaseRule{GroupID: 1, AccountID: 1, Weight: 0})
	d := e.Filter(Request{GroupID: 1, Model: "m"}, supp(1, 2))
	if !d.Changed || !d.Keep[0] || !d.Keep[1] || d.Rank[1] != 1 || d.Rank[0] <= d.Rank[1] {
		t.Fatalf("zero-weight account stays in the list, ranked after the serving account: %+v", d)
	}
	d = e.Filter(Request{GroupID: 1, Model: "m"}, supp(1))
	if !d.Keep[0] {
		t.Fatal("soft pause: the only account stays as fallback")
	}
	hard := on(alloc.BaseRule{GroupID: 1, AccountID: 1, Weight: 0, Hard: true})
	if hard.Filter(Request{GroupID: 1, Model: "m"}, supp(1)).Keep[0] {
		t.Fatal("hard pause removes even the only account")
	}
	if hard.Filter(Request{GroupID: 1, Model: "m"}, supp(1, 2)).Keep[0] {
		t.Fatal("hard pause leaves the list even when other accounts serve")
	}
}

func TestEveryKeptAccountGetsADistinctRank(t *testing.T) {
	// 名单不再只留一个：全部保留，只排顺序。上游粘性、重试排除、满了换号都依赖这一点。
	e := on(alloc.BaseRule{GroupID: 1, AccountID: 1, Weight: 9})
	d := e.Filter(Request{GroupID: 1, Model: "m"}, supp(1, 2, 3))
	seen := map[int]bool{}
	for i, k := range d.Keep {
		if !k || d.Rank[i] < 1 || seen[d.Rank[i]] {
			t.Fatalf("all accounts kept with distinct ranks: %+v", d)
		}
		seen[d.Rank[i]] = true
	}
}

func TestShareDrivesFirstPick(t *testing.T) {
	e := on(alloc.BaseRule{GroupID: 1, AccountID: 1, Weight: 3}, alloc.BaseRule{GroupID: 1, AccountID: 2, Weight: 1})
	first := map[int64]int{}
	for k := 0; k < 4000; k++ {
		d := e.Filter(Request{GroupID: 1, Model: "m"}, supp(1, 2))
		for i, r := range d.Rank {
			if r == 1 {
				first[int64(i+1)]++
			}
		}
	}
	if first[1] < 2700 || first[1] > 3300 {
		t.Fatalf("account 1 should come first ~75%%: %v", first)
	}
}

func TestModelRuleBeatsAllModels(t *testing.T) {
	e := on(alloc.BaseRule{GroupID: 1, AccountID: 1, Weight: 0}, alloc.BaseRule{GroupID: 1, AccountID: 1, Model: "a", Weight: 1})
	if !e.Filter(Request{GroupID: 1, Model: "a"}, supp(1, 2)).Keep[0] {
		t.Fatal("model rule must win over the group-wide pause")
	}
	if d := e.Filter(Request{GroupID: 1, Model: "b"}, supp(1, 2)); !d.Keep[0] || d.Rank[0] <= d.Rank[1] {
		t.Fatalf("group-wide zero weight still applies to other models: stays in the list but ranks after the serving account: %+v", d)
	}
}

func TestUnsupportedAccountsStayAndRankLast(t *testing.T) {
	e := on()
	d := e.Filter(Request{GroupID: 1, Model: "m"}, []alloc.Candidate{{AccountID: 1}, {AccountID: 2, Supports: true}})
	if !d.Keep[0] || d.Rank[0] <= d.Rank[1] {
		t.Fatalf("unsupported account stays (upstream filters it) and ranks last: %+v", d)
	}
}

func TestDisabledAndNoGroupPassThrough(t *testing.T) {
	e := New()
	e.Replace([]alloc.BaseRule{{GroupID: 1, AccountID: 1, Weight: 0}})
	if e.Filter(Request{GroupID: 1}, supp(1, 2)).Changed || e.Paused(1, "", 1) {
		t.Fatal("disabled engine must not touch anything")
	}
	e.SetEnabled(true)
	if e.Filter(Request{GroupID: 0}, supp(1, 2)).Changed {
		t.Fatal("requests without a group pass through")
	}
}

func TestModelPauseDoesNotLeakIntoModellessCheck(t *testing.T) {
	e := on(alloc.BaseRule{GroupID: 1, AccountID: 1, Model: "a", Weight: 0})
	if e.Paused(1, "", 1) {
		t.Fatal("a model pause must not count as a group pause when the model is unknown")
	}
	if !e.Paused(1, "a", 1) || e.Paused(1, "b", 1) {
		t.Fatal("model pause applies to that model only")
	}
}
