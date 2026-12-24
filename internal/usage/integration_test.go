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

// The test drops the cloudberry_command_center database, so use a throwaway
// server, see internal/sink/clickhouse/integration_test.go.

//go:build integration

package usage

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

// archived is one generated row and what it must count for.
type archived struct {
	at      time.Time // the time that decides the day
	cluster string
	names   map[GroupBy]*string
	want    Metrics
	values  []any
}

const archivedColumns = `cluster_id, hostname, sess_id, tm_id, ccnt, query_id, plan_id, user_name, database_name, rsgname,
 stat_kind, query_status, start_time, end_time, collect_time, calls, total_time, total_running_seconds,
 total_readbytes, total_writebytes, total_spill_totalbytes, agg_key, application_name, usage_statements, usage_run_seconds,
 usage_queue_seconds, usage_errors, usage_canceled, usage_cpu_seconds, usage_read_bytes, usage_write_bytes, usage_spill_bytes`

func generate(rnd *rand.Rand, from, to time.Time, count int) []archived {
	pick := func(names ...string) string { return names[rnd.Intn(len(names))] }
	rows := make([]archived, 0, count)
	for i := range count {
		user, database, group, app := pick("alice", "bob", "carol", "dave"), pick("sales", "hr"), pick("etl", "bi", ""), pick("tool", "", "psql")
		row := archived{
			cluster: pick("mine", "mine", "mine", "other"),
			names:   map[GroupBy]*string{ByRole: &user, ByDatabase: &database, ByResourceGroup: &group, ByApplication: &app},
		}
		if group == "" {
			row.names[ByResourceGroup] = nil
		}
		// Many rows are close to the bounds of a day.
		at := from.Add(time.Duration(rnd.Int63n(int64(to.Sub(from)/time.Second))) * time.Second)
		if rnd.Intn(3) == 0 {
			at = at.Truncate(time.Hour).Add(time.Duration(rnd.Intn(3)-1) * time.Second)
		}
		aggregated, legacy := rnd.Intn(2) == 0, rnd.Intn(4) == 0
		kind, status, start, collect, calls := "SK_PRECISE", pick("QUERY_STATUS_DONE", "QUERY_STATUS_ERROR", "QUERY_STATUS_CANCELED"), at.Add(-90*time.Second), at, int64(1)
		if aggregated {
			at = at.Truncate(10 * time.Minute)
			kind, status, start, collect, calls = "SK_AGGREGATED", "QUERY_STATUS_DONE", at, at.Add(10*time.Minute), int64(1+rnd.Intn(5))
		}
		row.at = at
		row.want = Metrics{
			Queries: uint64(calls), RunSeconds: 90, QueueSeconds: float64(rnd.Intn(3)), CPUSeconds: float64(rnd.Intn(100)),
			ReadBytes: uint64(rnd.Intn(1000)), WriteBytes: uint64(rnd.Intn(1000)), SpillBytes: uint64(rnd.Intn(1000)),
		}
		switch status {
		case "QUERY_STATUS_ERROR":
			row.want.Errors = 1
		case "QUERY_STATUS_CANCELED":
			row.want.Canceled = 1
		}
		w := &row.want
		row.values = []any{
			row.cluster, "host", uint64(i), uint64(1), uint64(1), uint64(7), uint64(8), user, database, group,
			kind, status, start, collect, collect, calls, w.RunSeconds * 1e9, w.CPUSeconds,
			w.ReadBytes, w.WriteBytes, w.SpillBytes, uint64(0),
		}
		if legacy {
			row.names[ByApplication] = nil
			w.QueueSeconds = 0
			row.values = append(row.values, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		} else {
			// The old columns must not count when the new ones are there.
			row.values[17] = 1e6
			row.values = append(row.values, app, w.Queries, w.RunSeconds, w.QueueSeconds, w.Errors, w.Canceled,
				w.CPUSeconds, w.ReadBytes, w.WriteBytes, w.SpillBytes)
		}
		rows = append(rows, row)
	}
	return rows
}

func TestReportAgainstIndependentSums(t *testing.T) {
	addr := os.Getenv("CLOUDBERRY_COMMAND_CENTER_CH_ADDR")
	if addr == "" {
		t.Skip("set CLOUDBERRY_COMMAND_CENTER_CH_ADDR (host:port) to run the ClickHouse integration test")
	}
	ctx := context.Background()
	cfg := config.ClickhouseConfig{
		Addrs: []string{addr}, Database: "default", User: "default", DialTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
	}
	c, err := clickhouse.NewClient(ctx, &cfg)
	require.NoError(t, err)
	require.NoError(t, c.Exec(ctx, "DROP DATABASE IF EXISTS cloudberry_command_center SYNC"))
	require.NoError(t, clickhouse.ApplyMigrations(ctx, c, clickhouse.MigrateOptions{Retention: clickhouse.Retention{RetentionDays: 20000}}))
	// Without merges, the doubled rows below stay double.
	require.NoError(t, c.Exec(ctx, "SYSTEM STOP MERGES cloudberry_command_center.statements_part"))

	// The clock goes back on 2026-10-25 and forward on 2026-03-29.
	rnd := rand.New(rand.NewSource(1))
	utc := func(month time.Month, day int) time.Time { return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC) }
	rows := append(generate(rnd, utc(9, 20), utc(11, 5), 20000), generate(rnd, utc(2, 20), utc(4, 5), 20000)...)
	for i := range rows {
		rows[i].values[2] = uint64(i)
	}
	for part := range 3 {
		batch, prepareErr := c.PrepareBatch(ctx, "INSERT INTO cloudberry_command_center.statements_part ("+archivedColumns+")")
		require.NoError(t, prepareErr)
		for i := range rows {
			if part < 2 || i%3 == 0 { // a third is written three times, the rest twice
				require.NoError(t, batch.Append(rows[i].values...))
			}
		}
		require.NoError(t, batch.Send())
	}

	cfg.Database = "cloudberry_command_center"
	membership := map[string][]string{"alice": {"finance"}, "bob": {"finance", "ops"}, "carol": {"ops"}, "dave": {}, "finance": {"company"}}
	service := &Service{cfg: cfg, clusterID: "mine", roles: func(context.Context) (map[string][]string, error) { return membership, nil }}
	text := func(s string) *string { return &s }

	for _, period := range []struct{ zone, from, to, previous string }{
		{"Europe/Berlin", "2026-10-01 00:00", "2026-11-01 00:00", "2026-09-01 00:00"},
		{"Europe/Berlin", "2026-10-25 00:00", "2026-10-26 00:00", "2026-10-24 00:00"},
		{"Europe/Berlin", "2026-03-29 00:00", "2026-03-30 00:00", "2026-03-28 00:00"},
		{"Europe/Berlin", "2026-03-01 00:00", "2026-04-01 00:00", "2026-02-01 00:00"},
		{"Asia/Shanghai", "2026-10-05 00:00", "2026-10-12 00:00", "2026-09-28 00:00"},
		{"UTC", "2026-10-10 05:00", "2026-10-10 17:00", "2026-10-09 17:00"},
	} {
		loc, zoneErr := LoadLocation(period.zone)
		require.NoError(t, zoneErr)
		from, to, previous := mustTime(t, loc, period.from), mustTime(t, loc, period.to), mustTime(t, loc, period.previous)
		for _, by := range []GroupBy{ByRole, ByRoleGroup, ByDatabase, ByResourceGroup, ByApplication} {
			for filterName, filter := range map[string]Filter{
				"all": {}, "role": {Role: text("bob")}, "group": {RoleGroup: text("company")},
				"no group": {RoleGroup: text("")}, "no application": {Application: text("")}, "no resource group": {ResourceGroup: text("")},
			} {
				t.Run(fmt.Sprintf("%s %s by %s, %s", period.zone, period.from, by, filterName), func(t *testing.T) {
					report, reportErr := service.Report(ctx, Params{From: from, To: to, Location: loc, GroupBy: by, Filter: filter})
					require.NoError(t, reportErr)

					groupsOf := func(user string) []string { return expandRoleGroups(membership)[user] }
					var total, before Metrics
					days, groups := map[string]Metrics{}, map[string]*[2]Metrics{}
					for i := range rows {
						row := &rows[i]
						user, app := *row.names[ByRole], row.names[ByApplication]
						if row.cluster != "mine" || row.at.Before(previous) || !row.at.Before(to) ||
							filterName == "role" && user != "bob" ||
							filterName == "group" && user != "alice" && user != "bob" ||
							filterName == "no group" && user != "dave" ||
							filterName == "no application" && (app == nil || *app != "") ||
							filterName == "no resource group" && row.names[ByResourceGroup] != nil {
							continue
						}
						period := 1
						if row.at.Before(from) {
							before.add(row.want)
						} else {
							period = 0
							total.add(row.want)
							date := row.at.In(loc).Format(time.DateOnly)
							day := days[date]
							day.add(row.want)
							days[date] = day
						}
						names := []string{KindUnknown + ":"}
						if by == ByRoleGroup {
							names = nil
							for _, group := range groupsOf(user) {
								names = append(names, ":"+group)
							}
							if names == nil {
								names = []string{KindNoGroup + ":"}
							}
						} else if name := row.names[by]; name != nil {
							names = []string{":" + *name}
						}
						for _, name := range names {
							if groups[name] == nil {
								groups[name] = &[2]Metrics{}
							}
							groups[name][period].add(row.want)
						}
					}

					assert.Equal(t, total, report.Total)
					assert.Equal(t, before, report.Previous)
					for _, day := range report.Days {
						assert.Equal(t, days[day.Date], day.Metrics, day.Date)
						delete(days, day.Date)
					}
					assert.Empty(t, days)
					for _, row := range report.Rows {
						if want := groups[row.Kind+":"+row.Name]; assert.NotNil(t, want, row) {
							assert.Equal(t, *want, [2]Metrics{row.Current, row.Previous}, row.Kind+":"+row.Name)
						}
					}
					assert.Len(t, report.Rows, len(groups))
				})
			}
		}
	}
}
