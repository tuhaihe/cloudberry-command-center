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

package workload

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func settings(values map[string]int64) map[string]*int64 {
	result := make(map[string]*int64, len(values))
	for name, value := range values {
		result[name] = &value
	}
	return result
}

func testGroup(name string, cpu int64, roles ...GroupRole) *ResourceGroup {
	return &ResourceGroup{
		Name: name, Concurrency: 20, CPUMaxPercent: cpu, CPUWeight: 100, CPUSet: "-1", MemoryQuotaMB: -1,
		IOLimit: "-1", IOLimits: []IOLimit{}, Fingerprint: "fp-" + name, Roles: roles,
	}
}

func testGroupState() *GroupState {
	admin := testGroup(adminGroup, 10, GroupRole{Name: "gpadmin", Superuser: true})
	system := testGroup(systemGroup, 10)
	byDefault := testGroup(defaultGroup, 20, GroupRole{Name: `odd"role`})
	admin.BuiltIn, system.BuiltIn, byDefault.BuiltIn = true, true, true
	pinned := testGroup("pinned", -1)
	pinned.CPUSet = "0-3"
	busy := testGroup("busy", -1)
	busy.activeQueries = 2
	return &GroupState{MaxConnections: 100, IOLimitSupported: true, Tablespaces: []Tablespace{{1663, "pg_default"}, {17000, "odd-name"}}, Groups: []*ResourceGroup{
		admin, system, byDefault, pinned, busy,
		testGroup("etl", 40, GroupRole{Name: "loader"}), testGroup("empty", -1),
	}}
}

func TestPlanChangeStatements(t *testing.T) {
	for name, tc := range map[string]struct {
		change     GroupChange
		statements []string
		warning    string
	}{
		"create": {
			change:     GroupChange{Action: GroupCreate, Group: `we"ird; G`, Settings: settings(map[string]int64{"concurrency": 5, "cpu_max_percent": 20})},
			statements: []string{`CREATE RESOURCE GROUP "we""ird; G" WITH (concurrency=5, cpu_max_percent=20)`},
		},
		"alter runs one statement per changed setting": {
			change: GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl",
				Settings: settings(map[string]int64{"min_cost": 7, "concurrency": 5, "cpu_max_percent": 40, "memory_quota": -1})},
			statements: []string{`ALTER RESOURCE GROUP "etl" SET concurrency 5`, `ALTER RESOURCE GROUP "etl" SET min_cost 7`},
		},
		"CPU sum over 100": {
			change:     GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl", Settings: settings(map[string]int64{"cpu_max_percent": 61})},
			statements: []string{`ALTER RESOURCE GROUP "etl" SET cpu_max_percent 61`},
			warning:    "adds up to 101%",
		},
		"CPU sum of 100": {
			change:     GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl", Settings: settings(map[string]int64{"cpu_max_percent": 60})},
			statements: []string{`ALTER RESOURCE GROUP "etl" SET cpu_max_percent 60`},
		},
		"concurrency 0": {
			change:     GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl", Settings: settings(map[string]int64{"concurrency": 0})},
			statements: []string{`ALTER RESOURCE GROUP "etl" SET concurrency 0`},
			warning:    "waits until the value is raised",
		},
		"cpuset group, other setting": {
			change: GroupChange{Action: GroupAlter, Group: "pinned", Fingerprint: "fp-pinned",
				Settings: settings(map[string]int64{"cpu_max_percent": -1, "cpu_weight": 200})},
			statements: []string{`ALTER RESOURCE GROUP "pinned" SET cpu_weight 200`},
		},
		"drop": {
			change:     GroupChange{Action: GroupDrop, Group: "empty", Fingerprint: "fp-empty"},
			statements: []string{`DROP RESOURCE GROUP "empty"`},
		},
		"assign role": {
			change:     GroupChange{Action: GroupAssignRole, Group: "etl", Role: `odd"role`, CurrentGroup: defaultGroup},
			statements: []string{`ALTER ROLE "odd""role" RESOURCE GROUP "etl"`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := planChange(testGroupState(), tc.change)
			require.NoError(t, err)
			assert.Equal(t, tc.statements, plan.Statements)
			if tc.warning == "" {
				assert.Empty(t, plan.Warnings)
			} else {
				require.Len(t, plan.Warnings, 1)
				assert.Contains(t, plan.Warnings[0], tc.warning)
			}
		})
	}
}

func TestPlanChangeRefused(t *testing.T) {
	create := func(name string, values map[string]*int64) GroupChange {
		return GroupChange{Action: GroupCreate, Group: name, Settings: values}
	}
	alter := func(name, setting string, value int64) GroupChange {
		return GroupChange{Action: GroupAlter, Group: name, Fingerprint: "fp-" + name, Settings: settings(map[string]int64{setting: value})}
	}
	drop := func(name string) GroupChange {
		return GroupChange{Action: GroupDrop, Group: name, Fingerprint: "fp-" + name}
	}
	assign := func(role, from, to string) GroupChange {
		return GroupChange{Action: GroupAssignRole, Group: to, Role: role, CurrentGroup: from}
	}
	cpu := settings(map[string]int64{"cpu_max_percent": 10})
	for name, tc := range map[string]struct {
		change GroupChange
		err    error
		text   string
	}{
		"no name":               {create("", cpu), ErrGroupChangeInvalid, "group is required"},
		"reserved name":         {create("none", cpu), ErrGroupChangeInvalid, "reserved"},
		"long name":             {create(strings.Repeat("é", 32), cpu), ErrGroupChangeInvalid, "63 bytes"},
		"zero byte":             {create("a\x00b", cpu), ErrGroupChangeInvalid, "zero byte"},
		"existing name":         {create("etl", cpu), ErrGroupChangeInvalid, "already exists"},
		"null":                  {create("new", map[string]*int64{"cpu_max_percent": nil}), ErrGroupChangeInvalid, "must be a number"},
		"no CPU limit":          {create("new", settings(map[string]int64{"concurrency": 1})), ErrGroupChangeInvalid, "cpu_max_percent is required"},
		"unknown setting":       {alter("etl", "io_limit", 1), ErrGroupChangeInvalid, "settings can only have"},
		"concurrency too high":  {alter("etl", "concurrency", 101), ErrGroupChangeInvalid, "between 0 and 100"},
		"concurrency unlimited": {alter("etl", "concurrency", -1), ErrGroupChangeInvalid, "between 0 and 100"},
		"CPU 0":                 {alter("etl", "cpu_max_percent", 0), ErrGroupChangeInvalid, "or -1 for no limit"},
		"CPU 101":               {alter("etl", "cpu_max_percent", 101), ErrGroupChangeInvalid, "between 1 and 100"},
		"weight 501":            {alter("etl", "cpu_weight", 501), ErrGroupChangeInvalid, "between 1 and 500"},
		"nothing to change":     {alter("etl", "concurrency", 20), ErrGroupChangeInvalid, "nothing to change"},
		"admin concurrency 0":   {alter(adminGroup, "concurrency", 0), ErrGroupChangeInvalid, "at least 1"},
		"system group":          {alter(systemGroup, "concurrency", 5), ErrGroupChangeInvalid, "reserved for the database"},
		"CPU limit with cpuset": {alter("pinned", "cpu_max_percent", 10), ErrGroupChangeInvalid, "would remove it"},
		"unknown group":         {alter("gone", "concurrency", 5), ErrGroupNotFound, "gone"},
		"changed group": {GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "old",
			Settings: settings(map[string]int64{"concurrency": 5})}, ErrGroupChangeConflict, "someone else"},
		"no fingerprint":    {GroupChange{Action: GroupDrop, Group: "empty"}, ErrGroupChangeInvalid, "fingerprint is required"},
		"drop built-in":     {drop(defaultGroup), ErrGroupChangeInvalid, "built-in"},
		"drop with roles":   {drop("etl"), ErrGroupChangeInvalid, "1 role(s)"},
		"drop while in use": {drop("busy"), ErrGroupChangeInvalid, "2 session(s)"},
		"superuser":         {assign("gpadmin", adminGroup, "etl"), ErrGroupChangeInvalid, "superuser"},
		"to admin_group":    {assign("loader", "etl", adminGroup), ErrGroupChangeInvalid, "only superusers"},
		"to system_group":   {assign("loader", "etl", systemGroup), ErrGroupChangeInvalid, "reserved"},
		"same group":        {assign("loader", "etl", "etl"), ErrGroupChangeInvalid, "already in"},
		"unknown role":      {assign("nobody", "etl", "empty"), ErrGroupNotFound, "nobody"},
		"role moved":        {assign("loader", "empty", defaultGroup), ErrGroupChangeConflict, `now in group "etl"`},
		"no current group":  {assign("loader", "", defaultGroup), ErrGroupChangeInvalid, "currentGroup is required"},
		"unknown action":    {GroupChange{Action: "rename", Group: "etl"}, ErrGroupChangeInvalid, "unknown action"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := planChange(testGroupState(), tc.change)
			require.ErrorIs(t, err, tc.err)
			assert.Contains(t, err.Error(), tc.text)
		})
	}
}

func TestFingerprintCoversEverySetting(t *testing.T) {
	seen := map[string]bool{testGroup("etl", 40).fingerprint(nil): true}
	for _, change := range []func(g *ResourceGroup){
		func(g *ResourceGroup) { g.OID++ },
		func(g *ResourceGroup) { g.Name = "x" },
		func(g *ResourceGroup) { g.Concurrency++ },
		func(g *ResourceGroup) { g.CPUMaxPercent++ },
		func(g *ResourceGroup) { g.CPUWeight++ },
		func(g *ResourceGroup) { g.CPUSet = "1" },
		func(g *ResourceGroup) { g.MemoryQuotaMB++ },
		func(g *ResourceGroup) { g.MinCost++ },
		func(g *ResourceGroup) { g.IOLimit = "x" },
	} {
		group := testGroup("etl", 40)
		change(group)
		seen[group.fingerprint(nil)] = true
	}
	seen[testGroup("etl", 40).fingerprint([]Tablespace{{OID: 1, Name: "a"}})] = true
	seen[testGroup("etl", 40).fingerprint([]Tablespace{{OID: 2, Name: "a"}})] = true
	assert.Len(t, seen, 12)
}

// fakeGroupDB fails the statement with number failAt, counted from 1.
type fakeGroupDB struct {
	executed []string
	failAt   int
	err      error
	stateErr error
}

func (f *fakeGroupDB) state(context.Context) (*GroupState, error) {
	if f.stateErr != nil && len(f.executed) > 0 {
		return nil, f.stateErr
	}
	return testGroupState(), nil
}

func (f *fakeGroupDB) exec(ctx context.Context, sql string) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	f.executed = append(f.executed, sql)
	if len(f.executed) == f.failAt {
		return nil, f.err
	}
	return []string{"a warning"}, nil
}

func (f *fakeGroupDB) close() {}

func TestApply(t *testing.T) {
	refused := &pgconn.PgError{Code: "42501", Message: "permission denied"}
	for name, tc := range map[string]struct {
		db       fakeGroupDB
		outcome  string
		statuses []string
	}{
		"all applied":          {fakeGroupDB{}, "applied", []string{"applied", "applied", "applied"}},
		"first fails":          {fakeGroupDB{failAt: 1, err: refused}, "failed", []string{"failed", "not_run", "not_run"}},
		"second fails":         {fakeGroupDB{failAt: 2, err: refused}, "partial", []string{"applied", "failed", "not_run"}},
		"connection breaks":    {fakeGroupDB{failAt: 2, err: io.ErrUnexpectedEOF}, "unknown", []string{"applied", "unknown", "not_run"}},
		"server shuts down":    {fakeGroupDB{failAt: 1, err: &pgconn.PgError{Code: "57P01"}}, "unknown", []string{"unknown", "not_run", "not_run"}},
		"statement times out":  {fakeGroupDB{failAt: 1, err: &pgconn.PgError{Code: "57014"}}, "failed", []string{"failed", "not_run", "not_run"}},
		"cannot be read again": {fakeGroupDB{stateErr: errors.New("down")}, "applied", []string{"applied", "applied", "applied"}},
	} {
		t.Run(name, func(t *testing.T) {
			db := &tc.db
			service := &GroupService{open: func(context.Context) (groupDB, error) { return db, nil }}
			// A browser that has gone away does not stop the change.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			result, err := service.Apply(ctx, GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl",
				Settings: settings(map[string]int64{"concurrency": 5, "cpu_weight": 200, "min_cost": 10})})
			require.NoError(t, err)
			assert.Equal(t, tc.outcome, result.Outcome)
			statuses := make([]string, len(result.Results))
			for i, item := range result.Results {
				statuses[i] = item.Status
				assert.Equal(t, item.Status == "failed" || item.Status == "unknown", item.Error != "")
				assert.Equal(t, item.Status == "applied", len(item.Warnings) > 0)
			}
			assert.Equal(t, tc.statuses, statuses)
			if db.stateErr != nil {
				assert.Equal(t, "down", result.ReadError)
				assert.Nil(t, result.Group)
			} else {
				assert.Equal(t, "etl", result.Group.Name)
			}
		})
	}
}

func TestApplyNeedsConfirmation(t *testing.T) {
	db := &fakeGroupDB{}
	service := &GroupService{open: func(context.Context) (groupDB, error) { return db, nil }}
	change := GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl", Settings: settings(map[string]int64{"cpu_max_percent": 90})}
	_, err := service.Apply(context.Background(), change)
	require.ErrorIs(t, err, ErrGroupChangeConflict)
	assert.Empty(t, db.executed)

	change.ConfirmedWarnings = []string{"another warning"}
	_, err = service.Apply(context.Background(), change)
	require.ErrorIs(t, err, ErrGroupChangeConflict)
	assert.Empty(t, db.executed)

	plan, err := planChange(testGroupState(), change)
	require.NoError(t, err)
	change.ConfirmedWarnings = plan.Warnings
	result, err := service.Apply(context.Background(), change)
	require.NoError(t, err)
	assert.Equal(t, "applied", result.Outcome)
}

func TestIOLimit(t *testing.T) {
	number := func(v int64) *int64 { return &v }
	state := testGroupState()
	const stored = "1663:rbps=max,wbps=50,riops=max,wiops=max;17000:rbps=max,wbps=max,riops=100,wiops=max"
	limits, err := parseIOLimit(stored, state.Tablespaces)
	require.NoError(t, err)
	assert.Equal(t, []IOLimit{{Tablespace: "pg_default", WriteMBps: number(50)}, {Tablespace: "odd-name", ReadIOPS: number(100)}}, limits)
	for _, bad := range []string{"1663:rbps=x", "1663:other=1", "nonsense"} {
		_, err := parseIOLimit(bad, state.Tablespaces)
		assert.Error(t, err, bad)
	}

	etl := state.group("etl")
	change := GroupChange{Action: GroupAlter, Group: "etl", Fingerprint: "fp-etl", Settings: settings(map[string]int64{"concurrency": 5}), IOLimits: &limits}
	plan, err := planChange(state, change)
	require.NoError(t, err)
	assert.Equal(t, []string{
		`ALTER RESOURCE GROUP "etl" SET io_limit 'pg_default:wbps=50;17000:riops=100'`, `ALTER RESOURCE GROUP "etl" SET concurrency 5`,
	}, plan.Statements)

	etl.IOLimit, etl.IOLimits = stored, limits
	plan, err = planChange(state, change)
	require.NoError(t, err)
	assert.Len(t, plan.Statements, 1, "the same limits are no change")

	change.IOLimits = &[]IOLimit{}
	plan, err = planChange(state, change)
	require.NoError(t, err)
	assert.Equal(t, `ALTER RESOURCE GROUP "etl" SET io_limit '-1'`, plan.Statements[0])

	for name, refused := range map[string][]IOLimit{
		"does not exist":     {{Tablespace: "x'; DROP", ReadMBps: number(5)}},
		"two I/O limits":     {limits[0], limits[0]},
		"cannot be combined": {limits[0], {Tablespace: "*", ReadMBps: number(5)}},
		"has no I/O limit":   {{Tablespace: "pg_default"}},
		"between 2 and":      {{Tablespace: "pg_default", ReadMBps: number(1)}},
		"and 4294967295":     {{Tablespace: "pg_default", WriteIOPS: number(4294967296)}},
		"and 17592186044415": {{Tablespace: "pg_default", ReadMBps: number(17592186044416)}},
	} {
		change.IOLimits = &refused
		_, err := planChange(state, change)
		require.ErrorIs(t, err, ErrGroupChangeInvalid, name)
		assert.Contains(t, err.Error(), name)
	}

	change.IOLimits = &[]IOLimit{{Tablespace: "*", ReadMBps: number(5)}}
	state.IOLimitSupported = false
	_, err = planChange(state, change)
	assert.ErrorContains(t, err, "group-v2")
	etl.IOLimits = nil
	_, err = planChange(state, change)
	assert.ErrorContains(t, err, "not understood")
}
