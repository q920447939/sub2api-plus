package dispatch

import (
	"context"
	"log"
	"sort"
)

// manualRulesOf 这个分组里人工设定的权重，一条一行（谁、什么时候、为什么）；切换时按近 7 天占比生成的初始基线不列。
// 谁和为什么来自调整记录，记录取不到时照常列出设置本身。
func (s *Service) manualRulesOf(ctx context.Context, st *state, groupID int64) []ActiveRule {
	byID := map[int64]Record{}
	if s.Rules != nil {
		if recs, err := s.Rules.ListRecords(ctx, 0, 300); err != nil {
			log.Printf("[plus.dispatch] list records: %v", err)
		} else {
			for _, r := range recs {
				byID[r.ID] = r
			}
		}
	}
	out := []ActiveRule{}
	for _, r := range st.rules {
		if r.GroupID != groupID || r.Source == SourceMigrate {
			continue
		}
		a := ActiveRule{Rule: r}
		if r.RecordID != nil {
			if rec, ok := byID[*r.RecordID]; ok {
				a.Operator, a.Note = rec.Operator, rec.Note
				if rec.AccountID != r.AccountID {
					a.Note = "随 " + st.accountName(rec.AccountID) + " 一起调整"
				}
			}
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].Model < out[j].Model
	})
	return out
}
