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

package usage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustTime(t *testing.T, loc *time.Location, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04", value, loc)
	require.NoError(t, err)
	return parsed
}

func TestPreviousFrom(t *testing.T) {
	berlin, err := LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	for _, test := range []struct{ name, from, to, want string }{
		{"month with another length", "2026-03-01 00:00", "2026-04-01 00:00", "2026-02-01 00:00"},
		{"quarter", "2026-04-01 00:00", "2026-07-01 00:00", "2026-01-01 00:00"},
		{"week with the clock change", "2026-03-23 00:00", "2026-03-30 00:00", "2026-03-16 00:00"},
		{"day of 23 hours", "2026-03-29 00:00", "2026-03-30 00:00", "2026-03-28 00:00"},
		{"day after the day of 25 hours", "2026-10-26 00:00", "2026-10-27 00:00", "2026-10-25 00:00"},
		{"hours", "2026-05-05 10:00", "2026-05-05 16:00", "2026-05-05 04:00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := previousFrom(mustTime(t, berlin, test.from), mustTime(t, berlin, test.to), berlin)
			assert.Equal(t, test.want, got.In(berlin).Format("2006-01-02 15:04"))
		})
	}
}

func TestCalendarHasEveryDay(t *testing.T) {
	berlin, err := LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	days := calendar(mustTime(t, berlin, "2026-10-24 00:00"), mustTime(t, berlin, "2026-10-27 00:00"), berlin,
		map[string]Metrics{"2026-10-25": {Queries: 3}})
	require.Len(t, days, 3)
	assert.Equal(t, "2026-10-24", days[0].Date)
	assert.Equal(t, Day{Date: "2026-10-25", Metrics: Metrics{Queries: 3}}, days[1])
	assert.Equal(t, "2026-10-26", days[2].Date)
}

func TestExpandRoleGroups(t *testing.T) {
	groups := expandRoleGroups(map[string][]string{
		"alice": {"finance"}, "bob": {"finance", "ops"}, "carol": {"pg_monitor"},
		"finance": {"company"}, "ops": {"company"}, "company": {},
	})
	assert.Equal(t, []string{"company", "finance"}, groups["alice"])
	assert.Equal(t, []string{"company", "finance", "ops"}, groups["bob"])
	assert.Empty(t, groups["carol"])
	assert.ElementsMatch(t, []string{"finance", "company"}, groups["finance"])
	assert.Equal(t, []string{"alice", "bob", "finance"}, groups.members("finance"))
	assert.Equal(t, []string{"alice", "bob", "company", "finance", "ops"}, groups.grouped())
}

func TestFill(t *testing.T) {
	name := func(s string) *string { return &s }
	rows := []resultRow{
		{Date: "2026-05-01", IsCurrent: true, Legacy: 1, Metrics: Metrics{Queries: 10, CPUSeconds: 5}},
		{Date: "2026-04-30", Metrics: Metrics{Queries: 4}},
		{ByName: 1, Name: name("alice"), IsCurrent: true, Metrics: Metrics{Queries: 6, CPUSeconds: 3}},
		{ByName: 1, Name: name("bob"), IsCurrent: true, Metrics: Metrics{Queries: 3, CPUSeconds: 1}},
		{ByName: 1, Name: name("alice"), Metrics: Metrics{Queries: 4}},
	}
	p := Params{
		From: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC),
		Location: time.UTC, GroupBy: ByRole,
	}

	t.Run("groups beyond the limit are summed", func(t *testing.T) {
		report := &Report{}
		report.fill(rows, p, nil)
		report.Sort("queries", false)
		assert.Equal(t, uint64(10), report.Total.Queries)
		assert.Equal(t, uint64(4), report.Previous.Queries)
		assert.Equal(t, uint64(1), report.LegacyQueries)
		require.Len(t, report.Rows, 3)
		assert.Equal(t, Row{Name: "alice", Current: Metrics{Queries: 6, CPUSeconds: 3}, Previous: Metrics{Queries: 4}}, report.Rows[0])
		assert.Equal(t, "bob", report.Rows[1].Name)
		assert.Equal(t, Row{Kind: KindRest, Current: Metrics{Queries: 1, CPUSeconds: 1}}, report.Rows[2])
	})

	t.Run("a role counts in each of its groups", func(t *testing.T) {
		p.GroupBy = ByRoleGroup
		report := &Report{}
		report.fill(rows, p, roleGroups{"alice": {"company", "finance"}})
		report.Sort("name", true)
		require.Len(t, report.Rows, 4)
		assert.Equal(t, "company", report.Rows[0].Name)
		assert.Equal(t, uint64(6), report.Rows[0].Current.Queries)
		assert.Equal(t, "finance", report.Rows[1].Name)
		assert.Equal(t, uint64(6), report.Rows[1].Current.Queries)
		assert.Equal(t, uint64(10), report.Total.Queries)
	})
}

func TestSortKeepsRestLast(t *testing.T) {
	report := &Report{Rows: []Row{
		{Kind: KindRest, Current: Metrics{Queries: 100}},
		{Name: "a", Current: Metrics{Queries: 1}},
		{Kind: KindUnknown, Current: Metrics{Queries: 5}},
	}}
	for _, ascending := range []bool{false, true} {
		report.Sort("queries", ascending)
		assert.Equal(t, KindRest, report.Rows[2].Kind)
		report.Sort("name", ascending)
		assert.Equal(t, "a", report.Rows[0].Name)
	}
}

func TestCheckParams(t *testing.T) {
	good := Params{From: time.Unix(1.7e9, 5), To: time.Unix(1.7e9+3600, 0), Location: time.UTC, GroupBy: ByRole}
	require.NoError(t, good.check())
	assert.Zero(t, good.From.Nanosecond())
	for name, change := range map[string]func(*Params){
		"grouping":  func(p *Params) { p.GroupBy = "query_text" },
		"location":  func(p *Params) { p.Location = nil },
		"order":     func(p *Params) { p.From, p.To = p.To, p.From },
		"too long":  func(p *Params) { p.To = p.From.Add((MaxRangeDays + 1) * 24 * time.Hour) },
		"zero time": func(p *Params) { p.From, p.To = time.Time{}, time.Time{}.Add(time.Hour) },
	} {
		bad := good
		change(&bad)
		assert.ErrorIs(t, bad.check(), ErrInvalid, name)
	}
	for _, zone := range []string{"", "Local", "Nowhere/Land", "../../etc/passwd"} {
		_, err := LoadLocation(zone)
		assert.ErrorIs(t, err, ErrInvalid, zone)
	}
}

func TestPreviousComplete(t *testing.T) {
	from := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	at := func(after time.Duration) *time.Time { t := from.Add(after); return &t }
	assert.False(t, previousComplete(nil, from, from.Add(time.Hour)))
	assert.True(t, previousComplete(at(-time.Hour), from, from.Add(time.Hour)))
	assert.False(t, previousComplete(at(90*time.Minute), from, from.Add(time.Hour)))
	assert.False(t, previousComplete(at(20*time.Hour), from, from.Add(24*time.Hour)))
	assert.True(t, previousComplete(at(20*time.Hour), from, from.Add(30*24*time.Hour)))
}
