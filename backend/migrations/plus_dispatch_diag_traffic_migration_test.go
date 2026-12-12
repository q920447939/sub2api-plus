package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlusDispatchDiagTrafficMigration279(t *testing.T) {
	content, err := FS.ReadFile("279_plus_dispatch_diag_traffic.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "ALTER TABLE plus_dispatch_traffic_hourly")
	for _, col := range []string{
		"tps_n",
		"client_errors",
		"client_limited",
		"attempt_errors",
		"attempt_limited",
		"auth_fail",
		"upstream_5xx",
		"timeout_fail",
		"no_account_fail",
	} {
		require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS "+col+" BIGINT NOT NULL DEFAULT 0")
	}
}
