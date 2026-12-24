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
	"context"
	"fmt"
	"time"
)

// maxProbeFailures is the number of failed runs that a report lists.
const maxProbeFailures = 50

// ProbePoint holds the runs of a probe in one step. The times are nil when no
// run gave an answer.
type ProbePoint struct {
	Time      time.Time `json:"time"`
	AverageMs *float64  `json:"averageMs"`
	MaxMs     *float64  `json:"maxMs"`
	Runs      uint64    `json:"runs"`
	Failed    uint64    `json:"failed"`
	Skipped   uint64    `json:"skipped"`
}

type ProbeFailure struct {
	Time  time.Time `json:"time" ch:"collect_time"`
	Error string    `json:"error" ch:"error"`
}

type ProbeReport struct {
	StepSeconds float64      `json:"stepSeconds"`
	Points      []ProbePoint `json:"points"`
	// Failures are the latest failed runs, newest first.
	Failures []ProbeFailure `json:"failures"`
}

type probeRow struct {
	Bucket  int64    `ch:"bucket"`
	Average *float64 `ch:"average"`
	Maximum *float64 `ch:"maximum"`
	Runs    uint64   `ch:"runs"`
	Failed  uint64   `ch:"failed"`
	Skipped uint64   `ch:"skipped"`
}

// GetProbeReport returns the results of one probe between from and to. interval
// is the time between two runs; no step is shorter.
func (s *Service) GetProbeReport(ctx context.Context, probeID string, from, to time.Time, interval time.Duration) (*ProbeReport, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	return queryProbeReport(ctx, c, s.cfg.Database+".probe_results"+suffix, s.clusterID, probeID, from, to, PickStep(to.Sub(from), interval, 0))
}

func queryProbeReport(ctx context.Context, c conn, table, clusterID, probeID string, from, to time.Time, step time.Duration) (*ProbeReport, error) {
	const filter = "cluster_id = ? AND probe_id = ? AND collect_time >= ? AND collect_time <= ?"
	args := []any{clusterID, probeID, from, to}

	report := &ProbeReport{StepSeconds: step.Seconds(), Points: []ProbePoint{}, Failures: []ProbeFailure{}}
	var rows []probeRow
	if err := c.Select(ctx, &rows, fmt.Sprintf("SELECT %s, avg(elapsed_ms) AS average, max(elapsed_ms) AS maximum,"+
		" count() AS runs, countIf(status = 'failed') AS failed, countIf(status = 'skipped') AS skipped"+
		" FROM %s WHERE %s GROUP BY bucket ORDER BY bucket", bucketExpr("collect_time", int64(step/time.Second)), table, filter), args...); err != nil {
		return nil, fmt.Errorf("read probe results: %w", err)
	}
	for _, row := range rows {
		report.Points = append(report.Points, ProbePoint{
			Time: time.Unix(row.Bucket, 0).UTC(), AverageMs: row.Average, MaxMs: row.Maximum,
			Runs: row.Runs, Failed: row.Failed, Skipped: row.Skipped,
		})
	}
	if err := c.Select(ctx, &report.Failures, fmt.Sprintf("SELECT collect_time, error FROM %s WHERE %s AND status = 'failed'"+
		" ORDER BY collect_time DESC LIMIT %d", table, filter, maxProbeFailures), args...); err != nil {
		return nil, fmt.Errorf("read failed probe runs: %w", err)
	}
	return report, nil
}
