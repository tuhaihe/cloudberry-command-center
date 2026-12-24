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
	"slices"
	"time"

	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/probes"
)

const (
	// probeListResults is the number of results per probe in the list.
	probeListResults = 60

	probesUnavailable       = "probe queries are not available"
	probeHistoryUnavailable = "Only the latest runs are kept in memory. Add a type: clickhouse target to writers.targets, run --migrate-only and restart the coordinator for a history."
)

// probeHistory reads the archived results of probes.
type probeHistory interface {
	GetProbeReport(ctx context.Context, probeID string, from, to time.Time, interval time.Duration) (*metricshistory.ProbeReport, error)
}

// SetProbes attaches the service that runs the probe queries.
func (s *Server) SetProbes(service *probes.Service) {
	s.probes = service
}

func (s *Server) probesReady(w http.ResponseWriter) bool {
	if s.probes == nil {
		writeJSONError(w, http.StatusServiceUnavailable, probesUnavailable)
		return false
	}
	return true
}

// handleGetProbes handles GET /api/probes.
func (s *Server) handleGetProbes(w http.ResponseWriter, r *http.Request) {
	if s.probesReady(w) {
		writeJSON(w, http.StatusOK, s.probes.View(probeListResults))
	}
}

type probeHistoryResponse struct {
	*metricshistory.ProbeReport
	Source string `json:"source"`
	// Note says why the range is not covered.
	Note string `json:"note,omitempty"`
}

// handleGetProbeHistory handles GET /api/probes/history?id=&from=&to=. Without
// ClickHouse it returns the runs that are in memory.
func (s *Server) handleGetProbeHistory(w http.ResponseWriter, r *http.Request) {
	if !s.probesReady(w) {
		return
	}
	query := r.URL.Query()
	from, err := parseTrendTime(query.Get("from"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	to, err := parseTrendTime(query.Get("to"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if to.IsZero() {
		to = time.Now()
	}
	if from.IsZero() {
		from = to.Add(-24 * time.Hour)
	}
	if from.After(to) || to.Sub(from) > metricshistory.MaxRange {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("from must not be after to, and the range must not be longer than %d days", metricshistory.MaxRangeDays))
		return
	}
	id := query.Get("id")
	views := s.probes.View(0).Probes
	index := slices.IndexFunc(views, func(probe probes.ProbeView) bool { return probe.ID == id })
	if index < 0 {
		writeJSONError(w, http.StatusNotFound, probes.ErrNotFound.Error())
		return
	}
	if s.probeHistory == nil {
		recent, recentErr := s.probes.Recent(id)
		if recentErr != nil {
			writeJSONError(w, http.StatusNotFound, recentErr.Error())
			return
		}
		writeJSON(w, http.StatusOK, probeHistoryResponse{
			ProbeReport: recentProbeReport(recent, from, to), Source: trendSourceMemory, Note: probeHistoryUnavailable,
		})
		return
	}
	interval := time.Duration(views[index].IntervalSeconds) * time.Second
	report, err := s.probeHistory.GetProbeReport(r.Context(), id, from, to, interval)
	if err != nil {
		s.logger.Errorf("UI probe history error: %v", err)
		writeJSONError(w, http.StatusBadGateway, "cannot read the probe history from ClickHouse; see the service log")
		return
	}
	writeJSON(w, http.StatusOK, probeHistoryResponse{ProbeReport: report, Source: trendSourceClickHouse})
}

// recentProbeReport has one point per run.
func recentProbeReport(results []probes.Result, from, to time.Time) *metricshistory.ProbeReport {
	report := &metricshistory.ProbeReport{Points: []metricshistory.ProbePoint{}, Failures: []metricshistory.ProbeFailure{}}
	for _, result := range results {
		if result.Time.Before(from) || result.Time.After(to) {
			continue
		}
		point := metricshistory.ProbePoint{Time: result.Time, AverageMs: result.ElapsedMs, MaxMs: result.ElapsedMs, Runs: 1}
		switch result.Status {
		case probes.StatusFailed:
			point.Failed = 1
			report.Failures = append(report.Failures, metricshistory.ProbeFailure{Time: result.Time, Error: result.Error})
		case probes.StatusSkipped:
			point.Skipped = 1
		}
		report.Points = append(report.Points, point)
	}
	slices.Reverse(report.Failures)
	return report
}

// probeInput holds the fields of a probe that a user may set.
type probeInput struct {
	ID              string  `json:"id,omitempty"`
	Name            string  `json:"name"`
	Database        string  `json:"database"`
	SQL             string  `json:"sql"`
	IntervalSeconds int64   `json:"intervalSeconds"`
	TimeoutSeconds  int64   `json:"timeoutSeconds"`
	SlowSeconds     float64 `json:"slowSeconds"`
	Enabled         bool    `json:"enabled"`
}

type saveProbeRequest struct {
	Version int64      `json:"version"`
	Probe   probeInput `json:"probe"`
}

type deleteProbeRequest struct {
	Version int64  `json:"version"`
	ID      string `json:"id"`
}

func probeForAudit(probe probes.Probe) *probeInput {
	return &probeInput{
		Name: probe.Name, Database: probe.Database, SQL: probe.SQL, IntervalSeconds: probe.IntervalSeconds,
		TimeoutSeconds: probe.TimeoutSeconds, SlowSeconds: probe.SlowSeconds, Enabled: probe.Enabled,
	}
}

// handleSaveProbe handles POST /api/probes/save. It creates a probe when the
// request has no id.
func (s *Server) handleSaveProbe(w http.ResponseWriter, r *http.Request) {
	var request saveProbeRequest
	if !s.probesReady(w) || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	in := request.Probe
	previous, saved, err := s.probes.Save(probes.Probe{
		ID: in.ID, Name: in.Name, Database: in.Database, SQL: in.SQL, IntervalSeconds: in.IntervalSeconds,
		TimeoutSeconds: in.TimeoutSeconds, SlowSeconds: in.SlowSeconds, Enabled: in.Enabled,
	}, request.Version, requestUser(r))
	if err != nil {
		s.finishProbeChange(w, in.ID, nil, nil, err)
		return
	}
	var before *probeInput
	if previous != nil {
		before = probeForAudit(*previous)
	}
	s.finishProbeChange(w, saved.ID, before, probeForAudit(saved), nil)
}

// handleDeleteProbe handles POST /api/probes/delete.
func (s *Server) handleDeleteProbe(w http.ResponseWriter, r *http.Request) {
	var request deleteProbeRequest
	if !s.probesReady(w) || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	removed, err := s.probes.Delete(request.ID, request.Version)
	s.finishProbeChange(w, request.ID, probeForAudit(removed), nil, err)
}

// finishProbeChange writes the response of a change and its audit text.
func (s *Server) finishProbeChange(w http.ResponseWriter, id string, before, after *probeInput, err error) {
	status, target := http.StatusOK, fmt.Sprintf("probe=%.64q", id)
	var invalid probes.InvalidError
	switch {
	case err == nil:
		target += " old=" + probeAuditJSON(before) + " new=" + probeAuditJSON(after)
	case errors.As(err, &invalid):
		status = http.StatusBadRequest
	case errors.Is(err, probes.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, probes.ErrConflict), errors.Is(err, probes.ErrReadOnly):
		status = http.StatusConflict
	default:
		s.logger.Errorf("change probe: %v", err)
		status, err = http.StatusInternalServerError, errors.New("the probe could not be saved, see the server log")
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, status, map[string]string{"id": id})
}

func probeAuditJSON(probe *probeInput) string {
	if probe == nil {
		return "none"
	}
	data, err := json.Marshal(probe)
	if err != nil {
		return "unknown"
	}
	return string(data)
}
