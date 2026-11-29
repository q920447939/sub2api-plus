package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"time"
)

// 切换到分配表时的初始权重（只做一次，见 migrations/267_plus_dispatch_base.sql 的待办标记）。
//
// 目标：切换前后流量分布不变。上游原来按优先级分层：同一层里均分，下一层只在上一层都接不了时才有流量，
// 而且「上一层」是按线路算的——某个模型只有排在后面的账号支持时，这条线路上它们就是主力。所以按线路换算：
//
//	权重 = 这个账号在线路上近 7 天的占比 × 线路上的候选数     （平均正好是 1，和没设的账号一致）
//	线路上一直接不到流量的候选写 0（零权重，排在名单最后），对应今天排在后面的账号
//
// 同一个账号在分组里各条线路的权重差不多时，合成一条「全部模型」的规则；正好是 1 的不写（就是默认值）。
// 已经有人工设置的不覆盖。

const migrateWindow = 7 * 24 * time.Hour

// laneTraffic 分组 × 模型 → 账号 → 请求数
type laneTraffic map[laneKey]map[int64]int64

// initialRules 按线路算初始权重（纯函数）
func initialRules(cat *Catalog, traffic laneTraffic, existing []Rule) []Rule {
	taken := map[ruleKey]bool{}
	for _, r := range existing {
		taken[r.key()] = true
	}
	type laneWeight struct {
		model  string
		weight float64
		pct    float64
	}
	perAccount := map[[2]int64][]laneWeight{} // 分组, 账号 → 各线路
	groupN := map[[2]int64]int64{}            // 分组, 账号 → 请求数
	groupTotal := map[int64]int64{}
	keys := make([]laneKey, 0, len(traffic))
	for k := range traffic {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].Group < keys[j].Group || (keys[i].Group == keys[j].Group && keys[i].Model < keys[j].Model)
	})
	for _, k := range keys {
		g := cat.Groups[k.Group]
		if g == nil {
			continue
		}
		var cands []*CatAccount
		var total int64
		for _, id := range g.Accounts {
			if a := cat.Accounts[id]; a != nil && a.Serving() && a.Supports(k.Model) {
				cands = append(cands, a)
				total += traffic[k][id]
			}
		}
		if total <= 0 {
			continue
		}
		groupTotal[k.Group] += total
		for _, a := range cands {
			n := traffic[k][a.ID]
			share := float64(n) / float64(total)
			pk := [2]int64{k.Group, a.ID}
			perAccount[pk] = append(perAccount[pk], laneWeight{k.Model, share * float64(len(cands)), share * 100})
			groupN[pk] += n
		}
	}
	var out []Rule
	add := func(groupID, accountID int64, model string, w, pct float64) {
		if taken[ruleKey{accountID, groupID, model}] || math.Abs(w-1) < 0.02 {
			return
		}
		w = roundSig(w, 4)
		if w <= 0 && pct > 0 {
			w = 1e-4 // 有过流量的不能被写成暂停
		}
		p := round1(pct)
		out = append(out, Rule{AccountID: accountID, GroupID: groupID, Model: model, Weight: w, Pct: &p, Source: SourceMigrate})
	}
	pks := make([][2]int64, 0, len(perAccount))
	for pk := range perAccount {
		pks = append(pks, pk)
	}
	sort.Slice(pks, func(i, j int) bool { return pks[i][0] < pks[j][0] || (pks[i][0] == pks[j][0] && pks[i][1] < pks[j][1]) })
	for _, pk := range pks {
		// 新接入的账号没有历史流量，按近 7 天占比算出来必然是 0，写下去就永远没流量：
		// 不写初始基线，由故障保护的「新接入放量」从最低一档开始逐级放开
		if a := cat.Accounts[pk[1]]; a != nil && a.IsNew(newAccountDays, time.Now()) {
			continue
		}
		lanes := perAccount[pk]
		lo, hi, sum := math.Inf(1), math.Inf(-1), 0.0
		for _, l := range lanes {
			lo, hi, sum = math.Min(lo, l.weight), math.Max(hi, l.weight), sum+l.weight
		}
		if hi-lo <= 0.02*math.Max(hi, 1e-9) || hi == 0 {
			add(pk[0], pk[1], "", sum/float64(len(lanes)), float64(groupN[pk])*100/float64(groupTotal[pk[0]]))
			continue
		}
		for _, l := range lanes {
			add(pk[0], pk[1], l.model, l.weight, l.pct)
		}
	}
	return out
}

// ---------- 存储 ----------

const allocSettingsKey = "dispatch_alloc"

type allocMigration struct {
	Migrated bool      `json:"migrated"`
	At       time.Time `json:"at,omitempty"`
	Rules    int       `json:"rules,omitempty"`
}

// MigrateAlloc 只做一次：拿到待办标记的行锁，按 build 算出的初始权重写入，再把标记置为已完成。
// 没有标记（库里没跑 267 迁移）或已完成时什么也不做。
func (r *Repository) MigrateAlloc(ctx context.Context, build func(ctx context.Context, existing []Rule, traffic laneTraffic) ([]Rule, error)) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT data FROM plus_settings WHERE key = $1 FOR UPDATE`, allocSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var st allocMigration
	if err := json.Unmarshal(raw, &st); err != nil {
		return 0, fmt.Errorf("parse %s: %w", allocSettingsKey, err)
	}
	if st.Migrated {
		return 0, nil
	}
	existing, err := r.ListRules(ctx)
	if err != nil {
		return 0, err
	}
	traffic, err := r.laneTraffic(ctx, time.Now().Add(-migrateWindow))
	if err != nil {
		return 0, err
	}
	rules, err := build(ctx, existing, traffic)
	if err != nil {
		return 0, err
	}
	for _, x := range rules {
		if _, err := tx.ExecContext(ctx, `INSERT INTO plus_dispatch_base (account_id, group_id, model, weight, hard, pct, source)
			VALUES ($1,$2,$3,$4,FALSE,$5,$6) ON CONFLICT (account_id, group_id, model) DO NOTHING`,
			x.AccountID, x.GroupID, x.Model, x.Weight, x.Pct, x.Source); err != nil {
			return 0, err
		}
	}
	st = allocMigration{Migrated: true, At: time.Now(), Rules: len(rules)}
	if _, err := tx.ExecContext(ctx, `UPDATE plus_settings SET data = $2, version = version + 1, updated_at = NOW() WHERE key = $1`,
		allocSettingsKey, mustJSON(st)); err != nil {
		return 0, err
	}
	return len(rules), tx.Commit()
}

func (r *Repository) laneTraffic(ctx context.Context, since time.Time) (laneTraffic, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT group_id, account_id, model, SUM(requests + errors + limited)
		FROM plus_dispatch_traffic_hourly WHERE bucket >= $1 GROUP BY 1, 2, 3`, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := laneTraffic{}
	for rows.Next() {
		var (
			k  laneKey
			id int64
			n  int64
		)
		if err := rows.Scan(&k.Group, &id, &k.Model, &n); err != nil {
			return nil, err
		}
		if out[k] == nil {
			out[k] = map[int64]int64{}
		}
		out[k][id] += n
	}
	return out, rows.Err()
}

// migrateAlloc 启动时调用：在执行层第一次加载规则之前写好初始权重
func migrateAlloc(ctx context.Context, repo *Repository, catalog CatalogSource, audit AuditStore) {
	n, err := repo.MigrateAlloc(ctx, func(ctx context.Context, existing []Rule, traffic laneTraffic) ([]Rule, error) {
		cat, err := catalog.LoadCatalog(ctx)
		if err != nil {
			return nil, err
		}
		return initialRules(cat, traffic, existing), nil
	})
	if err != nil {
		log.Printf("[plus.dispatch] 切换到分配表：写初始权重失败，下次启动重试（这次没设的账号按普通份额接）: %v", err)
		return
	}
	if n > 0 {
		log.Printf("[plus.dispatch] 切换到分配表：按近 7 天各线路的实际占比写了 %d 条初始权重", n)
		_ = audit.AddAudit(ctx, AuditEntry{Operator: "系统", Action: "migrate", TargetType: "weight", TargetID: "-",
			Summary: fmt.Sprintf("切换到分配表：按近 7 天各线路的实际占比写了 %d 条初始权重（调整记录页「生效中的设置」里来源为「迁移」）", n)})
	}
}
