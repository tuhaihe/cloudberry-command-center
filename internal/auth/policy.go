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

package auth

import (
	"maps"
	"net/http"
	"slices"
)

// Policy says who may use an HTTP route.
type Policy struct {
	// Method is the only method the route accepts.
	Method string

	// MinRole is the lowest role that may use the route without a restriction.
	MinRole Role

	// Own lists lower roles that may use the route for their own sessions and
	// queries only. The handler has to apply the restriction.
	Own []Role

	// Public routes need no login.
	Public bool
}

// Access is what a role may do on a route.
type Access int

const (
	AccessDenied Access = iota
	AccessOwn           // only the user's own sessions and queries
	AccessFull
)

// Access returns the access of role. An unknown role has none.
func (p Policy) Access(role Role) Access {
	switch {
	case role.atLeast(p.MinRole):
		return AccessFull
	case role.Valid() && slices.Contains(p.Own, role):
		return AccessOwn
	default:
		return AccessDenied
	}
}

var (
	public = func(method string) Policy { return Policy{Method: method, Public: true} }

	// everyRole is only for a route that returns no data of the cluster or of
	// other users.
	everyRole = Policy{Method: http.MethodGet, MinRole: RoleSelf}

	ownOrAll  = Policy{Method: http.MethodGet, MinRole: RoleBasic, Own: []Role{RoleSelf}}
	readAll   = Policy{Method: http.MethodGet, MinRole: RoleBasic}
	readAdmin = Policy{Method: http.MethodGet, MinRole: RoleAdmin}

	cancelOwn = Policy{Method: http.MethodPost, MinRole: RoleOperator, Own: []Role{RoleSelf, RoleBasic}}
	operate   = Policy{Method: http.MethodPost, MinRole: RoleOperator}

	administer = Policy{Method: http.MethodPost, MinRole: RoleAdmin}
)

// policies is the access policy of every /api/ and /csv/ route, by the pattern
// it is registered with. A route that is not here is denied to everyone.
//
// Before you give RoleSelf access to a route, check every field of the
// response, and the error texts, for data of other users.
var policies = map[string]Policy{
	"/api/auth/login":  public(http.MethodPost),
	"/api/auth/logout": public(http.MethodPost),
	"/api/auth/me":     public(http.MethodGet),

	"/api/auth/oidc/login":     public(http.MethodGet),
	"/api/auth/oidc/callback/": public(http.MethodGet),

	// The stream has only the time of each snapshot.
	"/api/events": everyRole,

	"/api/sessions":        ownOrAll,
	"/api/sessions/export": ownOrAll,
	"/api/session/":        ownOrAll,
	"/api/stats/sessions":  ownOrAll,
	"/api/queries":         ownOrAll,
	"/api/queries/export":  ownOrAll,
	"/api/query/":          ownOrAll, // also replay and running-metrics
	"/api/history/queries": ownOrAll,
	"/api/history/query":   ownOrAll,
	"/api/history/export":  ownOrAll,
	"/api/errors":          ownOrAll,

	"/api/action/terminate-query":   cancelOwn,
	"/api/action/terminate-queries": cancelOwn,

	"/api/alerts":                       readAll,
	"/api/backups":                      readAll,
	"/api/backups/detail":               readAll,
	"/api/backups/schedules":            readAll,
	"/api/cluster/failover-history":     readAll,
	"/api/cluster/health":               readAll,
	"/api/cluster/info":                 readAll,
	"/api/cluster/replication":          readAll,
	"/api/cluster/vacuum":               readAll,
	"/api/cluster/xid-age":              readAll,
	"/api/config-advisor":               readAll,
	"/api/config-advisor/os":            readAll,
	"/api/configuration":                readAll,
	"/api/databases":                    readAll,
	"/api/databases/table":              readAll,
	"/api/databases/tree":               readAll,
	"/api/extensions":                   readAll,
	"/api/extensions/consistency-check": readAll,
	"/api/hosts/":                       readAll,
	"/api/hosts/running-queries":        readAll,
	"/api/locks":                        readAll,
	"/api/metrics/trends":               readAll,
	"/api/probes":                       readAll,
	"/api/probes/history":               readAll,
	"/api/procfs/pid-proc-info":         readAll,
	"/api/operations":                   readAll,
	"/api/operations/detail":            readAll,
	"/api/pxf":                          readAll,
	"/api/recommendations":              readAll,
	"/api/resource-manager":             readAll,
	"/api/storage":                      readAll,
	"/api/workload/groups":              readAll,
	"/api/workload/groups/history":      readAll,
	"/api/workload/groups/io":           readAll,
	"/api/workload/assignment":          readAll,
	"/api/workload/assignment/check":    readAll,
	"/api/tables/activity":              readAll,
	"/api/tables/growth":                readAll,
	"/api/tables/history":               readAll,
	"/api/usage":                        readAll,
	"/api/usage/export":                 readAll,
	"/api/workload/queues":              readAll,
	"/api/workload/rules":               readAll,

	// The SQL editor also checks sql_editor.allowed_roles and write_roles. It
	// runs statements as the service account, so RoleSelf must never use it.
	"/api/sql/meta":    readAll,
	"/api/sql/history": readAll,
	"/api/sql/execute": {Method: http.MethodPost, MinRole: RoleBasic},

	"/api/action/move-query-rsg":     operate,
	"/api/action/terminate-session":  operate,
	"/api/action/terminate-sessions": operate,
	"/api/alerts/ack":                operate,
	"/api/recommendations/run":       operate,

	// The output has names of hosts and tables.
	"/api/operations/log":    {Method: http.MethodGet, MinRole: RoleOperator},
	"/api/operations/cancel": administer,

	"/api/backups/output":            {Method: http.MethodGet, MinRole: RoleOperator},
	"/api/backups/objects":           readAdmin,
	"/api/backups/run":               administer,
	"/api/backups/run/preview":       administer,
	"/api/backups/restore":           administer,
	"/api/backups/restore/preview":   administer,
	"/api/backups/cleanup":           administer,
	"/api/backups/cleanup/preview":   administer,
	"/api/backups/schedules/save":    administer,
	"/api/backups/schedules/delete":  administer,
	"/api/backups/schedules/preview": administer,

	"/api/alerts/rules/delete":      administer,
	"/api/alerts/rules/mute":        administer,
	"/api/alerts/rules/preview":     readAdmin,
	"/api/alerts/rules/save":        administer,
	"/api/alerts/test-notification": administer,
	"/api/recommendations/limits":   administer,
	"/api/probes/save":              {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/probes/delete":            {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/recommendations/schedule": {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/audit-log":                readAdmin,

	// The file says who may connect from where.
	"/api/configuration/hba":          readAdmin,
	"/api/configuration/hba/match":    {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/configuration/hba/preview":  {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/configuration/hba/save":     {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/configuration/hba/standby":  readAdmin,
	"/api/configuration/hba/version":  readAdmin,
	"/api/configuration/hba/versions": readAdmin,

	"/api/roles":                       readAdmin,
	"/api/settings":                    readAdmin,
	"/api/workload/groups/preview":     administer,
	"/api/workload/groups/create":      administer,
	"/api/workload/groups/alter":       administer,
	"/api/workload/groups/drop":        administer,
	"/api/workload/groups/assign-role": administer,
	"/api/workload/rules/delete":       administer,
	"/api/workload/rules/import":       administer,
	"/api/workload/rules/reorder":      administer,
	"/api/workload/rules/save":         administer,
	"/api/workload/rules/test":         administer,
	"/api/workload/assignment/save":    {Method: http.MethodPost, MinRole: RoleAdmin},
	"/api/usage/reports":               readAdmin,
	"/api/usage/reports/delete":        administer,
	"/api/usage/reports/preview":       administer,
	"/api/usage/reports/save":          administer,
	"/api/usage/reports/send":          administer,

	"/csv/extensions":          readAll,
	"/csv/queries":             readAll,
	"/csv/query":               readAll,
	"/csv/session":             readAll,
	"/csv/sessions":            readAll,
	"/csv/total_sessions_stat": readAll,
}

// LookupPolicy returns the policy of the route registered with pattern. No
// policy means that the route must be denied.
func LookupPolicy(pattern string) (Policy, bool) {
	policy, ok := policies[pattern]
	return policy, ok
}

// Policies returns a copy of the whole table.
func Policies() map[string]Policy {
	return maps.Clone(policies)
}
