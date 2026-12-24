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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func parseTrendTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid trend time %q: %w", raw, err)
	}
	return parsed, nil
}

const (
	trendSourceMemory     = "memory"
	trendSourceClickHouse = "clickhouse"

	// liveTrendRange is what the in-memory ring covers. The slack accepts a
	// request for exactly 30 minutes from a browser whose clock is behind.
	liveTrendRange = storage.DefaultProcfsRetention
	liveTrendSlack = 5 * time.Minute

	trendHistoryUnavailable = "Ranges over 30 minutes need the metric history in ClickHouse. Add a type: clickhouse target to writers.targets, run --migrate-only and restart the coordinator."
)

// metricsHistory reads trends that are older than the in-memory ring.
type metricsHistory interface {
	GetTrend(ctx context.Context, p metricshistory.Params) (*metricshistory.Report, error)
	GetGroupTrend(ctx context.Context, group string, p metricshistory.Params) (*metricshistory.Report, error)
}

// trendLongRange tells the UI which ranges it can offer.
type trendLongRange struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	MaxDays   int    `json:"maxDays"`
}

type trendMeta struct {
	Source    string         `json:"source"`
	LongRange trendLongRange `json:"longRange"`
}

// handleGetMetricsTrend handles
// GET /api/metrics/trends?from=&to=&step=&host=&scope=. A range that starts in
// the last 30 minutes comes from memory, an older one from ClickHouse. Without
// ClickHouse a wider range returns every retained frame.
func (s *Server) handleGetMetricsTrend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.grpcServerReady(w) {
		return
	}
	now := time.Now()
	params, err := parseTrendParams(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	meta := trendMeta{Source: trendSourceMemory, LongRange: trendLongRange{
		Available: s.metricsHistory != nil, MaxDays: metricshistory.MaxRangeDays,
	}}
	if s.metricsHistory == nil {
		meta.LongRange.Reason = trendHistoryUnavailable
	}

	if s.metricsHistory != nil && !params.From.IsZero() && now.Sub(params.From) > liveTrendRange+liveTrendSlack {
		if params.To.IsZero() {
			params.To = now
		}
		if params.To.Sub(params.From) > metricshistory.MaxRange {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("the range must not be longer than %d days", metricshistory.MaxRangeDays))
			return
		}
		history, historyErr := s.metricsHistory.GetTrend(r.Context(), params)
		if historyErr != nil {
			s.logger.Errorf("UI metrics history error: %v", historyErr)
			writeJSONError(w, http.StatusBadGateway, "cannot read the metric history from ClickHouse; see the service log")
			return
		}
		meta.Source = trendSourceClickHouse
		writeJSON(w, http.StatusOK, struct {
			*metricshistory.Report
			trendMeta
		}{history, meta})
		return
	}

	report, err := s.grpcServer.GetMetricsTrend(params.From, params.To)
	if err != nil {
		s.logger.Errorf("UI GetMetricsTrend error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	limitLiveTrend(report, params)
	writeJSON(w, http.StatusOK, struct {
		*storage.MetricsTrendReport
		trendMeta
	}{report, meta})
}

// limitLiveTrend applies scope, host and step, and keeps the number of points
// below the limit when the refresh interval is very short.
func limitLiveTrend(report *storage.MetricsTrendReport, params metricshistory.Params) {
	report.SelectScope(params.SegmentsOnly, params.Host)
	step := params.Step
	if len(report.Frames) > storage.MaxTrendPoints || step > 0 {
		length := time.Duration(0)
		if n := len(report.Frames); n > 1 {
			length = report.Frames[n-1].Time.Sub(report.Frames[0].Time)
		}
		step = max(step, metricshistory.PickStep(length, 0, 0))
	}
	if step.Seconds() > report.StepSeconds {
		report.Downsample(step)
	}
}

func parseTrendParams(query url.Values) (metricshistory.Params, error) {
	var params metricshistory.Params
	var err error
	if params.From, err = parseTrendTime(query.Get("from")); err != nil {
		return params, err
	}
	if params.To, err = parseTrendTime(query.Get("to")); err != nil {
		return params, err
	}
	if !params.From.IsZero() && !params.To.IsZero() && params.From.After(params.To) {
		return params, errors.New("from must not be after to")
	}
	if raw := query.Get("step"); raw != "" {
		seconds, stepErr := strconv.Atoi(raw)
		if stepErr != nil || seconds <= 0 || seconds > 24*3600 {
			return params, errors.New("step must be a number of seconds between 1 and 86400")
		}
		params.Step = time.Duration(seconds) * time.Second
	}
	switch scope := query.Get("scope"); scope {
	case "", "all":
	case "segments":
		params.SegmentsOnly = true
	default:
		return params, errors.New("scope must be all or segments")
	}
	params.Host = query.Get("host")
	return params, nil
}

// handleProcfsEvents handles the SSE stream. One event is emitted for each new
// procfs snapshot, with periodic comment heartbeats so client reconnects cleanly.
func (s *Server) handleProcfsEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.grpcServerReady(w) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	updates, cancel, err := s.grpcServer.SubscribeProcfsUpdates()
	if err != nil {
		s.logger.Errorf("UI procfs event subscription error: %v", err)
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	defer cancel()

	headers := w.Header()
	headers.Set("Content-Type", "text/event-stream")
	headers.Set("Cache-Control", "no-cache")
	headers.Set("Connection", "keep-alive")
	headers.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "retry: 5000\n\n: connected\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case stamp, ok := <-updates:
			if !ok {
				return
			}
			payload, _ := json.Marshal(map[string]interface{}{"time": stamp})
			if _, err := fmt.Fprintf(w, "event: metrics\ndata: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
