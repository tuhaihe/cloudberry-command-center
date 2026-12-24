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

package metricshistory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gib = 1 << 30

func diskDays(count int, total uint64, used func(day int) uint64) ([]diskDay, time.Time) {
	first := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	days := make([]diskDay, 0, count)
	for i := range count {
		days = append(days, diskDay{
			Hostname: "sdw1", MountPoint: "/data", Day: first.AddDate(0, 0, i),
			Total: total, Used: used(i), Available: total - used(i),
		})
	}
	return days, first.AddDate(0, 0, count-1).Add(12 * time.Hour)
}

func daysUntil(now time.Time, at *time.Time) float64 { return at.Sub(now).Hours() / 24 }

func TestForecastSteadyGrowth(t *testing.T) {
	days, now := diskDays(61, 1000*gib, func(day int) uint64 { return uint64(500+5*day) * gib })
	result := forecastDisks(days, now)
	require.Len(t, result, 1)
	assert.Equal(t, ForecastFilling, result[0].Status)
	assert.Equal(t, 60, result[0].Days)
	assert.InDelta(t, 5*gib, result[0].BytesPerDay, 1)
	assert.InDelta(t, 40, daysUntil(now, result[0].Earliest), 0.1)
	assert.InDelta(t, 40, daysUntil(now, result[0].Latest), 0.1)
}

func TestForecastShowsUncertainty(t *testing.T) {
	// Slow for 80 days, ten times as fast in the last ten.
	days, now := diskDays(91, 1000*gib, func(day int) uint64 { return uint64(300+day+9*max(0, day-80)) * gib })
	result := forecastDisks(days, now)[0]
	assert.Equal(t, ForecastFilling, result.Status)
	assert.InDelta(t, 52, daysUntil(now, result.Earliest), 1)
	assert.Nil(t, result.Latest, "at the slow rate it takes more than a year")
}

func TestForecastRangeHasSingleLoads(t *testing.T) {
	// 2 GiB a day and one load of 60 GiB: the average is 4 GiB a day.
	days, now := diskDays(31, 1000*gib, func(day int) uint64 {
		used := uint64(500+2*day) * gib
		if day >= 22 {
			used += 60 * gib
		}
		return used
	})
	result := forecastDisks(days, now)[0]
	assert.InDelta(t, 2*gib, result.BytesPerDay, 0.2*gib)
	assert.InDelta(t, 95, daysUntil(now, result.Earliest), 1)
	assert.InDelta(t, 190, daysUntil(now, result.Latest), 1)
}

func TestForecastIgnoresOneCleanup(t *testing.T) {
	days, now := diskDays(31, 1000*gib, func(day int) uint64 {
		if day == 15 {
			return 100 * gib
		}
		return uint64(500+2*day) * gib
	})
	assert.InDelta(t, 2*gib, forecastDisks(days, now)[0].BytesPerDay, 0.01*gib)
}

func TestForecastWithoutAnswer(t *testing.T) {
	status := func(days []diskDay, now time.Time) string { return forecastDisks(days, now)[0].Status }
	assert.Equal(t, ForecastTooShort, status(diskDays(5, 1000*gib, func(day int) uint64 { return uint64(day) * gib })))
	assert.Equal(t, ForecastNotFull, status(diskDays(30, 1000*gib, func(day int) uint64 { return uint64(500-day) * gib })))
	assert.Equal(t, ForecastSlow, status(diskDays(30, 100_000*gib, func(day int) uint64 { return uint64(500+day) * gib })))

	resized, now := diskDays(30, 1000*gib, func(day int) uint64 { return uint64(500+day) * gib })
	for i := range resized[:27] {
		resized[i].Total = 600 * gib
	}
	assert.Equal(t, ForecastTooShort, status(resized, now), "a resized disk starts a new history")

	old, now := diskDays(30, 1000*gib, func(int) uint64 { return gib })
	assert.Empty(t, forecastDisks(old, now.AddDate(0, 0, 5)), "the disk is gone")
	gaps, now := diskDays(30, 1000*gib, func(day int) uint64 { return uint64(500+day) * gib })
	assert.Equal(t, ForecastTooShort, status([]diskDay{gaps[0], gaps[29]}, now))
}
