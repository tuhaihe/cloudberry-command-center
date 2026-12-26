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

package backup

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

func TestPlanRetention(t *testing.T) {
	const a, a1, b, b1, c = "20260101000000", "20260102000000", "20260108000000", "20260109000000", "20260115000000"
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	history := func() []gp.BackupRecord {
		return []gp.BackupRecord{record(a), record(a1, incremental(a)), record(b), record(b1, incremental(b)), record(c)}
	}
	policy := Retention{Enabled: true, KeepDays: 10, KeepFull: 1}
	all := []string{a, a1, b, b1, c}
	deleted := func(chains []Chain) (list []string) {
		for _, chain := range chains {
			if chain.Delete {
				list = append(list, chain.Full)
			}
		}
		return list
	}
	plan := func(made []string, change func([]gp.BackupRecord), at time.Time) []string {
		h := history()
		if change != nil {
			change(h)
		}
		return deleted(planRetention(policy, made, &facts{cluster: testCluster(), history: h}, "", at))
	}
	assert.Equal(t, []string{b, a}, plan(all, nil, now))
	assert.Equal(t, []string{a}, plan(all, nil, time.Date(2026, 1, 13, 0, 0, 0, 0, time.UTC)), "a young incremental keeps the full backup")
	assert.Equal(t, []string{b}, plan([]string{a, b, b1, c}, nil, now), "someone else's incremental backup needs a")
	assert.Empty(t, plan(nil, nil, now), "backups of others are never deleted")
	assert.Equal(t, []string{a}, plan(all, func(h []gp.BackupRecord) { h[4].Status = "Failure" }, now), "a failed backup does not count as the latest")
	assert.Empty(t, plan(all, func(h []gp.BackupRecord) { h[4].Status, h[2].Status, h[0].Status = "Failure", "Failure", "Failure" }, now))
	assert.Equal(t, []string{a}, plan(all, func(h []gp.BackupRecord) { h[3].Status = "In Progress" }, now))
	assert.Equal(t, []string{b}, plan(all, func(h []gp.BackupRecord) { h[0].SegmentCount = 4 }, now))
	assert.Equal(t, []string{b}, plan(all, func(h []gp.BackupRecord) { h[1].BackupDir = "/data /x" }, now), "rm -rf without quotes")
	assert.Equal(t, []string{b}, plan(all, func(h []gp.BackupRecord) { h[0].Deleted = true }, now))
	assert.Equal(t, []string{b}, plan(all, func(h []gp.BackupRecord) { h[0].Plugin = "/bin/s3" }, now), "gpbackman gets the plugin of the schedule only")
	assert.Empty(t, plan([]string{a, a1, c}, func(h []gp.BackupRecord) { h[4].Database = "other" }, now), "a backup of another database is no replacement")
	assert.Empty(t, plan([]string{a, a1, c}, func(h []gp.BackupRecord) { h[4].IncludeSchemas = []string{"app"} }, now), "neither is one of a schema")
	policy.KeepFull = 2
	assert.Equal(t, []string{a}, plan(all, nil, now))
	policy.KeepFull = 1

	h := history()
	h[1].DateDeleted = "Local Delete Failed"
	chains := planRetention(policy, all, &facts{cluster: testCluster(), history: h}, "", now)
	require.Len(t, chains, 3)
	assert.True(t, chains[2].Delete && chains[2].failed, "it is tried again")
	assert.False(t, chains[1].failed)
	cluster := testCluster()
	cluster.Switched = []int{1}
	chains = planRetention(policy, all, &facts{cluster: cluster, history: history()}, "", now)
	assert.Empty(t, deleted(chains))
	assert.Contains(t, chains[1].Reason, "1 (sdw2)")

	args := deleteArgs("/h.db", "", []Chain{{Full: a1, Delete: true, failed: true}, {Full: b, Delete: true}, {Full: c}, {Full: a, Delete: true}})
	assert.Equal(t, []string{"backup-delete", "--history-db", "/h.db", "--cascade", "--timestamp", b, "--timestamp", a, "--timestamp", a1}, args, "gpbackman stops at the first that fails")
}

func testSchedule(change ...func(*Schedule)) Schedule {
	s := Schedule{Name: "nightly", Enabled: true, Frequency: Daily, Time: "02:30", Timezone: "Europe/Berlin", LateMinutes: 60, Options: options()}
	for _, f := range change {
		f(&s)
	}
	return s
}

func TestScheduleTimes(t *testing.T) {
	utc := func(value string) time.Time {
		at, err := time.Parse("2006-01-02 15:04", value)
		require.NoError(t, err)
		return at
	}
	for name, test := range map[string]struct {
		change            func(*Schedule)
		now, latest, next string
	}{
		"daily":            {func(*Schedule) {}, "2026-01-10 12:00", "2026-01-10 01:30", "2026-01-11 01:30"},
		"exactly":          {func(*Schedule) {}, "2026-01-10 01:30", "2026-01-10 01:30", "2026-01-11 01:30"},
		"clock forward":    {func(*Schedule) {}, "2026-03-29 00:00", "2026-03-28 01:30", "2026-03-29 01:30"},
		"forward, west":    {func(s *Schedule) { s.Timezone = "America/New_York" }, "2026-03-08 00:00", "2026-03-07 07:30", "2026-03-08 07:30"},
		"clock back":       {func(*Schedule) {}, "2026-10-25 02:00", "2026-10-25 01:30", "2026-10-26 01:30"},
		"weekdays":         {func(s *Schedule) { s.Frequency, s.Weekdays = Weekly, []int{5, 1} }, "2026-01-10 12:00", "2026-01-09 01:30", "2026-01-12 01:30"},
		"monthly":          {func(s *Schedule) { s.Frequency, s.MonthDay = Monthly, 28 }, "2026-02-28 00:00", "2026-01-28 01:30", "2026-02-28 01:30"},
		"other day in UTC": {func(s *Schedule) { s.Timezone, s.Time = "Asia/Shanghai", "02:00" }, "2026-01-10 19:00", "2026-01-10 18:00", "2026-01-11 18:00"},
	} {
		t.Run(name, func(t *testing.T) {
			s := testSchedule(test.change)
			require.NoError(t, s.normalize())
			assert.Equal(t, utc(test.latest), s.latest(utc(test.now)).UTC())
			assert.Equal(t, utc(test.next), s.next(utc(test.now)).UTC())
		})
	}
}

func TestScheduleRefused(t *testing.T) {
	for name, change := range map[string]func(*Schedule){
		"no name":        func(s *Schedule) { s.Name = " " },
		"no weekday":     func(s *Schedule) { s.Frequency = Weekly },
		"weekday 7":      func(s *Schedule) { s.Frequency, s.Weekdays = Weekly, []int{7} },
		"day 31":         func(s *Schedule) { s.Frequency, s.MonthDay = Monthly, 31 },
		"time":           func(s *Schedule) { s.Time = "25:00" },
		"local zone":     func(s *Schedule) { s.Timezone = "Local" },
		"late":           func(s *Schedule) { s.LateMinutes = 0 },
		"options":        func(s *Schedule) { s.Options.Jobs = 1000 },
		"no full backup": func(s *Schedule) { s.Options.Type = TypeIncremental },
		"keep nothing":   func(s *Schedule) { s.Retention = Retention{Enabled: true, KeepDays: 1} },
	} {
		s := testSchedule(change)
		assert.Error(t, s.normalize(), name)
	}
}
