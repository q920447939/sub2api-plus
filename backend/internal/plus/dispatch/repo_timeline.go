package dispatch

import (
	"context"
	"encoding/json"
	"time"

	"github.com/lib/pq"
)

// TimelineEntry 账号履历的一行
type TimelineEntry struct {
	ID        int64           `json:"id"`
	AccountID int64           `json:"account_id"`
	Model     string          `json:"model"`
	Kind      string          `json:"kind"`
	Summary   string          `json:"summary"`
	Detail    json.RawMessage `json:"detail"`
	At        time.Time       `json:"at"`
}

// TimelineFilter 查询条件；AccountID = 0 表示全部
type TimelineFilter struct {
	AccountID int64
	Kinds     []string
	Since     time.Time
	BeforeID  int64
	Limit     int
}

// TimelineStore 账号履历
type TimelineStore interface {
	AddTimeline(ctx context.Context, e TimelineEntry) error
	ListTimeline(ctx context.Context, f TimelineFilter) ([]TimelineEntry, error)
	PruneTimeline(ctx context.Context, before time.Time) error
}

var _ TimelineStore = (*Repository)(nil)

func (r *Repository) AddTimeline(ctx context.Context, e TimelineEntry) error {
	if len(e.Detail) == 0 {
		e.Detail = json.RawMessage(`{}`)
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO plus_dispatch_timeline (account_id, model, kind, summary, detail, at)
		VALUES ($1,$2,$3,$4,$5,$6)`, e.AccountID, e.Model, e.Kind, e.Summary, []byte(e.Detail), e.At)
	return err
}

func (r *Repository) ListTimeline(ctx context.Context, f TimelineFilter) ([]TimelineEntry, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	beforeID := f.BeforeID
	if beforeID < 0 {
		beforeID = 0
	}
	kinds := f.Kinds
	if kinds == nil {
		kinds = []string{}
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, account_id, model, kind, summary, detail, at FROM plus_dispatch_timeline
		WHERE ($1 = 0 OR account_id = $1)
		  AND (cardinality($2::text[]) = 0 OR kind = ANY($2::text[]))
		  AND at >= $3
		  AND ($4 = 0 OR id < $4)
		ORDER BY at DESC, id DESC LIMIT $5`, f.AccountID, pq.StringArray(kinds), f.Since, beforeID, f.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []TimelineEntry{}
	for rows.Next() {
		var (
			e      TimelineEntry
			detail []byte
		)
		if err := rows.Scan(&e.ID, &e.AccountID, &e.Model, &e.Kind, &e.Summary, &detail, &e.At); err != nil {
			return nil, err
		}
		e.Detail = detail
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *Repository) PruneTimeline(ctx context.Context, before time.Time) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_timeline WHERE at < $1`, before)
	return err
}
