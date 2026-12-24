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

func dailyReport() Definition {
	return Definition{
		Name: "Chargeback", Enabled: true, GroupBy: ByRole, SortBy: "cpuSeconds", Frequency: Daily,
		Time: "07:00", Timezone: "Europe/Berlin", Channel: "mail", Recipients: []string{"boss@example.com"},
	}
}

func TestNormalizeDefinition(t *testing.T) {
	d := dailyReport()
	d.Name, d.Weekday, d.MonthDay, d.SortBy = " Chargeback ", 9, 99, ""
	require.NoError(t, d.normalize())
	assert.Equal(t, dailyReport(), d)

	for name, change := range map[string]func(*Definition){
		"empty name":      func(d *Definition) { d.Name = " " },
		"header in name":  func(d *Definition) { d.Name = "a\r\nBcc: x@example.com" },
		"grouping":        func(d *Definition) { d.GroupBy = "query_text" },
		"sort":            func(d *Definition) { d.SortBy = "name" },
		"frequency":       func(d *Definition) { d.Frequency = "hourly" },
		"weekday":         func(d *Definition) { d.Frequency, d.Weekday = Weekly, 7 },
		"day of month":    func(d *Definition) { d.Frequency, d.MonthDay = Monthly, 29 },
		"time":            func(d *Definition) { d.Time = "7:00" },
		"time zone":       func(d *Definition) { d.Timezone = "Local" },
		"no recipient":    func(d *Definition) { d.Recipients = nil },
		"same recipients": func(d *Definition) { d.Recipients = []string{"a@example.com", "A@example.com"} },
	} {
		bad := dailyReport()
		change(&bad)
		assert.ErrorIs(t, bad.normalize(), ErrInvalid, name)
	}
}

func TestPeriods(t *testing.T) {
	const layout = "2006-01-02 15:04"
	for _, test := range []struct{ name, frequency, zone, day, from, to string }{
		{"day of 23 hours", Daily, "Europe/Berlin", "2026-03-30", "2026-03-29 00:00", "2026-03-30 00:00"},
		{"day of 25 hours", Daily, "Europe/Berlin", "2026-10-26", "2026-10-25 00:00", "2026-10-26 00:00"},
		{"week", Weekly, "Europe/Berlin", "2026-11-02", "2026-10-26 00:00", "2026-11-02 00:00"},
		{"January", Monthly, "Asia/Shanghai", "2027-01-05", "2026-12-01 00:00", "2027-01-01 00:00"},
		{"day that starts at 01:00", Daily, "Africa/Cairo", "2026-04-25", "2026-04-24 01:00", "2026-04-25 00:00"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := dailyReport()
			d.Frequency, d.Timezone = test.frequency, test.zone
			day, err := parseDay(test.day)
			require.NoError(t, err)
			from, to := d.period(day)
			assert.Equal(t, test.from, from.In(d.location()).Format(layout))
			assert.Equal(t, test.to, to.In(d.location()).Format(layout))
		})
	}
}

func TestPlannedTimes(t *testing.T) {
	const settle = 20 * time.Minute
	d := dailyReport()
	day := func(date string) time.Time {
		parsed, err := parseDay(date)
		require.NoError(t, err)
		return parsed
	}
	utc := func(value string) time.Time { return mustTime(t, time.UTC, value) }

	assert.Equal(t, utc("2026-03-28 06:00"), d.dueAt(day("2026-03-28"), settle).UTC())
	assert.Equal(t, utc("2026-03-29 05:00"), d.dueAt(day("2026-03-29"), settle).UTC(), "summer time")

	d.Time = "02:30"
	assert.Equal(t, utc("2026-03-29 01:30"), d.dueAt(day("2026-03-29"), settle).UTC(), "02:30 does not exist")
	twice := d.dueAt(day("2026-10-25"), settle)
	assert.Equal(t, day("2026-10-25"), d.latestDay(twice, settle))
	assert.Equal(t, day("2026-10-25"), d.latestDay(twice.Add(time.Hour), settle), "02:30 comes twice, the day once")

	d.Time = "00:00"
	assert.Equal(t, mustTime(t, d.location(), "2026-05-05 00:20").UTC(), d.dueAt(day("2026-05-05"), settle).UTC(), "waits for the archive")

	d.Frequency, d.MonthDay, d.Time = Monthly, 28, "07:00"
	assert.Equal(t, day("2026-02-28"), d.latestDay(utc("2026-03-28 05:59"), settle))
	assert.Equal(t, utc("2026-04-28 05:00"), d.dueAt(d.nextDay(day("2026-03-28")), settle).UTC())
}
