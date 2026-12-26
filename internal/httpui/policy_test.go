// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.

package httpui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
)

// recordingMux remembers the patterns that RegisterRoutes really registers.
type recordingMux struct {
	*http.ServeMux
	patterns []string
}

func (m *recordingMux) Handle(pattern string, handler http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, handler)
}

func (m *recordingMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(handler))
}

// routeAccess has one letter for each of self, basic, operator and admin:
// y = all data, o = own data, n = denied. It repeats the policy table on
// purpose: a change of rights has to be made twice.
var routeAccess = map[string]string{
	"/api/action/move-query-rsg":        "nnyy",
	"/api/action/terminate-queries":     "ooyy",
	"/api/action/terminate-query":       "ooyy",
	"/api/action/terminate-session":     "nnyy",
	"/api/action/terminate-sessions":    "nnyy",
	"/api/alerts":                       "nyyy",
	"/api/alerts/ack":                   "nnyy",
	"/api/alerts/rules/delete":          "nnny",
	"/api/alerts/rules/mute":            "nnny",
	"/api/alerts/rules/preview":         "nnny",
	"/api/alerts/rules/save":            "nnny",
	"/api/alerts/test-notification":     "nnny",
	"/api/audit-log":                    "nnny",
	"/api/auth/login":                   "yyyy",
	"/api/auth/logout":                  "yyyy",
	"/api/auth/me":                      "yyyy",
	"/api/auth/oidc/callback/":          "yyyy",
	"/api/auth/oidc/login":              "yyyy",
	"/api/backups":                      "nyyy",
	"/api/backups/cleanup":              "nnny",
	"/api/backups/cleanup/preview":      "nnny",
	"/api/backups/detail":               "nyyy",
	"/api/backups/objects":              "nnny",
	"/api/backups/output":               "nnyy",
	"/api/backups/restore":              "nnny",
	"/api/backups/restore/preview":      "nnny",
	"/api/backups/run":                  "nnny",
	"/api/backups/run/preview":          "nnny",
	"/api/backups/schedules":            "nyyy",
	"/api/backups/schedules/delete":     "nnny",
	"/api/backups/schedules/preview":    "nnny",
	"/api/backups/schedules/save":       "nnny",
	"/api/cluster/failover-history":     "nyyy",
	"/api/cluster/health":               "nyyy",
	"/api/cluster/info":                 "nyyy",
	"/api/cluster/replication":          "nyyy",
	"/api/cluster/vacuum":               "nyyy",
	"/api/cluster/xid-age":              "nyyy",
	"/api/config-advisor":               "nyyy",
	"/api/config-advisor/os":            "nyyy",
	"/api/configuration":                "nyyy",
	"/api/configuration/hba":            "nnny",
	"/api/configuration/hba/match":      "nnny",
	"/api/configuration/hba/preview":    "nnny",
	"/api/configuration/hba/save":       "nnny",
	"/api/configuration/hba/standby":    "nnny",
	"/api/configuration/hba/version":    "nnny",
	"/api/configuration/hba/versions":   "nnny",
	"/api/databases":                    "nyyy",
	"/api/databases/table":              "nyyy",
	"/api/databases/tree":               "nyyy",
	"/api/events":                       "yyyy",
	"/api/errors":                       "oyyy",
	"/api/extensions":                   "nyyy",
	"/api/extensions/consistency-check": "nyyy",
	"/api/history/export":               "oyyy",
	"/api/history/queries":              "oyyy",
	"/api/history/query":                "oyyy",
	"/api/hosts/":                       "nyyy",
	"/api/hosts/running-queries":        "nyyy",
	"/api/locks":                        "nyyy",
	"/api/metrics/trends":               "nyyy",
	"/api/operations":                   "nyyy",
	"/api/operations/cancel":            "nnny",
	"/api/operations/detail":            "nyyy",
	"/api/operations/log":               "nnyy",
	"/api/probes":                       "nyyy",
	"/api/probes/delete":                "nnny",
	"/api/probes/history":               "nyyy",
	"/api/probes/save":                  "nnny",
	"/api/procfs/pid-proc-info":         "nyyy",
	"/api/pxf":                          "nyyy",
	"/api/queries":                      "oyyy",
	"/api/queries/export":               "oyyy",
	"/api/query/":                       "oyyy",
	"/api/recommendations":              "nyyy",
	"/api/recommendations/limits":       "nnny",
	"/api/recommendations/run":          "nnyy",
	"/api/recommendations/schedule":     "nnny",
	"/api/resource-manager":             "nyyy",
	"/api/roles":                        "nnny",
	"/api/session/":                     "oyyy",
	"/api/sessions":                     "oyyy",
	"/api/sessions/export":              "oyyy",
	"/api/settings":                     "nnny",
	"/api/sql/execute":                  "nyyy",
	"/api/sql/history":                  "nyyy",
	"/api/sql/meta":                     "nyyy",
	"/api/stats/sessions":               "oyyy",
	"/api/storage":                      "nyyy",
	"/api/workload/groups":              "nyyy",
	"/api/workload/groups/alter":        "nnny",
	"/api/workload/groups/assign-role":  "nnny",
	"/api/workload/groups/create":       "nnny",
	"/api/workload/groups/drop":         "nnny",
	"/api/workload/groups/history":      "nyyy",
	"/api/workload/groups/io":           "nyyy",
	"/api/workload/groups/preview":      "nnny",
	"/api/workload/assignment":          "nyyy",
	"/api/workload/assignment/check":    "nyyy",
	"/api/workload/assignment/save":     "nnny",
	"/api/tables/activity":              "nyyy",
	"/api/tables/growth":                "nyyy",
	"/api/tables/history":               "nyyy",
	"/api/usage":                        "nyyy",
	"/api/usage/export":                 "nyyy",
	"/api/usage/reports":                "nnny",
	"/api/usage/reports/delete":         "nnny",
	"/api/usage/reports/preview":        "nnny",
	"/api/usage/reports/save":           "nnny",
	"/api/usage/reports/send":           "nnny",
	"/api/workload/queues":              "nyyy",
	"/api/workload/rules":               "nyyy",
	"/api/workload/rules/delete":        "nnny",
	"/api/workload/rules/import":        "nnny",
	"/api/workload/rules/reorder":       "nnny",
	"/api/workload/rules/save":          "nnny",
	"/api/workload/rules/test":          "nnny",
}

func TestEveryRouteAgainstEveryRole(t *testing.T) {
	server := authTestServer(t, "")
	mux := &recordingMux{ServeMux: http.NewServeMux()}
	server.RegisterRoutes(mux)
	handler := server.authMiddleware(mux)

	registered := map[string]bool{}
	for _, pattern := range mux.patterns {
		if pattern == "/" {
			continue // the static files of the UI
		}
		require.True(t, strings.HasPrefix(pattern, "/api/"), pattern)
		registered[pattern] = true
		policy, ok := authn.LookupPolicy(pattern)
		require.True(t, ok, "%s has no access policy", pattern)
		want := routeAccess[pattern]
		require.Len(t, want, 4, "%s is not in routeAccess", pattern)

		for i, role := range []authn.Role{authn.RoleSelf, authn.RoleBasic, authn.RoleOperator, authn.RoleAdmin} {
			// Is the handler reached, and with which owner?
			reached, owner := false, ""
			probe := server.authMiddleware(server.guard(pattern, func(_ http.ResponseWriter, r *http.Request) {
				reached, owner = true, requestOwner(r)
			}))
			serveAs(t, server, probe, policy.Method, pattern, role)
			got := "n"
			if reached && owner == "" {
				got = "y"
			} else if reached {
				got = "o"
				assert.Equal(t, "bob", owner)
			}
			assert.Equal(t, want[i:i+1], got, "%s as %s", pattern, role)

			// The registered handler gives the same answer as the guard.
			if want[i] == 'n' {
				w := serveAs(t, server, handler, policy.Method, pattern, role)
				assert.Equal(t, http.StatusForbidden, w.Code, "%s as %s", pattern, role)
				assert.JSONEq(t, `{"error":"`+deniedText(policy.MinRole)+`"}`, w.Body.String(), "%s as %s", pattern, role)
			} else {
				w := serveAs(t, server, handler, policy.Method, pattern, role)
				assert.NotContains(t, w.Body.String(), deniedText(policy.MinRole), "%s as %s", pattern, role)
			}
		}
		if !policy.Public {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(policy.Method, pattern, nil))
			assert.Equal(t, http.StatusUnauthorized, w.Code, "%s without a session", pattern)
		}
	}
	for pattern := range authn.Policies() {
		if strings.HasPrefix(pattern, "/api/") {
			assert.True(t, registered[pattern], "%s has a policy but no route", pattern)
		}
	}
	for pattern := range routeAccess {
		assert.True(t, registered[pattern], "%s is not registered", pattern)
	}
}

func serveAs(t *testing.T, server *Server, handler http.Handler, method, path string, role authn.Role) *httptest.ResponseRecorder {
	t.Helper()
	token, err := server.authManager.Issue("bob", role)
	require.NoError(t, err)
	// The event stream runs until the client is gone.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest(method, path, strings.NewReader("{}")).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestRouteWithoutPolicyIsDenied(t *testing.T) {
	reached := false
	next := func(http.ResponseWriter, *http.Request) { reached = true }

	secured := authTestServer(t, "")
	w := serveAs(t, secured, secured.authMiddleware(secured.guard("/api/new", next)), http.MethodGet, "/api/new", authn.RoleAdmin)
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	newTestServer().guard("/api/new", next)(w, httptest.NewRequest(http.MethodGet, "/api/new", nil))
	assert.Equal(t, http.StatusForbidden, w.Code, "also without authentication")
	assert.False(t, reached)
}

func TestOwnAccessNeedsAUserName(t *testing.T) {
	server := authTestServer(t, "")
	r := httptest.NewRequest(http.MethodGet, "/api/queries", nil)
	r = r.WithContext(context.WithValue(r.Context(), authContextKey{}, &authn.Identity{Role: authn.RoleSelf}))
	w := httptest.NewRecorder()
	server.guard("/api/queries", func(http.ResponseWriter, *http.Request) { t.Error("reached") })(w, r)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
