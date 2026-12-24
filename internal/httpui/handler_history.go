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
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/queryhistory"
)

var errBadRequest = errors.New("bad request")

const historyNotConfiguredMessage = "Query history is unavailable: no enabled ClickHouse archive target is configured. Add a type: clickhouse target to writers.targets and restart the coordinator."

type historySearchResponse struct {
	Available bool                        `json:"available"`
	Message   string                      `json:"message,omitempty"`
	Queries   []queryhistory.QuerySummary `json:"queries"`
	Total     uint64                      `json:"total"`
	Page      int                         `json:"page"`
	PageSize  int                         `json:"pageSize"`
}

type historyDetailResponse struct {
	Query *queryhistory.QueryDetail `json:"query"`
}

func parseHistorySearchParams(r *http.Request) (queryhistory.SearchParams, error) {
	q := r.URL.Query()
	p := queryhistory.SearchParams{
		User:          strings.TrimSpace(q.Get("user")),
		Database:      strings.TrimSpace(q.Get("database")),
		Status:        strings.TrimSpace(q.Get("status")),
		StatKind:      strings.TrimSpace(q.Get("stat_kind")),
		QueryText:     strings.TrimSpace(q.Get("q")),
		QueryPattern:  q.Get("q_regex"), // a space at the end is part of the pattern
		Application:   strings.TrimSpace(q.Get("application")),
		ErrorText:     strings.TrimSpace(q.Get("error")),
		ResourceGroup: strings.TrimSpace(q.Get("rsgname")),
		ShowSystem:    false,
		Owner:         requestOwner(r),
	}

	err := queryhistory.ValidatePattern(p.QueryPattern)
	if err != nil {
		return p, err
	}
	if value := strings.TrimSpace(q.Get("from")); value != "" {
		p.From, err = time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return p, fmt.Errorf("invalid from time: %w", err)
		}
	}
	if value := strings.TrimSpace(q.Get("to")); value != "" {
		p.To, err = time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return p, fmt.Errorf("invalid to time: %w", err)
		}
	}
	if !p.From.IsZero() && !p.To.IsZero() && p.From.After(p.To) {
		return p, fmt.Errorf("from must not be after to")
	}

	for name, target := range map[string]**float64{
		"min_duration_sec": &p.MinDurationSeconds,
		"max_duration_sec": &p.MaxDurationSeconds,
		"min_cpu_sec":      &p.MinCPUSeconds,
		"min_plan_cost":    &p.MinPlanCost,
	} {
		if *target, err = parseNonNegativeFloat(q, name); err != nil {
			return p, err
		}
	}
	for name, target := range map[string]**uint64{
		"min_peak_memory_kb":   &p.MinPeakMemoryKB,
		"min_spill_bytes":      &p.MinSpillBytes,
		"min_disk_read_bytes":  &p.MinDiskReadBytes,
		"min_disk_write_bytes": &p.MinDiskWriteBytes,
	} {
		if *target, err = parseNonNegativeInt(q, name); err != nil {
			return p, err
		}
	}
	if p.MinDurationSeconds != nil && p.MaxDurationSeconds != nil &&
		*p.MinDurationSeconds > *p.MaxDurationSeconds {
		return p, fmt.Errorf("min_duration_sec must not be greater than max_duration_sec")
	}

	if value := q.Get("show_system"); value != "" {
		parsed, parseErr := strconv.ParseBool(value)
		if parseErr != nil {
			return p, fmt.Errorf("invalid show_system: %w", err)
		}
		p.ShowSystem = parsed
	}

	parseInt := func(name string, fallback int) (int, error) {
		value := strings.TrimSpace(q.Get(name))
		if value == "" {
			return fallback, nil
		}
		parsed, parseErr := strconv.Atoi(value)
		if parseErr != nil || parsed <= 0 {
			return fallback, fmt.Errorf("%s must be a positive integer", name)
		}
		return parsed, nil
	}
	if p.Page, err = parseInt("page", 1); err != nil {
		return p, err
	}
	if p.PageSize, err = parseInt("page_size", 50); err != nil {
		return p, err
	}
	return p, nil
}

// historySearchStatus returns the HTTP status of an error whose text is made
// for the user and names no object, or 0.
func historySearchStatus(err error) int {
	switch {
	case errors.Is(err, queryhistory.ErrInvalidPattern):
		return http.StatusBadRequest
	case errors.Is(err, queryhistory.ErrSearchTimeout):
		return http.StatusGatewayTimeout
	default:
		return 0
	}
}

// historySearchParams adds the limits of a link from the usage page.
func (s *Server) historySearchParams(r *http.Request) (queryhistory.SearchParams, error) {
	p, err := parseHistorySearchParams(r)
	if err != nil {
		return p, fmt.Errorf("%w: %w", errBadRequest, err)
	}
	p.Scope, p.ScopeArgs, err = s.usageHistoryScope(r)
	if p.Scope != "" {
		p.From, p.To, p.ShowSystem = time.Time{}, time.Time{}, true
	}
	return p, err
}

// writeHistoryParamsError tells a bad request from a failed lookup.
func (s *Server) writeHistoryParamsError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errBadRequest) {
		writeJSONError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	s.logger.Errorf("UI query history search error: %v", err)
	writeJSONError(w, http.StatusInternalServerError, requestErrorText(r, err))
}

// handleGetHistoryQueries handles GET /api/history/queries.
func (s *Server) handleGetHistoryQueries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if s.history == nil {
		writeJSON(w, http.StatusOK, historySearchResponse{
			Available: false,
			Message:   historyNotConfiguredMessage,
			Queries:   make([]queryhistory.QuerySummary, 0),
			Page:      1,
			PageSize:  50,
		})
		return
	}

	params, err := s.historySearchParams(r)
	if err != nil {
		s.writeHistoryParamsError(w, r, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := s.history.Search(ctx, params)
	if status := historySearchStatus(err); status != 0 {
		writeJSONError(w, status, err.Error())
		return
	}
	if err != nil {
		s.logger.Errorf("UI query history search error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, requestErrorText(r, err))
		return
	}

	writeJSON(w, http.StatusOK, historySearchResponse{
		Available: true,
		Queries:   result.Queries,
		Total:     result.Total,
		Page:      result.Page,
		PageSize:  result.PageSize,
	})
}

func parseHistoryDetailParams(r *http.Request) (queryhistory.DetailParams, error) {
	q := r.URL.Query()
	p := queryhistory.DetailParams{
		QueryID:  strings.TrimSpace(q.Get("query_id")),
		PlanID:   strings.TrimSpace(q.Get("plan_id")),
		StatKind: strings.TrimSpace(q.Get("stat_kind")),
		AggKey:   strings.TrimSpace(q.Get("agg_key")),
		Owner:    requestOwner(r),
	}

	parseUint := func(name string, required bool) (uint64, error) {
		value := strings.TrimSpace(q.Get(name))
		if value == "" {
			if required {
				return 0, fmt.Errorf("%s is required", name)
			}
			return 0, nil
		}
		parsed, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be an unsigned integer", name)
		}
		return parsed, nil
	}

	var err error
	if p.SessID, err = parseUint("ssid", true); err != nil {
		return p, err
	}
	if p.TmID, err = parseUint("tm_id", true); err != nil {
		return p, err
	}
	if p.Ccnt, err = parseUint("ccnt", true); err != nil {
		return p, err
	}
	if p.QueryID == "" || p.PlanID == "" {
		return p, fmt.Errorf("query_id and plan_id are required")
	}

	collectTime := strings.TrimSpace(q.Get("collect_time"))
	if collectTime == "" {
		return p, fmt.Errorf("collect_time is required")
	}
	if p.CollectTime, err = time.Parse(time.RFC3339Nano, collectTime); err != nil {
		return p, fmt.Errorf("invalid collect_time: %w", err)
	}
	return p, nil
}

// handleGetHistoryQuery handles GET /api/history/query.
func (s *Server) handleGetHistoryQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.history == nil {
		writeJSONError(w, http.StatusServiceUnavailable, historyNotConfiguredMessage)
		return
	}

	params, err := parseHistoryDetailParams(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	detail, err := s.history.Detail(ctx, params)
	if err != nil {
		if errors.Is(err, queryhistory.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "historical query not found")
			return
		}
		s.logger.Errorf("UI query history detail error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, requestErrorText(r, err))
		return
	}
	writeJSON(w, http.StatusOK, historyDetailResponse{Query: detail})
}
