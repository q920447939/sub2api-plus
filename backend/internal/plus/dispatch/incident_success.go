package dispatch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// On the request path retain only the established credential fingerprint,
// never an Account, secret or error message. Queue pressure can delay
// verification but must not block forwarding or manufacture a recovery.
type usageProof struct {
	ID int64     `json:"account_id"`
	FP string    `json:"fp"`
	At time.Time `json:"started_at"`
}
type incidentSuccesses chan usageProof

func newIncidentSuccesses() incidentSuccesses { return make(chan usageProof, 4096) }

// Keep the incident identity independent of the scheduling key. Compare
// the same digest in the directory and again at flush: stale cached
// credentials must not evict a valid success from the same account.
const incidentIdentitySQL = `CASE WHEN a.type IN ('oauth','setup-token','apikey','upstream') THEN
 coalesce(encode(sha256(convert_to(a.id::text || '|' || a.type || '|' || a.platform || '|' ||
    coalesce(a.credentials->>'base_url','') || '|' ||
    encode(sha256(convert_to(nullif(a.credentials->>(CASE WHEN a.type IN ('oauth','setup-token')
    THEN 'access_token' ELSE 'api_key' END),''),'UTF8')),'hex'),'UTF8')),'hex'),'')
 ELSE '' END`

func incidentIdentity(a *service.Account) string {
	field := "api_key"
	if a.Type == service.AccountTypeOAuth || a.Type == service.AccountTypeSetupToken {
		field = "access_token"
	} else if !directTypes[a.Type] {
		return ""
	}
	token := a.GetCredential(field)
	if token == "" {
		return ""
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{itoa(a.ID), a.Type, a.Platform, a.GetCredential("base_url"), digest}, "|"))))
}

// Called only after the service has matched the completed HTTP exchange to
// the account used for settlement. A slot release/OK state is not a proof.
func (q incidentSuccesses) record(a *service.Account, started time.Time) {
	if a == nil || a.IsShadow() || started.IsZero() || started.After(time.Now()) || a.ID <= 0 {
		return
	}
	fp := incidentIdentity(a)
	if fp == "" {
		return
	}
	p := usageProof{a.ID, fp, started}
	select {
	case q <- p:
	default:
	}
}
func (q incidentSuccesses) flushLoop(ctx context.Context, db *sql.DB) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	latest := map[string]usageProof{}
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-q:
			if p.At.After(latest[p.FP].At) && (len(latest) < cap(q) || latest[p.FP].ID != 0) {
				latest[p.FP] = p
			}
		case <-tick.C:
			if len(latest) == 0 {
				continue
			}
			child, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := flushProofs(child, db, latest)
			cancel()
			if err == nil {
				clear(latest)
			} else {
				// DB errors can include bound values. Never log proof contents.
				log.Printf("[dispatch.incidents] failed to persist usage proof (%T)", err)
			}
		}
	}
}
func flushProofs(ctx context.Context, db *sql.DB, latest map[string]usageProof) error {
	rows := make([]usageProof, 0, len(latest))
	for _, p := range latest {
		rows = append(rows, p)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO plus_dispatch_incident_success AS s(account_id,fp,started_at)
 SELECT u.account_id,u.fp,u.started_at FROM jsonb_to_recordset($1::jsonb) AS u(account_id bigint,fp text,started_at timestamptz)
 JOIN accounts a ON a.id=u.account_id AND a.deleted_at IS NULL
 LEFT JOIN plus_dispatch_incident_epoch e ON e.account_id=a.id
 WHERE u.fp<>'' AND u.fp=`+incidentIdentitySQL+` AND (e.changed_at IS NULL OR u.started_at>e.changed_at)
 ORDER BY u.account_id
 ON CONFLICT(account_id) DO UPDATE SET fp=excluded.fp,started_at=excluded.started_at
 WHERE s.started_at<excluded.started_at`, string(data))
	return err
}

type credentialFacts struct {
	fp, successFP    string
	changed, success time.Time
}

func (r *Repository) credentialFacts(ctx context.Context, at time.Time) (map[int64]credentialFacts, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id,coalesce(f.fp,''),coalesce(s.fp,''),
 coalesce(e.changed_at,f.changed_at),s.started_at
 FROM plus_dispatch_account_fp f FULL JOIN plus_dispatch_incident_success s USING(account_id)
 FULL JOIN plus_dispatch_incident_epoch e USING(account_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]credentialFacts{}
	for rows.Next() {
		var id int64
		var c credentialFacts
		var changed, success sql.NullTime
		if err = rows.Scan(&id, &c.fp, &c.successFP, &changed, &success); err != nil {
			return nil, err
		}
		c.changed = changed.Time
		if success.Valid && success.Time.After(c.changed) && !success.Time.After(at) && at.Sub(success.Time) <= 15*time.Minute {
			c.success = success.Time
		}
		out[id] = c
	}
	return out, rows.Err()
}
