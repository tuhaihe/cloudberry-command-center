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
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	// ForecastDays is the history a forecast looks at, and the horizon it
	// dares to give a date for.
	ForecastDays        = 90
	forecastHorizonDays = 365
	// forecastMinDays is the shortest history for a forecast.
	forecastMinDays = 7
)

// Outcomes of a forecast.
const (
	ForecastFilling   = "filling"     // full within a year at the current rate
	ForecastSlow      = "slow"        // it grows, but needs more than a year
	ForecastNotFull   = "not_growing" // the use does not grow
	ForecastTooShort  = "too_short"   // less than a week of data
	forecastSizeSlack = 0.01          // a change of the total size above it is a new disk
)

// forecastWindows are the periods whose usual growth is compared, with each
// other and with the average of the whole history. How far they disagree is the
// uncertainty of the forecast.
var forecastWindows = []int{7, 30, ForecastDays}

// DiskForecast estimates when a filesystem is full.
type DiskForecast struct {
	Hostname   string `json:"hostname"`
	MountPoint string `json:"mountPoint"`
	Status     string `json:"status"`
	// Days is the length of the history that was used.
	Days int `json:"days"`
	// BytesPerDay is the usual growth over the longest period.
	BytesPerDay float64 `json:"bytesPerDay"`
	// Earliest and Latest limit the date the disk is full. Latest is nil when
	// one period shows no growth or needs more than a year.
	Earliest *time.Time `json:"earliest,omitempty"`
	Latest   *time.Time `json:"latest,omitempty"`
}

// diskDay is the state of a filesystem at the end of one day.
type diskDay struct {
	Hostname   string    `ch:"hostname"`
	MountPoint string    `ch:"mount_point"`
	Day        time.Time `ch:"day"`
	Total      uint64    `ch:"total"`
	Used       uint64    `ch:"used"`
	Available  uint64    `ch:"available"`
}

// DiskForecasts returns a forecast for every filesystem seen in the last days.
func (s *Service) DiskForecasts(ctx context.Context) ([]DiskForecast, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var rows []diskDay
	if err := c.Select(ctx, &rows, fmt.Sprintf(`SELECT hostname, mount_point, toDate(collect_time, 'UTC') AS day,
  argMax(total_bytes, collect_time) AS total, argMax(used_bytes, collect_time) AS used,
  argMax(available_bytes, collect_time) AS available
FROM %s.host_filesystem%s
WHERE cluster_id = ? AND collect_time >= ?
GROUP BY hostname, mount_point, day
ORDER BY hostname, mount_point, day`, s.cfg.Database, suffix), s.clusterID, now.AddDate(0, 0, -ForecastDays)); err != nil {
		return nil, fmt.Errorf("read filesystem usage: %w", err)
	}
	return forecastDisks(rows, now), nil
}

// forecastDisks expects the rows sorted by host, mount point and day.
func forecastDisks(rows []diskDay, now time.Time) []DiskForecast {
	result := make([]DiskForecast, 0)
	for start := 0; start < len(rows); {
		end := start + 1
		for end < len(rows) && rows[end].Hostname == rows[start].Hostname && rows[end].MountPoint == rows[start].MountPoint {
			end++
		}
		// Without current data the disk or the host is gone.
		if now.Sub(rows[end-1].Day) < 48*time.Hour {
			result = append(result, forecastDisk(rows[start:end], now))
		}
		start = end
	}
	return result
}

func forecastDisk(days []diskDay, now time.Time) DiskForecast {
	// A resized disk starts a new history.
	for i := len(days) - 1; i > 0; i-- {
		if math.Abs(float64(days[i].Total)-float64(days[i-1].Total)) > forecastSizeSlack*float64(days[i].Total) {
			days = days[i:]
			break
		}
	}
	last := days[len(days)-1]
	forecast := DiskForecast{
		Hostname: last.Hostname, MountPoint: last.MountPoint, Status: ForecastTooShort,
		Days: int(last.Day.Sub(days[0].Day).Hours() / 24),
	}
	if forecast.Days < forecastMinDays {
		return forecast
	}

	fastest, slowest := math.Inf(-1), math.Inf(1)
	for _, window := range forecastWindows {
		// A period much longer than the history repeats the one before it.
		part := days[slices.IndexFunc(days, func(d diskDay) bool { return !d.Day.Before(last.Day.AddDate(0, 0, -window)) }):]
		if len(part) < forecastMinDays {
			continue
		}
		slope := medianSlope(part)
		fastest, slowest = max(fastest, slope), min(slowest, slope)
		forecast.BytesPerDay = slope
	}
	if !math.IsInf(fastest, 0) {
		// The median hides large loads and cleanups. The average has them.
		average := (float64(last.Used) - float64(days[0].Used)) / float64(forecast.Days)
		fastest, slowest = max(fastest, average), min(slowest, average)
	}
	fullIn := func(perDay float64) *time.Time {
		left := float64(last.Available) / perDay
		if perDay <= 0 || left > forecastHorizonDays {
			return nil
		}
		at := now.Add(time.Duration(left * 24 * float64(time.Hour)))
		return &at
	}
	switch {
	case math.IsInf(fastest, 0):
		return forecast // too many days without data
	case fastest <= 0:
		forecast.Status = ForecastNotFull
	case fullIn(fastest) == nil:
		forecast.Status = ForecastSlow
	default:
		forecast.Status = ForecastFilling
		forecast.Earliest, forecast.Latest = fullIn(fastest), fullIn(slowest)
	}
	return forecast
}

// medianSlope is the median growth per day over all pairs of days (Theil-Sen).
// A single load or cleanup does not change it much.
func medianSlope(days []diskDay) float64 {
	slopes := make([]float64, 0, len(days)*(len(days)-1)/2)
	for i := range days {
		for j := i + 1; j < len(days); j++ {
			slopes = append(slopes, (float64(days[j].Used)-float64(days[i].Used))/(days[j].Day.Sub(days[i].Day).Hours()/24))
		}
	}
	slices.SortFunc(slopes, cmp.Compare[float64])
	middle := len(slopes) / 2
	if len(slopes)%2 == 0 {
		return (slopes[middle-1] + slopes[middle]) / 2
	}
	return slopes[middle]
}
