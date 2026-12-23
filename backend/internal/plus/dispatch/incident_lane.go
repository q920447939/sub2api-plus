package dispatch

import (
	"context"
	"database/sql"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// laneDeadMinRejects is the 24h no-account rejection floor before a lane
// without any candidate account becomes a reminder. A single typo or probe
// should not open an incident.
const laneDeadMinRejects = 5

// laneFact is the 24h request summary for one group × model. Rejects are
// gateway routing rejections because no serving account supports the model;
// they are excluded from traffic/error rates on purpose but still prove demand.
type laneFact struct {
	OK         int64
	LastOK     time.Time
	Rejects    int64
	Rejects503 int64 // routing 503 subset of Rejects, also counted by traffic
	LastReject time.Time
	LastReq    time.Time
}

// incidentLaneFacts aggregates successes and failures per lane in two bounded
// reads over usage_logs and ops_error_logs.
func incidentLaneFacts(ctx context.Context, db *sql.DB, at time.Time) (map[laneKey]laneFact, error) {
	rows, err := db.QueryContext(ctx, `
WITH ok AS (
  SELECT group_id, COALESCE(NULLIF(requested_model,''), NULLIF(model,''), '') AS model,
         COUNT(*) AS n, MAX(created_at) AS latest
  FROM usage_logs
  WHERE created_at >= $1 AND created_at < $2 AND group_id IS NOT NULL AND account_id > 0
    AND COALESCE(NULLIF(requested_model,''), NULLIF(model,''), '') <> ''
  GROUP BY 1, 2
), err AS (
  SELECT group_id, COALESCE(NULLIF(requested_model,''), NULLIF(model,''), '') AS model,
         COUNT(*) FILTER (WHERE COALESCE(account_id,0)=0 AND COALESCE(error_phase,'')='routing'
                            AND COALESCE(status_code,0) IN (404,503)) AS rejects,
         COUNT(*) FILTER (WHERE COALESCE(account_id,0)=0 AND COALESCE(error_phase,'')='routing'
                            AND COALESCE(status_code,0)=503) AS rejects503,
         MAX(created_at) FILTER (WHERE COALESCE(account_id,0)=0 AND COALESCE(error_phase,'')='routing'
                            AND COALESCE(status_code,0) IN (404,503)) AS last_reject,
         MAX(created_at) AS latest
  FROM ops_error_logs
  WHERE created_at >= $1 AND created_at < $2 AND group_id IS NOT NULL
    AND NOT COALESCE(is_count_tokens, false)
    AND COALESCE(error_owner,'') <> 'client'
    AND COALESCE(NULLIF(requested_model,''), NULLIF(model,''), '') <> ''
  GROUP BY 1, 2
)
SELECT COALESCE(ok.group_id, err.group_id),
       COALESCE(ok.model, err.model),
       COALESCE(ok.n, 0), ok.latest,
       COALESCE(err.rejects, 0), COALESCE(err.rejects503, 0), err.last_reject, err.latest
FROM ok FULL OUTER JOIN err ON ok.group_id = err.group_id AND ok.model = err.model`, at.Add(-24*time.Hour), at)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[laneKey]laneFact{}
	for rows.Next() {
		var (
			group, okN, rejects, rejects503 int64
			model                           string
			lastOK, lastRej, lastE          sql.NullTime
		)
		if err := rows.Scan(&group, &model, &okN, &lastOK, &rejects, &rejects503, &lastRej, &lastE); err != nil {
			return nil, err
		}
		f := laneFact{OK: okN, Rejects: rejects, Rejects503: rejects503}
		if lastOK.Valid {
			f.LastOK = lastOK.Time
		}
		if lastRej.Valid {
			f.LastReject = lastRej.Time
		}
		if lastOK.Valid && (lastE.Time.IsZero() || lastOK.Time.After(lastE.Time)) {
			f.LastReq = lastOK.Time
		} else if lastE.Valid {
			f.LastReq = lastE.Time
		}
		out[laneKey{Group: group, Model: model}] = f
	}
	return out, rows.Err()
}

// explicitlySupports reports an explicit model_mapping / allowed_models match;
// an empty mapping or passthrough "allow everything" default is not evidence.
func (a *CatAccount) explicitlySupports(model string) bool {
	return service.PlusAccountExplicitlySupportsModel(a.Platform, a.Type, a.creds, a.extra, model)
}

// supportedElsewhere reports whether another active group on the same platform
// actually provides the model: a serving account that supports it and either
// names it explicitly in model_mapping/allowed_models, or served it successfully
// in the last 24h. Accounts whose empty mapping only means "allow all" do not count.
func supportedElsewhere(cat *Catalog, groupID int64, model string, lanes map[laneKey]laneFact) bool {
	if cat == nil || cat.Groups == nil || model == "" {
		return false
	}
	src := cat.Groups[groupID]
	if src == nil {
		return false
	}
	platform := src.Platform
	for _, g := range cat.Groups {
		if g == nil || g.ID == groupID || !g.Active() || g.Platform != platform {
			continue
		}
		served := lanes != nil && lanes[laneKey{Group: g.ID, Model: model}].OK > 0
		for _, id := range g.Accounts {
			a := cat.Accounts[id]
			if a == nil || !a.Serving() || !a.Supports(model) {
				continue
			}
			if a.Platform != "" && g.Platform != "" && a.Platform != g.Platform {
				continue
			}
			if served || a.explicitlySupports(model) {
				return true
			}
		}
	}
	return false
}

func laneDeadReasonRank(code string) int {
	switch code {
	case string(ReasonModelUnavailable):
		return 1
	case string(ReasonModelDenied):
		return 2
	case string(ReasonBalanceEmpty), string(ReasonKeyInvalid):
		return 3
	case string(ReasonGuardAvoid), string(ReasonGuardEscalate):
		return 4
	case string(ReasonNoChannel):
		return 5
	}
	return 99
}

// laneDeadReason picks the most actionable machine reason why every candidate
// on a dead lane is blocked.
func (s *Service) laneDeadReason(lane AllocLane) string {
	if s.Policy == nil {
		return "blocked"
	}
	l := alloc.Lane{GroupID: lane.GroupID, Model: lane.Model}
	best, rank := "", 100
	for _, r := range lane.Rows {
		if r.Gate != "block" {
			continue
		}
		for _, reason := range s.Policy.Describe(l, r.AccountID) {
			code := string(reason.Code)
			if rk := laneDeadReasonRank(code); rk < rank {
				best, rank = code, rk
			}
		}
	}
	if best == "" {
		return "blocked"
	}
	return best
}

// laneObservation turns one lane analysis into an incident observation.
// Cooldown expiry alone never resolves: a success after the last failure is
// required; a removed route keeps its priority and reason as evidence changes.
func laneObservation(st *state, l AllocLane, f incidentFacts) observation {
	key := IncidentKey{laneDead, "group_model", itoa(l.GroupID) + ":" + l.Model}
	o := observation{IncidentKey: key, At: st.now, Result: normal, Priority: "P0",
		Evidence: IncidentEvidence{GroupID: l.GroupID, Model: l.Model, LaneReason: l.Reason}, Members: []IncidentMember{}}
	if g := st.cat.Groups[l.GroupID]; g != nil {
		o.Platform = g.Platform
	}
	for _, r := range l.Rows {
		if a := st.cat.Accounts[r.AccountID]; a != nil {
			o.Members = append(o.Members, IncidentMember{AccountID: a.ID, Platform: a.Platform})
		}
	}
	var fact laneFact
	if f.lanes != nil {
		fact = f.lanes[laneKey{l.GroupID, l.Model}]
	}
	var agg, zeroAgg Agg
	if st.tr != nil {
		from := st.tr.NowBucket() - 23*3600
		agg = st.tr.Sum(TFilter{Group: l.GroupID, Model: l.Model, From: from})
		// Traffic also counts unsigned 503 rejections once that error category is
		// not ignored; subtract that overlap so one request is counted once.
		zeroAgg = st.tr.Sum(TFilter{Group: l.GroupID, Model: l.Model, Accounts: map[int64]bool{0: true}, From: from})
	}
	demand := fact.OK > 0 || fact.Rejects > 0 || !fact.LastReq.IsZero() || agg.Total() > 0
	o.Evidence.DayOK = fact.OK
	o.Evidence.DayFail = fact.Rejects + agg.ClientFail() - min(zeroAgg.NoAccountFail, fact.Rejects503)
	o.Evidence.Latest = fact.LastReq

	if l.Reason == laneNoCandidate {
		o.Evidence.LaneReason = laneNoCandidate
		o.Evidence.Elsewhere = supportedElsewhere(st.cat, l.GroupID, l.Model, f.lanes)
		o.Priority = "P2"
		if !o.Evidence.Elsewhere {
			o.Priority = "P3"
		}
		if f.lanes != nil && !demand {
			o.Retire = "no_demand"
			return o
		}
		o.Result = abnormal
		return o
	}
	if l.Mode == "dead" {
		if o.Evidence.LaneReason == "" {
			o.Evidence.LaneReason = "blocked"
		}
		if f.lanes != nil && !demand {
			o.Retire = "no_demand"
			return o
		}
		o.Result = abnormal
		o.Priority = "P0"
		return o
	}
	// Candidates exist and are not all blocked. Without new proof this only
	// means the lane can be tried again.
	o.Evidence.LaneReason = ""
	if f.lanes != nil && !demand {
		o.Retire = "no_demand"
		return o
	}
	// A success only proves recovery when no later failure or rejection
	// happened after it in the same window.
	if !fact.LastOK.IsZero() && !fact.LastOK.After(st.now) &&
		!fact.LastReq.After(fact.LastOK) && !fact.LastReject.After(fact.LastOK) {
		o.Result = normal
		o.Evidence.LatestOK = fact.LastOK
		return o
	}
	o.Result = unknown
	return o
}
