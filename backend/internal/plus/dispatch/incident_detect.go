package dispatch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The normalized host is useful to operators; arbitrary path segments might
// contain an access token. Keep paths distinct without retaining their text.
func incidentSite(a *CatAccount) IncidentKey {
	isolated := IncidentKey{balanceLow, "account", itoa(a.ID)}
	if a.implicitBase {
		return isolated
	}
	u, err := url.Parse(normalizeBaseURL(a.BaseURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return isolated
	}
	if u.Port() != "" {
		if n, e := strconv.Atoi(u.Port()); e != nil || n <= 0 || n > 65535 {
			return isolated
		}
	}
	if net.ParseIP(u.Hostname()) == nil {
		for _, part := range strings.Split(u.Hostname(), ".") {
			if part == "" || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
				return isolated
			}
			for _, c := range part {
				if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-') {
					return isolated
				}
			}
		}
	}
	site := u.Scheme + "://" + strings.ToLower(u.Host)
	if u.Path != "" {
		site += fmt.Sprintf("/#%.12x", sha256.Sum256([]byte(u.EscapedPath())))
	}
	return IncidentKey{balanceLow, "site", site}
}

type rateFact struct {
	ok, fail                   int64
	latest, lastFail, latestOK time.Time
	reason                     string
}

// Two bounded reads, same MVCC snapshot. Use the same skip categories and
// per-hop attribution as the dispatch traffic loader. Do not use its buckets.
func incidentWindow(ctx context.Context, db *sql.DB, at time.Time, ignored []string) (map[int64]rateFact, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	from := at.Add(-15 * time.Minute)
	rows, err := tx.QueryContext(ctx, `SELECT account_id,count(*),max(created_at) FROM usage_logs
 WHERE created_at >= $1 AND created_at < $2 AND group_id IS NOT NULL AND account_id>0 GROUP BY account_id`, from, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]rateFact{}
	for rows.Next() {
		var id int64
		var f rateFact
		if err = rows.Scan(&id, &f.ok, &f.latest); err != nil {
			return nil, err
		}
		f.latestOK = f.latest
		out[id] = f
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	errs, err := tx.QueryContext(ctx, fmt.Sprintf(trafficErrSQLHead, "o.created_at")+opsErrFilterSQL, from, at)
	if err != nil {
		return nil, err
	}
	defer errs.Close()
	skip := map[string]bool{}
	for _, s := range ignored {
		skip[s] = true
	}
	reasons := newReasonCounter()
	for errs.Next() {
		var r opsErrRow
		if err = errs.Scan(&r.Bucket, &r.GroupID, &r.AccountID, &r.Model, &r.StatusCode, &r.UpstreamStatusCode,
			&r.ErrorType, &r.ErrorOwner, &r.ErrorSource, &r.ErrorPhase, &r.Message, &r.UpstreamErrMsg, &r.ErrorMsg, &r.UpstreamErrorsRaw); err != nil {
			return nil, err
		}
		cl := classifyOpsErrRow(r, skip)
		for _, h := range cl.Hops {
			f := out[h.AccountID]
			f.fail++
			f.lastFail = laterTime(f.lastFail, r.Bucket)
			if r.Bucket.After(f.latest) {
				f.latest = r.Bucket
			}
			out[h.AccountID] = f
			reasons.add(0, h.AccountID, h, cl.CatV2, cl.IsClientFail)
		}
	}
	if err = errs.Err(); err != nil {
		return nil, err
	}
	for k, reason := range reasons.topByGroupAcc() {
		f := out[k.account]
		f.reason = reason
		out[k.account] = f
	}
	return out, tx.Commit()
}

func rateObservation(a *CatAccount, at time.Time, f rateFact, day Agg, minN int64, basis string, reduced bool) observation {
	o := accountObservation(a, at, rateLow, "P2")
	o.Evidence = IncidentEvidence{SourceAt: at, OK: f.ok, Fail: f.fail, DayOK: day.Requests, DayFail: day.accountFailed(), Samples: minN, Basis: basis, Reduced: reduced, Reason: f.reason, Latest: f.latest, LastFailure: f.lastFail}
	n := f.ok + f.fail
	o.Evidence.LatestOK = f.latestOK
	if f.fail == 0 && f.ok > 0 && f.latestOK.IsZero() {
		o.Evidence.LatestOK = f.latest
	}
	switch {
	case n == 0:
		o.Evidence.Window = "quiet"
	case f.latest.IsZero() || f.latest.Before(at.Add(-15*time.Minute)) || !f.latest.Before(at):
		o.Result = unknown
	case n < minN:
		o.Evidence.Window = "sparse"
		if f.fail == 0 {
			o.Evidence.Window = "sparse_clean"
		} else if f.fail*100 >= 15*n {
			o.Evidence.Window = "deteriorated"
		}
	case f.fail >= 30 && f.fail*5 >= n:
		o.Result = abnormal
		if f.fail*2 >= n {
			o.Priority = "P1"
		}
		switch f.reason {
		case runtime.CauseNoBalance, "余额不足":
			o.Cause = incidentSite(a)
		case "鉴权失败":
			o.Cause = IncidentKey{keyInvalid, "account", itoa(a.ID)}
		}
	case f.fail*100 < 15*n:
		o.Result = normal
	default:
		o.Result = unknown // hysteresis band
		o.Evidence.Window = "hysteresis"
	}
	return o
}

func accountObservation(a *CatAccount, at time.Time, typ, priority string) observation {
	return observation{IncidentKey: IncidentKey{typ, "account", itoa(a.ID)}, At: at, Platform: a.Platform, Priority: priority, Result: unknown,
		Members: []IncidentMember{{AccountID: a.ID, Platform: a.Platform}}}
}

func billingFacts(a *CatAccount, at time.Time, rs []BillingReading, g GateState, c Config, gateOK bool) (IncidentMember, observation) {
	return credentialBilling(a, at, rs, g, c, gateOK, credentialFacts{}, true)
}
func credentialBilling(a *CatAccount, at time.Time, rs []BillingReading, g GateState, c Config, gateOK bool, cf credentialFacts, readOK bool) (IncidentMember, observation) {
	k := accountObservation(a, at, keyInvalid, "P0")
	m := IncidentMember{AccountID: a.ID, Platform: a.Platform, Result: unknown, Priority: "P2"}
	m.Evidence.Proxied = a.proxied
	const skew = 30 * time.Second
	if !gateOK || g.ObservedAt.After(at.Add(skew)) || (g.AccountID != 0 && g.AccountID != a.ID) {
		return m, k
	}
	// Synchronization is a fence, not proof of health. Even while waiting
	// for it, an active block or a current low reading must remain visible.
	m.gateKnown = true
	blocked := g.Blocked(at, c.Gate)
	synced := a.CredKey != "" && cf.fp == a.CredKey
	proofKey := a.incidentToken
	hot := cf.success
	if !synced || proofKey == "" || cf.successFP != proofKey || !hot.After(cf.changed) ||
		hot.After(at) || at.Sub(hot) > 15*time.Minute || !readOK || blocked ||
		(g.State == GateStateEmpty && !hot.After(g.ObservedAt)) {
		hot = time.Time{}
	}
	// A slow poll using the previous key can finish after a new one.
	// Only skip it when we know the actual rotation boundary. Never use
	// the completion time of a pre-rotation poll as current proof.
	for len(rs) > 0 && !cf.changed.IsZero() && rs[0].AccountID == a.ID && rs[0].At.After(cf.changed) &&
		rs[0].incidentFP != "" && rs[0].incidentFP != a.CredKey {
		rs = rs[1:]
	}
	for i, r := range rs {
		if r.AccountID != 0 && r.AccountID != a.ID {
			hot = time.Time{}
			rs = rs[:i]
			break
		}
		if !r.At.After(cf.changed) || r.incidentFP != "" && r.incidentFP != a.CredKey {
			rs = rs[:i]
			break
		}
	}
	// NULL start times include pre-upgrade rows and ambiguous endpoint
	// errors. Neither proves support, lack of support, or recovery.
	cannotRead := len(rs) == 0 && (a.implicitBase || a.proxied || a.Type != "apikey" || service.PlusIsOfficialAPIBaseURL(a.BaseURL))
	bound := false
	if len(rs) > 0 {
		r := rs[0]
		bound = readOK && synced && !blocked && r.AccountID == a.ID && r.incidentFP == a.CredKey &&
			!r.incidentUncertain && r.incidentStarted.After(cf.changed) && !r.incidentStarted.After(r.At)
		usageOnly := r.Status == BillingOK && r.Kind == BillingNewAPI && r.Used != nil && r.Balance == nil && !r.Unlimited && !r.KeyInvalid
		unsupported := r.Status == BillingSkipped && r.Kind == BillingUnsupported
		if bound && (unsupported || usageOnly) && !r.At.After(at) {
			cannotRead = true
		} else if r.Status != BillingOK || r.At.After(at.Add(skew)) || usageOnly {
			hot = time.Time{}
		}
	}
	if !hot.IsZero() {
		k.Result = normal
		k.Evidence.SourceAt = hot
		k.Evidence.Basis = "success"
	}
	if !g.ObservedAt.IsZero() {
		k.Evidence.GateAt = &g.ObservedAt
		m.Evidence.GateAt = &g.ObservedAt
		// A reset, ack, or gate OK without a credential-bound proof is
		// deliberately insufficient.
	}
	if len(rs) > 0 {
		r := rs[0]
		due := r.At.Add(time.Duration(c.Billing.IntervalHours) * time.Hour)
		if !r.NextAt.IsZero() && r.NextAt.Before(due) {
			due = r.NextAt
		}
		valid := r.Status == BillingOK && !a.proxied && !r.At.IsZero() && !r.At.After(at.Add(skew)) && !at.After(due.Add(billingTick+time.Minute))
		m.Evidence.ReadingStatus = r.Status
		if valid && r.KeyInvalid && !r.At.Before(hot) {
			k.Result = abnormal
			k.Evidence.SourceAt = r.At
			k.Evidence.ReadingAt = &r.At
		}
		if valid && !r.KeyInvalid && (r.Balance != nil || r.Unlimited) {
			// A slow poll started before the failure must not displace
			// an independently proven successful exchange after it.
			if bound && r.incidentStarted.After(hot) && (g.State != GateStateEmpty || r.incidentStarted.After(g.ObservedAt)) {
				k.Result = normal
				k.Evidence.SourceAt = r.At
				k.Evidence.ReadingAt = &r.At
				k.Evidence.Basis = "reading"
				k.started = r.incidentStarted
			}
			b := summarizeBilling(a.ID, rs, c.Billing, at)
			m.Evidence.SourceAt = r.At
			m.Evidence.ReadingAt = &r.At
			m.Evidence.Balance = r.Balance
			m.Evidence.HoursLeft = b.HoursLeft
			m.Evidence.Unlimited = r.Unlimited
			if !r.Unlimited && (b.Low || (b.HoursLeft != nil && *b.HoursLeft <= 6)) {
				m.Result = abnormal
				if b.Empty {
					m.Priority = "P0"
				} else if b.HoursLeft != nil && *b.HoursLeft <= 6 {
					m.Priority = "P1"
				}
			} else if bound && !(g.Kind == GateKindBalance && g.State == GateStateEmpty && !r.incidentStarted.After(g.ObservedAt)) {
				m.Result = normal
				m.started = r.incidentStarted
			}
		}
	}
	if cannotRead && !hot.IsZero() && m.Result == unknown {
		m.Result = normal
		m.Evidence.SourceAt = hot
		m.Evidence.Basis = "success"
	}
	if blocked {
		if g.Kind == GateKindKey {
			k.Result = abnormal
			k.Evidence.Blocked = true
			k.Evidence.SourceAt = laterTime(k.Evidence.SourceAt, g.ObservedAt)
		} else {
			m.Result = abnormal
			m.Priority = "P0"
			m.Evidence.Blocked = true
			if g.ObservedAt.After(m.Evidence.SourceAt) {
				m.Evidence.SourceAt = g.ObservedAt
			}
		}
	}
	return m, k
}

func detectObservations(st *state, a *CatAccount) []observation {
	return planObservations(st)[a.ID]
}

func planObservations(st *state) map[int64][]observation {
	out := map[int64][]observation{}
	if !st.cfg.Detect || st.det == nil || st.det.reg == nil {
		return out
	}
	planner := Planner{Registry: st.det.reg}
	for _, p := range st.det.Plans {
		item := st.det.Item(p.ItemID)
		if !p.Enabled || p.IntervalMinutes <= 0 || item == nil || !item.Enabled {
			continue
		}
		for _, row := range planner.Cover(context.Background(), p, *item, st.cat) {
			if !row.OK {
				continue
			}
			a := st.cat.Accounts[row.AccountID]
			fail := accountObservation(a, st.now, detectFail, "P1")
			fail.Scope = "account_plan_model"
			fail.Key = fmt.Sprintf("%d:%d:%s", a.ID, p.ID, row.Model)
			fail.Evidence = IncidentEvidence{Model: row.Model, PlanID: p.ID, Interval: p.IntervalMinutes}
			stale := fail
			stale.Type = detectStale
			stale.Priority = "P2"
			// Shared by item/credential/model just like the planner. A pending
			// or skipped run never breaks an error streak or refreshes stale.
			var last time.Time
			for _, r := range st.det.RunsFor(p.ItemID, a, row.Model) {
				if r.Status == RunQueued || r.Status == RunRunning {
					continue
				}
				t := r.QueuedAt
				if r.FinishedAt != nil {
					t = *r.FinishedAt
				}
				if t.IsZero() || t.After(st.now) {
					continue
				}
				switch r.Outcome {
				case OutcomeError:
					if last.IsZero() {
						last = t
					}
					fail.Evidence.Count++
					continue
				case OutcomePass, OutcomeFail, OutcomeLow, OutcomeSaved, OutcomeIgnored:
					if last.IsZero() {
						last = t
						fail.Result = normal
					}
				default:
					continue
				}
				break
			}
			fail.Evidence.SourceAt = last
			if fail.Evidence.Count >= 3 && st.now.Sub(last) < 24*time.Hour {
				fail.Result = abnormal
			}
			if !last.IsZero() {
				stale.Result = normal
			} else {
				last = p.CreatedAt
				if last.IsZero() {
					last = p.NextRunAt
				}
			}
			stale.Evidence.SourceAt = last
			if !last.IsZero() && st.now.Sub(last) > 2*time.Duration(p.IntervalMinutes)*time.Minute {
				stale.Result = abnormal
			}
			out[a.ID] = append(out[a.ID], fail, stale)
		}
	}
	return out
}

type incidentFacts struct {
	credentials map[int64]credentialFacts
	bills       map[int64][]BillingReading
	gates       map[int64]GateState
	rates       map[int64]rateFact
	pauses      map[int64]int
	minimum     int64
	basis       string
}

func observations(st *state, al *AllocationView, f incidentFacts) map[IncidentKey]observation {
	out := map[IncidentKey]observation{}
	emit := func(o observation) { out[o.IncidentKey] = o }
	reduced := map[int64]bool{}
	for _, l := range al.Lanes {
		o := observation{IncidentKey: IncidentKey{laneDead, "group_model", itoa(l.GroupID) + ":" + l.Model}, Priority: "P0", At: st.now, Result: normal,
			Evidence: IncidentEvidence{GroupID: l.GroupID, Model: l.Model}, Members: []IncidentMember{}}
		if g := st.cat.Groups[l.GroupID]; g != nil {
			o.Platform = g.Platform
		}
		if l.Mode == "dead" {
			o.Result = abnormal
		}
		for _, r := range l.Rows {
			if guardState(r) == StateReduced {
				reduced[r.AccountID] = true
			}
			if a := st.cat.Accounts[r.AccountID]; a != nil {
				o.Members = append(o.Members, IncidentMember{AccountID: a.ID, Platform: a.Platform})
			}
		}
		emit(o)
	}
	detected := planObservations(st)
	rc, _ := ruleCounts(st.rules)
	for _, a := range st.serving("") {
		id := a.ID
		site := incidentSite(a)
		m, key := credentialBilling(a, st.now, f.bills[id], f.gates[id], st.cfg, f.gates != nil, f.credentials[id], f.bills != nil && f.credentials != nil)
		emit(key)
		b := out[site]
		b.IncidentKey = site
		b.At = st.now
		if b.Platform == "" {
			b.Platform = a.Platform
		}
		b.Members = append(b.Members, m)
		if m.Result == abnormal {
			b.Result = abnormal
			if b.Priority == "" || m.Priority < b.Priority {
				b.Priority = m.Priority
			}
		} else if b.Result == "" || b.Result == normal {
			b.Result = m.Result
		}
		emit(b)
		day := st.tr.Sum(TFilter{Account: id, From: st.tr.NowBucket() - 23*3600})
		rate := rateObservation(a, st.now, f.rates[id], day, f.minimum, f.basis, reduced[id])
		if f.rates == nil {
			rate.Result = unknown
			rate.Evidence.Window = ""
			rate.Evidence.Basis = "unavailable"
		}
		emit(rate)
		zero := accountObservation(a, st.now, zeroWeight, "P3")
		zero.Result = normal
		if rc[id].mostlyZero() && day.Requests == 0 && a.IsNew(newAccountDays, st.now) {
			zero.Result = abnormal
		}
		emit(zero)
		pause := accountObservation(a, st.now, repeatPause, "P3")
		if f.pauses != nil {
			pause.Result = normal
			pause.Evidence.Count = f.pauses[id]
			if pause.Evidence.Count > 0 {
				pause.Result = abnormal
			}
		}
		emit(pause)
		for _, o := range detected[id] {
			emit(o)
		}
	}
	return out
}

func (s *Service) incidentFacts(ctx context.Context, st *state, repo *Repository) incidentFacts {
	var f incidentFacts
	var err error
	if f.credentials, err = repo.credentialFacts(ctx, st.now); err != nil {
		log.Printf("[dispatch.incidents] proof: %v", err)
	}
	if f.bills, err = repo.BillingReadings(ctx, st.now.Add(-97*time.Hour), 0); err != nil {
		log.Printf("[dispatch.incidents] billing: %v", err)
		f.bills = nil
	}
	if list, e := repo.LoadGateStates(ctx); e == nil {
		f.gates = map[int64]GateState{}
		for _, g := range list {
			f.gates[g.AccountID] = g
		}
		if s.GateLayer != nil {
			for id, g := range s.GateLayer.States() {
				if g.ObservedAt.After(f.gates[id].ObservedAt) {
					f.gates[id] = g
				}
			}
		}
	} else {
		log.Printf("[dispatch.incidents] gates: %v", e)
	}
	f.minimum = st.health.Rules.MinSample
	f.basis = "dispatch.rules.min_sample"
	if st.cfg.SameAsChannel && s.Channel != nil {
		// A failed channel config read must not silently lower the sample floor.
		cfg, _, e := s.Channel.Load(ctx)
		if e != nil {
			log.Printf("[dispatch.incidents] channel rules: %v", e)
			f.basis = "unavailable"
		} else {
			f.basis = "channel.rules.min_sample"
			f.minimum = cfg.Rules.MinSample
			st.health.Rules = cfg.Rules
		}
	}
	if f.minimum <= 0 && f.basis != "unavailable" {
		f.minimum = channelstatus.DefaultRules().MinSample
		f.basis = "default.min_sample"
	}
	if rows, e := repo.db.QueryContext(ctx, `SELECT account_id,count(*) FROM plus_dispatch_timeline WHERE kind='escalate' AND at >= $1 AND at < $2 GROUP BY account_id`, st.now.Add(-24*time.Hour), st.now); e == nil {
		f.pauses = map[int64]int{}
		for rows.Next() {
			var id int64
			var count int
			if e = rows.Scan(&id, &count); e != nil {
				f.pauses = nil
				break
			}
			f.pauses[id] = count
		}
		if rows.Err() != nil {
			f.pauses = nil
		}
		rows.Close()
	} else {
		log.Printf("[dispatch.incidents] pauses: %v", e)
	}
	if f.basis == "unavailable" {
		return f
	}
	child, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if f.rates, err = incidentWindow(child, repo.db, st.now, st.health.Rules.IgnoredCategories); err != nil {
		log.Printf("[dispatch.incidents] window: %v", err)
		f.rates = nil
	}
	return f
}
