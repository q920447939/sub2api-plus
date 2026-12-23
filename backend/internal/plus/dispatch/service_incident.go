package dispatch

import (
	"context"
	"database/sql"
	"log"
	"time"
)

// The read-only composition root never starts this worker. One evaluator per
// database/minute; the transaction watermark also fences late/replayed ticks.
func (s *Service) runIncidents(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		child, cancel := context.WithTimeout(ctx, 50*time.Second)
		if err := s.incidentTick(child); err != nil {
			log.Printf("[dispatch.incidents] tick: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) incidentTick(ctx context.Context) error {
	// Claim one bounded lease in autocommit. No pinned connection or idle
	// transaction during expensive collection. On cancellation the next tick
	// can retry; the locked evaluation watermark still fences late writers.
	var at time.Time
	err := s.DB.QueryRowContext(ctx, `UPDATE plus_dispatch_incident_clock SET lease_until=now()+interval '50 seconds'
 WHERE singleton AND (lease_until IS NULL OR lease_until<=now())
 AND (evaluated_at IS NULL OR evaluated_at<date_trunc('minute',now())) RETURNING now()`).Scan(&at)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	// A cached pre-change directory cannot prove a member left the site.
	st, err := s.loadSnapshot(ctx, s.Snap.Catalog != nil)
	if err != nil {
		return err
	}
	st.now = at.UTC()
	repo := NewRepository(s.DB)
	facts := s.incidentFacts(ctx, st, repo)
	lanes, err := s.incidentLanes(ctx, st, facts)
	if err != nil {
		return err
	}
	cat := *st.cat
	cat.detComplete = st.det != nil && (!st.cfg.Detect || st.det.reg != nil)
	return repo.applyCatalog(ctx, st.now, observations(st, lanes, facts), &cat)
}

func (s *Service) activeIncidents(ctx context.Context, account int64) ([]Incident, error) {
	if s.DB == nil {
		return []Incident{}, nil
	}
	return NewRepository(s.DB).listIncidents(ctx, account, 0, false)
}

type IncidentHint struct {
	ID             int64  `json:"id"`
	Type           string `json:"type_code"`
	Priority       string `json:"priority"`
	Status         string `json:"status"`
	Result         string `json:"result"`
	Blocked        bool   `json:"blocked,omitempty"`
	MemberPriority string `json:"member_priority,omitempty"`
}

func attachIncidents(rows []AccountRow, items []Incident) {
	byID := map[int64]*AccountRow{}
	for i := range rows {
		rows[i].Needs = false
		rows[i].Incidents = []IncidentHint{}
		byID[rows[i].ID] = &rows[i]
	}
	for _, x := range items {
		for _, m := range x.Members {
			if r := byID[m.AccountID]; r != nil && m.ReleasedAt == nil {
				hint := IncidentHint{ID: x.ID, Type: x.Type, Priority: x.Priority, Status: x.Status, Result: x.Result, Blocked: x.Evidence.Blocked}
				if x.Type == balanceLow {
					hint.Result = m.Result
					hint.Blocked = m.Evidence.Blocked
					hint.MemberPriority = m.Priority
				}
				r.Incidents = append(r.Incidents, hint)
				r.Needs = r.Needs || x.needs()
			}
		}
	}
}

// allocationOf omits lanes with zero candidates. Keep observing previously
// dead lanes after traffic stops so a policy fix can be verified.
func (s *Service) incidentLanes(ctx context.Context, st *state, f incidentFacts) (*AllocationView, error) {
	prior, err := readIncidents(ctx, s.DB, `SELECT snapshot FROM plus_dispatch_incident WHERE type_code='LANE_DEAD' AND NOT(snapshot ? 'cleared_at')`)
	if err != nil {
		return nil, err
	}
	lanes := NewLanes(st.cat, st.tr, st.rules, s.systemLayers()...).WithLocks(st.locks)
	out := &AllocationView{}
	seen := map[laneKey]bool{}
	observe := func(id int64, m laneModel) {
		k := laneKey{id, m.Model}
		if seen[k] || m.Model == "" {
			return
		}
		seen[k] = true
		g := st.cat.Groups[id]
		if g == nil || !g.Active() {
			return
		}
		lane, ok := lanes.explain(id, m)
		if !ok {
			lane = AllocLane{GroupID: id, Model: m.Model, Mode: "dead", Reason: laneNoCandidate}
		} else if lane.Mode == "dead" {
			lane.Reason = s.laneDeadReason(lane)
		}
		out.Lanes = append(out.Lanes, lane)
	}
	for _, id := range st.cat.GroupIDs {
		for _, m := range lanes.GroupModels(id) {
			observe(id, m)
		}
	}
	// GroupModels intentionally filters accounts for the allocation UI.
	// A known route still exists when its last serving account leaves.
	st.tr.Each(TFilter{From: st.tr.NowBucket() - 23*3600}, func(r *TRow) {
		if r.Group > 0 && r.Model != "" && r.Total() > 0 {
			observe(r.Group, laneModel{Model: r.Model})
		}
	})
	// Rejections because no serving account supports the model never reach an
	// account, so they are absent from traffic and GroupModels. Discover them
	// from the 24h request facts once they cross the noise floor.
	for k, v := range f.lanes {
		if v.Rejects >= laneDeadMinRejects {
			observe(k.Group, laneModel{Model: k.Model})
		}
	}
	for _, x := range prior {
		observe(x.Evidence.GroupID, laneModel{Model: x.Evidence.Model})
	}
	return out, nil
}
