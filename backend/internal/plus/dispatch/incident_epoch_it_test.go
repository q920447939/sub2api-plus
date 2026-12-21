//go:build integration

package dispatch

import (
	"fmt"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// The disposable test cluster can create a transaction-local fixture role.
// Production token refreshers should only need access to accounts.
func TestIncidentRotationRestrictedWriter(t *testing.T) {
	db := incidentDB(t)
	tx, err := db.Begin()
	require.NoError(t, err)
	defer tx.Rollback() // includes the temporary role and all grants

	var schema string
	var canSwitch bool
	require.NoError(t, tx.QueryRow(`SELECT current_schema(), rolsuper FROM pg_roles WHERE rolname=current_user`).Scan(&schema, &canSwitch))
	if !canSwitch {
		t.Skip("role-switch test requires a disposable PostgreSQL superuser")
	}
	exec := func(q string) {
		t.Helper()
		_, err := tx.Exec(q)
		require.NoError(t, err)
	}
	writer := pq.QuoteIdentifier(fmt.Sprintf("incident_writer_%d", time.Now().UnixNano()))
	exec("CREATE ROLE " + writer + " NOLOGIN")
	exec("GRANT USAGE ON SCHEMA " + pq.QuoteIdentifier(schema) + " TO " + writer)
	exec("GRANT SELECT (id), UPDATE (credentials) ON accounts TO " + writer)
	exec(`INSERT INTO accounts(id, type, credentials) VALUES (1,'apikey','{}'),(2,'oauth','{}')`)
	exec("SET LOCAL ROLE " + writer)
	exec(`UPDATE accounts SET credentials='{"api_key":"test-A"}' WHERE id=1`)
	exec(`UPDATE accounts SET credentials='{"access_token":"test-B","refresh_token":"test-C"}' WHERE id=2`)

	var directWrite, attachTrigger bool
	require.NoError(t, tx.QueryRow(`SELECT has_table_privilege('plus_dispatch_incident_epoch','INSERT,UPDATE,DELETE'),
        has_function_privilege('plus_dispatch_note_incident_epoch()','EXECUTE')`).Scan(&directWrite, &attachTrigger))
	require.False(t, directWrite)
	require.False(t, attachTrigger)
	exec("RESET ROLE")
	var rows int
	require.NoError(t, tx.QueryRow("SELECT count(*) FROM plus_dispatch_incident_epoch WHERE account_id IN (1,2)").Scan(&rows))
	require.Equal(t, 2, rows)
	epoch := func() time.Time {
		t.Helper()
		var at time.Time
		require.NoError(t, tx.QueryRow("SELECT changed_at FROM plus_dispatch_incident_epoch WHERE account_id=2").Scan(&at))
		return at
	}
	first := epoch()
	exec("SAVEPOINT rotate")
	exec("SET LOCAL ROLE " + writer)
	exec(`UPDATE accounts SET credentials='{"access_token":"test-D"}' WHERE id=2`)
	exec("RESET ROLE")
	require.True(t, epoch().After(first), "rotation must advance an existing epoch")
	exec("ROLLBACK TO SAVEPOINT rotate")
	require.Equal(t, first, epoch(), "the epoch must roll back with the account update")
}
