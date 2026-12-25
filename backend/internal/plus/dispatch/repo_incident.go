package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/lib/pq"
)

type IncidentEvent struct {
	ID         int64     `json:"id"`
	IncidentID int64     `json:"incident_id"`
	At         time.Time `json:"at"`
	Action     string    `json:"action"`
	ActorName  string    `json:"actor_name,omitempty"`
	ActorID    int64     `json:"actor_id,omitempty"`
	AccountID  int64     `json:"account_id,omitempty"`
	Before     *Incident `json:"before,omitempty"`
	After      Incident  `json:"after"`
}

type incidentQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readIncidents(ctx context.Context, q incidentQuery, query string, args ...any) ([]Incident, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Incident{}
	for rows.Next() {
		var data []byte
		var x Incident
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Every writer serializes on the affected roots; the clock also serializes
// ticks, including ticks with no active episodes. No read path takes this lock.
func (r *Repository) applyIncidents(ctx context.Context, at time.Time, obs map[IncidentKey]observation) error {
	return r.applyCatalog(ctx, at, obs, nil)
}
func (r *Repository) applyCatalog(ctx context.Context, at time.Time, obs map[IncidentKey]observation, cat *Catalog) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var last sql.NullTime
	if err = tx.QueryRowContext(ctx, "SELECT evaluated_at FROM plus_dispatch_incident_clock WHERE singleton FOR UPDATE").Scan(&last); err != nil {
		return err
	}
	if last.Valid && !at.After(last.Time) {
		return nil
	}
	rows, err := readIncidents(ctx, tx, `SELECT snapshot FROM plus_dispatch_incident WHERE NOT (snapshot ? 'cleared_at') ORDER BY id FOR UPDATE`)
	if err != nil {
		return err
	}
	// Sample time fences replays. Record time is taken after the row locks,
	// including a manual action committed while facts were being collected.
	var recorded time.Time
	if err = tx.QueryRowContext(ctx, "SELECT GREATEST(clock_timestamp(),$1::timestamptz)", at).Scan(&recorded); err != nil {
		return err
	}
	live := map[IncidentKey]Incident{}
	byID := map[int64]IncidentKey{}
	var retired []IncidentEvent
	for _, x := range rows {
		live[x.IncidentKey] = x
		byID[x.ID] = x.IncidentKey
		recorded = laterTime(recorded, x.RecordedAt.Add(time.Microsecond))
	}
	changes := map[IncidentKey]IncidentEvent{}
	var newKeys []IncidentKey
	for k, o := range obs {
		if !o.At.Equal(at) {
			continue
		}
		old, exists := live[k]
		o = reconcileScope(old, o, cat)
		if end, roll := nextEpisode(old, o); roll {
			retired = append(retired, IncidentEvent{At: recorded, Action: "superseded", Before: &old, After: end})
			exists = false
		}
		start := old
		if !exists {
			start = Incident{}
		}
		x, action := evolve(start, o)
		if x.Version == 0 || !x.ObservedAt.Equal(at) {
			continue
		}
		ev := IncidentEvent{At: at, Action: action, After: x}
		if exists {
			ev.Before = &old
		} else {
			newKeys = append(newKeys, k)
		}
		changes[k] = ev
	}
	// Missing scope is unknown, not a disappearance-based resolution.
	for k, x := range live {
		if _, ok := obs[k]; ok {
			continue
		}
		next, action := evolve(x, reconcileScope(x, observation{IncidentKey: k, At: at, Result: unknown}, cat))
		if next.ObservedAt.Equal(at) {
			changes[k] = IncidentEvent{Before: &x, After: next, Action: action, At: at}
		}
	}
	if len(newKeys) > 0 {
		data, err := json.Marshal(newKeys)
		if err != nil {
			return err
		}
		ids, err := tx.QueryContext(ctx, `SELECT k.type_code,k.scope_type,k.scope_key,nextval('plus_dispatch_incident_seq'),
    COALESCE((SELECT i.id FROM plus_dispatch_incident i WHERE (i.type_code,i.scope_type,i.scope_key)=(k.type_code,k.scope_type,k.scope_key) ORDER BY i.id DESC LIMIT 1),0)
    FROM jsonb_to_recordset($1::jsonb) AS k(type_code text,scope_type text,scope_key text)`, string(data))
		if err != nil {
			return err
		}
		for ids.Next() {
			var k IncidentKey
			var id, prev int64
			if err = ids.Scan(&k.Type, &k.Scope, &k.Key, &id, &prev); err != nil {
				ids.Close()
				return err
			}
			ev := changes[k]
			ev.After.ID = id
			ev.After.RecurrenceOf = prev
			changes[k] = ev
		}
		if err = ids.Err(); err != nil {
			return err
		}
		ids.Close()
	}
	// The old mute had no type or scope. Import it on the first successful
	// batch only. A mute must never hide other, unmuted members of a site.
	if !last.Valid {
		if err = importLegacyMutes(ctx, tx, changes, at); err != nil {
			return err
		}
	}
	batch := make([]IncidentEvent, 0, len(changes))
	for k, ev := range changes {
		ev.At = recorded
		if k.Type == rateLow {
			causeID := linkedCause(ev.After, obs[k], live, changes, byID)
			if causeID != ev.After.CauseID {
				ev.After.CauseID = causeID
				if ev.Action == "" {
					ev.Action = "cause_changed"
					ev.After.Version++
				}
			}
		}
		batch = append(batch, ev)
	}
	if err = saveIncidentBatch(ctx, tx, retired); err != nil {
		return err
	}
	if err = saveIncidentBatch(ctx, tx, batch); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE plus_dispatch_incident_clock SET evaluated_at=$1,lease_until=NULL WHERE singleton", at); err != nil {
		return err
	}
	return tx.Commit()
}

// A constant number of round trips for all scopes. Append events only for
// meaningful changes, not every refresh of numeric background evidence.
func saveIncidentBatch(ctx context.Context, tx *sql.Tx, batch []IncidentEvent) error {
	if len(batch) == 0 {
		return nil
	}
	for i := range batch {
		ev := &batch[i]
		ev.After.RecordedAt = ev.At
		if ev.Action == "" {
			ev.Before = nil
			continue
		}
		// Use the event clock for membership intervals too. An older sample
		// cannot move the release boundary ahead of a concurrent receipt.
		ev.After.Members = slices.Clone(ev.After.Members)
		for j := range ev.After.Members {
			m := &ev.After.Members[j]
			if m.JoinedAt.Equal(ev.After.ObservedAt) && ev.ActorID == 0 {
				m.JoinedAt = ev.At
			}
			if m.ReleasedAt != nil && m.ReleasedAt.Equal(ev.After.ObservedAt) && ev.ActorID == 0 {
				m.ReleasedAt = &ev.At
			}
		}
	}
	data, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `WITH input AS (
    SELECT e, e->'after' AS s,(e->'after'->>'id')::bigint AS id
    FROM jsonb_array_elements($1::jsonb) AS e
 ), saved AS (
    INSERT INTO plus_dispatch_incident(id,snapshot) SELECT id,s FROM input
    ON CONFLICT (id) DO UPDATE SET snapshot=excluded.snapshot RETURNING id
 ), members AS (
    INSERT INTO plus_dispatch_incident_entity(incident_id,account_id,joined_at,released_at,release_reason)
    SELECT i.id,(m->>'account_id')::bigint,(m->>'joined_at')::timestamptz,(m->>'released_at')::timestamptz,m->>'release_reason'
    FROM input i JOIN saved USING(id) CROSS JOIN LATERAL jsonb_array_elements(s->'members') m
    WHERE e->>'action'<>''
    ON CONFLICT(incident_id,account_id,joined_at) DO UPDATE SET released_at=excluded.released_at,release_reason=excluded.release_reason
    WHERE plus_dispatch_incident_entity.released_at IS NULL AND excluded.released_at IS NOT NULL
 )
 INSERT INTO plus_dispatch_incident_event(incident_id,version,at,action,actor_id,account_id,before_state,after_state)
 SELECT i.id,(s->>'version')::bigint,(e->>'at')::timestamptz,e->>'action',(e->>'actor_id')::bigint,(e->>'account_id')::bigint,e->'before',s
 FROM input i JOIN saved USING(id) WHERE e->>'action'<>''`, string(data))
	return err
}

func (r *Repository) actIncident(ctx context.Context, id int64, cmd incidentCommand, actor int64) (Incident, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Incident{}, err
	}
	defer tx.Rollback()
	list, err := readIncidents(ctx, tx, `SELECT snapshot FROM plus_dispatch_incident WHERE id=$1 FOR UPDATE`, id)
	if err != nil {
		return Incident{}, err
	}
	if len(list) == 0 {
		return Incident{}, ErrNotFound
	}
	now, err := incidentRecordTime(ctx, tx, list)
	if err != nil {
		return Incident{}, err
	}
	x, err := manual(list[0], cmd, actor, now)
	if err != nil {
		return Incident{}, err
	}
	if err = saveIncidentBatch(ctx, tx, []IncidentEvent{{At: now, Before: &list[0], After: x, Action: cmd.Action, ActorID: actor}}); err != nil {
		return Incident{}, err
	}
	x.RecordedAt = now
	return x, tx.Commit()
}

// Account actions keep their original API and effects. Record the operator's
// result without treating an ack or a cached probe response as recovery.
func (r *Repository) noteAccount(ctx context.Context, account, actor int64, action string) error {
	return r.noteAccountAt(ctx, account, actor, action, time.Now().UTC())
}
func (r *Repository) noteAccountAt(ctx context.Context, account, actor int64, action string, started time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	list, err := readIncidents(ctx, tx, `SELECT snapshot FROM plus_dispatch_incident i WHERE type_code IN ('BALANCE_LOW','KEY_INVALID')
 AND (NOT(snapshot ? 'closed_at') OR (snapshot->>'closed_at')::timestamptz >= $2 OR
    (status='resolved' AND (snapshot->>'recorded_at')::timestamptz >= $2))
 AND EXISTS (SELECT 1 FROM plus_dispatch_incident_entity m WHERE m.incident_id=i.id AND account_id=$1
 AND joined_at<=$2 AND (released_at IS NULL OR released_at >= $2))
 ORDER BY id FOR UPDATE`, account, started)
	if err != nil {
		return err
	}
	now, err := incidentRecordTime(ctx, tx, list)
	if err != nil {
		return err
	}
	// Receipts never mutate the aggregate or consume a lifecycle version.
	if len(list) > 0 {
		ids := make([]int64, 0, len(list))
		for _, x := range list {
			ids = append(ids, x.ID)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO plus_dispatch_incident_event(incident_id,at,action,actor_id,account_id,after_state)
    SELECT id,$2,$3,$4,$5,snapshot FROM plus_dispatch_incident WHERE id=ANY($1) ORDER BY id`, pq.Array(ids), now, action, actor, account)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Repository) listIncidents(ctx context.Context, account, before int64, history bool) ([]Incident, error) {
	page, err := r.incidentPage(ctx, account, before, history, "")
	return page.Items, err
}

const incidentPageSize = 50

type incidentPage struct {
	Items   []Incident `json:"items"`
	HasMore bool       `json:"has_more"`
}

func (r *Repository) incidentPage(ctx context.Context, account, before int64, history bool, platform string) (incidentPage, error) {
	page, err := r.incidentSnapshots(ctx, account, before, history, platform)
	if err != nil {
		return incidentPage{}, err
	}
	if err := r.attachAcknowledgements(ctx, page.Items); err != nil {
		return incidentPage{}, err
	}
	return page, nil
}

// Restricted readers never need to look up operators or join their profiles.
func (r *Repository) incidentSnapshots(ctx context.Context, account, before int64, history bool, platform string) (incidentPage, error) {
	q, args := filteredIncidentSQL(account, before, history, platform)
	xs, err := readIncidents(ctx, r.db, q, args...)
	if err != nil {
		return incidentPage{}, err
	}
	more := history && len(xs) > incidentPageSize
	if more {
		xs = xs[:incidentPageSize]
	}
	return incidentPage{Items: xs, HasMore: more}, nil
}

// Never attribute an acknowledgement to a later snooze or dismissal. Existing
// snapshots also have the acknowledgement time, so no backfill is necessary.
func (r *Repository) attachAcknowledgements(ctx context.Context, xs []Incident) error {
	var ids []int64
	byID := map[int64]*Incident{}
	for i := range xs {
		if xs[i].AcknowledgedAt != nil {
			ids = append(ids, xs[i].ID)
			byID[xs[i].ID] = &xs[i]
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT ON (incident_id) incident_id,actor_id
        FROM plus_dispatch_incident_event WHERE incident_id=ANY($1) AND action='acknowledge'
        AND actor_id IS NOT NULL ORDER BY incident_id,id DESC`, pq.Array(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	var actors []int64
	for rows.Next() {
		var id, actor int64
		if err = rows.Scan(&id, &actor); err != nil {
			return err
		}
		byID[id].AcknowledgedBy = actor
		actors = append(actors, actor)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	names := r.actorNames(ctx, actors)
	for _, x := range byID {
		x.AcknowledgedName = names[x.AcknowledgedBy]
	}
	return nil
}

func incidentListSQL(account, before int64, history bool) (string, []any) {
	return filteredIncidentSQL(account, before, history, "")
}

func filteredIncidentSQL(account, before int64, history bool, platform string) (string, []any) {
	var args []any
	param := func(v any) string {
		args = append(args, v)
		return "$" + itoa(int64(len(args)))
	}
	var prefix, where, order string
	if account > 0 && history {
		// Walk the sparse account index first, deduplicating repeated joins.
		prefix = `SELECT i.snapshot FROM (SELECT DISTINCT incident_id FROM plus_dispatch_incident_entity WHERE account_id=` + param(account)
		if before > 0 {
			prefix += " AND incident_id<" + param(before)
		}
		prefix += ` ORDER BY incident_id DESC) m CROSS JOIN LATERAL (
            SELECT snapshot FROM plus_dispatch_incident i WHERE i.id=m.incident_id AND `
		order = " LIMIT 1) i ORDER BY m.incident_id DESC"
	} else {
		prefix = "SELECT i.snapshot FROM plus_dispatch_incident i WHERE "
		if account > 0 {
			where += " AND EXISTS (SELECT 1 FROM plus_dispatch_incident_entity m WHERE m.incident_id=i.id AND m.account_id=" + param(account) + " AND m.released_at IS NULL)"
		}
		if before > 0 {
			where += " AND i.id<" + param(before)
		}
		order = " ORDER BY i.id DESC"
	}
	if platform != "" {
		// The first account observed at a site does not own the site. Keep the
		// whole snapshot, including released members for historical matching.
		p := param(platform)
		live := ""
		if !history {
			live = " AND member->>'released_at' IS NULL"
		}
		where += ` AND CASE WHEN i.scope_type='site' THEN EXISTS (
            SELECT 1 FROM jsonb_array_elements(i.snapshot->'members') member
            WHERE member->>'platform'=` + p + live + `) ELSE i.snapshot->>'platform'=` + p + " END"
	}
	if history {
		return prefix + "i.status IN ('resolved','dismissed')" + where + order + " LIMIT " + itoa(incidentPageSize+1), args
	}
	return prefix + "i.status IN ('open','acknowledged','snoozed','verifying')" + where + " ORDER BY i.priority,i.id DESC", args
}

func incidentRecordTime(ctx context.Context, tx *sql.Tx, list []Incident) (time.Time, error) {
	var now time.Time
	err := tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now)
	for _, x := range list {
		now = laterTime(now, x.RecordedAt.Add(time.Microsecond))
	}
	return now, err
}

type incidentDetail struct {
	HasMore bool            `json:"has_more"`
	Item    Incident        `json:"item"`
	Events  []IncidentEvent `json:"events"`
}

func (r *Repository) incidentDetail(ctx context.Context, id, before int64) (incidentDetail, error) {
	d := incidentDetail{Events: []IncidentEvent{}}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	items, err := readIncidents(ctx, tx, "SELECT snapshot FROM plus_dispatch_incident WHERE id=$1", id)
	if err != nil {
		return d, err
	}
	if len(items) == 0 {
		return d, ErrNotFound
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,at,action,COALESCE(actor_id,0),COALESCE(account_id,0),before_state,after_state
 FROM plus_dispatch_incident_event WHERE incident_id=$1 AND ($2::bigint=0 OR id<$2) ORDER BY id DESC LIMIT $3`, id, before, incidentPageSize+1)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(d.Events) == incidentPageSize {
			d.HasMore = true
			break
		}
		e := IncidentEvent{IncidentID: id}
		var pre, post []byte
		if err = rows.Scan(&e.ID, &e.At, &e.Action, &e.ActorID, &e.AccountID, &pre, &post); err != nil {
			return d, err
		}
		if len(pre) > 0 {
			if err = json.Unmarshal(pre, &e.Before); err != nil {
				return d, err
			}
		}
		if err = json.Unmarshal(post, &e.After); err != nil {
			return d, err
		}
		d.Events = append(d.Events, e)
	}
	if err = rows.Err(); err != nil {
		return d, err
	}
	if err = rows.Close(); err != nil {
		return d, err
	}
	if err = tx.Commit(); err != nil {
		return d, err
	}
	if err = r.attachAcknowledgements(ctx, items); err != nil {
		return d, err
	}
	d.Item = items[0]
	ids := []int64{}
	for _, e := range d.Events {
		if e.ActorID > 0 {
			ids = append(ids, e.ActorID)
		}
	}
	names := r.actorNames(ctx, ids)
	for i := range d.Events {
		d.Events[i].ActorName = names[d.Events[i].ActorID]
	}
	return d, nil
}

func importLegacyMutes(ctx context.Context, tx *sql.Tx, changes map[IncidentKey]IncidentEvent, at time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT account_id,snooze_until,coalesce(operator_id,0) FROM plus_dispatch_snooze WHERE snooze_until>$1`, at)
	if err != nil {
		return err
	}
	defer rows.Close()
	type mute struct {
		until time.Time
		actor int64
	}
	mutes := map[int64]mute{}
	for rows.Next() {
		var id int64
		var m mute
		if err = rows.Scan(&id, &m.until, &m.actor); err != nil {
			return err
		}
		mutes[id] = m
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for k, ev := range changes {
		if ev.Before != nil || k.Type == laneDead || ev.After.Priority == "P3" {
			continue
		}
		var first mute
		for _, member := range ev.After.Members {
			m, found := mutes[member.AccountID]
			if !found {
				first = mute{}
				break
			}
			if first.until.IsZero() || m.until.Before(first.until) {
				first = m
			}
		}
		if !first.until.IsZero() {
			ev.After.Status = knownStatus
			ev.After.SnoozeUntil = &first.until
			ev.Action = "imported_snooze"
			ev.ActorID = first.actor
			ev.After.ActorID = first.actor
			changes[k] = ev
		}
	}
	return nil
}

// Compact feed for the account history. Never copy incident actions into
// guard tables or let them enter guard statistics.
type IncidentActivity struct {
	// Severity for this account at the time of the event, not the whole site's.
	MemberPriority string    `json:"member_priority,omitempty"`
	ID             int64     `json:"id"`
	IncidentID     int64     `json:"incident_id"`
	At             time.Time `json:"at"`
	Action         string    `json:"action"`
	Type           string    `json:"type_code"`
	ActorName      string    `json:"actor_name,omitempty"`
	ActorID        int64     `json:"actor_id,omitempty"`
}

func (r *Repository) incidentActivity(ctx context.Context, account int64) ([]IncidentActivity, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT e.id,e.incident_id,e.at,e.action,i.type_code,COALESCE(e.actor_id,0),
 CASE WHEN i.type_code='BALANCE_LOW' THEN COALESCE((
   SELECT m->>'priority' FROM jsonb_array_elements(e.after_state->'members') m
   WHERE m->>'account_id'=$1::bigint::text AND m->>'result'='abnormal' AND m->>'released_at' IS NULL LIMIT 1
 ),'') ELSE '' END
 FROM plus_dispatch_incident_event e JOIN plus_dispatch_incident i ON i.id=e.incident_id
 WHERE e.account_id=$1 OR (e.account_id IS NULL AND EXISTS (
 SELECT 1 FROM plus_dispatch_incident_entity m WHERE m.account_id=$1 AND m.incident_id=e.incident_id
 AND e.at>=m.joined_at AND (m.released_at IS NULL OR e.at<=m.released_at)))
 ORDER BY e.id DESC LIMIT 100`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IncidentActivity{}
	for rows.Next() {
		var e IncidentActivity
		if err = rows.Scan(&e.ID, &e.IncidentID, &e.At, &e.Action, &e.Type, &e.ActorID, &e.MemberPriority); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	ids := []int64{}
	for _, e := range out {
		if e.ActorID > 0 {
			ids = append(ids, e.ActorID)
		}
	}
	names := r.actorNames(ctx, ids)
	for i := range out {
		out[i].ActorName = names[out[i].ActorID]
	}
	return out, nil
}

// Resolve current display names in one query. Deleted or missing users
// fall back to ID; never store profile data in audit snapshots.
func (r *Repository) actorNames(ctx context.Context, ids []int64) map[int64]string {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id,left(trim(username),64) FROM users WHERE deleted_at IS NULL AND id=ANY($1) AND username IS NOT NULL AND username !~ '[@＠]'`, pq.Array(ids))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if rows.Scan(&id, &name) == nil {
			out[id] = name
		}
	}
	return out
}
