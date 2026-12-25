package adminaccess

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDispatchReadRequiresExplicitGlobalGrant(t *testing.T) {
	const root = "/api/v1/plus/admin/dispatch/"
	grant := Policy{GlobalPermissions: []string{"dispatch.read"}}
	require.NoError(t, ValidatePolicy(grant))
	require.Error(t, ValidatePolicy(Policy{Rules: []Rule{{Permissions: grant.GlobalPermissions}}}))
	var prior Policy
	for _, p := range PermissionCatalog() {
		if p.ID == "dispatch.read" {
			continue
		}
		if p.Scope == "global" {
			prior.GlobalPermissions = append(prior.GlobalPermissions, p.ID)
		} else {
			prior.Rules = append(prior.Rules, Rule{Permissions: []string{p.ID}, AllGroups: true, AccountTypes: []string{"apikey"}})
		}
	}
	for _, name := range []string{"overview", "board", "incidents"} {
		path := root + name
		require.True(t, RouteAllowed(grant, "GET", path))
		for _, other := range []Policy{{}, prior, {FullAccess: true}, {FullAccess: true, GlobalPermissions: grant.GlobalPermissions}} {
			require.False(t, RouteAllowed(other, "GET", path), path)
		}
		for _, method := range []string{"PUT", "POST", "PATCH", "DELETE", "HEAD", "OPTIONS", "get"} {
			require.False(t, RouteAllowed(grant, method, path), method+" "+path)
		}
		for _, near := range []string{path + "/", path + "/:id", path + "-v2", "/api/v1/admin/dispatch/" + name, "/api/v1/admin/plus/admin/dispatch/" + name} {
			require.False(t, RouteAllowed(grant, "GET", near), near)
		}
	}
}

func TestDispatchReadIsIndependentOfAdminReports(t *testing.T) {
	for scope, paths := range map[string][]string{
		"dashboard.read":  {"/dashboard/stats", "/dashboard/snapshot-v2", "/dashboard/users-ranking", "/dashboard/trend", "/dashboard/models", "/dashboard/groups"},
		"ops.read":        {"/ops/dashboard/overview", "/ops/dashboard/snapshot-v2", "/ops/concurrency", "/ops/user-concurrency", "/ops/account-availability", "/ops/dashboard/error-trend"},
		"ops.errors.read": {"/ops/errors", "/ops/requests", "/ops/request-errors", "/ops/request-errors/:id/upstream-errors", "/ops/upstream-errors"},
		"ops.alerts.read": {"/ops/alert-events"},
	} {
		for _, path := range paths {
			for _, other := range []string{"dashboard.read", "ops.read", "ops.errors.read", "ops.alerts.read", "dispatch.read"} {
				p := Policy{GlobalPermissions: []string{other}}
				require.Equal(t, scope == other, RouteAllowed(p, "GET", "/api/v1/admin"+path), other+" "+path)
			}
		}
	}
	// Existing report batch POST grants must neither disappear nor transfer.
	for _, scope := range []string{"dispatch.read", "dashboard.read"} {
		p := Policy{GlobalPermissions: []string{scope}}
		require.Equal(t, scope == "dashboard.read", RouteAllowed(p, "POST", "/api/v1/admin/dashboard/users-usage"))
		require.False(t, RouteAllowed(p, "PUT", "/api/v1/admin/ops/errors/:id/resolve"))
	}
}
