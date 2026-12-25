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
	"net/url"
	"strconv"
	"time"
	_ "time/tzdata" // time zones do not depend on the packages of the host

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	"github.com/apache/cloudberry-command-center/internal/usage"
)

const (
	usageNotConfiguredMessage = "Usage needs the query history: no enabled ClickHouse archive target is configured. Add a type: clickhouse target to writers.targets and restart the coordinator."

	usagePageSize    = 50
	maxUsagePageSize = 200
)

type usageSource interface {
	Report(ctx context.Context, p usage.Params) (*usage.Report, error)
	HistoryScope(ctx context.Context, from, to time.Time, f usage.Filter) (string, []any, error)
}

// SetUsageService attaches the optional usage reports from the query archive.
func (s *Server) SetUsageService(service *usage.Service) {
	if service != nil {
		s.usage = service
	}
}

type usageResponse struct {
	Available bool   `json:"available"`
	Message   string `json:"message,omitempty"`
	*usage.Report
	RowCount int `json:"rowCount"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
	MaxDays  int `json:"maxDays"`
	// Running is the number of queries that run now and are not in the report.
	Running *int `json:"running"`
}

// parseUsageFilter reads the exact names. The history search has other
// parameters with the same names, so it uses a prefix.
func parseUsageFilter(query url.Values, prefix string) usage.Filter {
	exact := func(name string) *string {
		name = prefix + name
		if !query.Has(name) {
			return nil
		}
		value := query.Get(name)
		return &value
	}
	return usage.Filter{
		Role: exact("role"), Database: exact("database"), ResourceGroup: exact("resource_group"),
		Application: exact("application"), RoleGroup: exact("role_group"),
	}
}

func parseUsagePeriod(query url.Values) (from, to time.Time, err error) {
	if from, err = time.Parse(time.RFC3339Nano, query.Get("from")); err != nil {
		return from, to, errors.New("from must be an RFC 3339 time")
	}
	if to, err = time.Parse(time.RFC3339Nano, query.Get("to")); err != nil {
		return from, to, errors.New("to must be an RFC 3339 time")
	}
	return from, to, nil
}

func parseUsageParams(query url.Values) (usage.Params, error) {
	params := usage.Params{GroupBy: usage.GroupBy(query.Get("group_by")), Filter: parseUsageFilter(query, ""), Location: time.UTC}
	if params.GroupBy == "" {
		params.GroupBy = usage.ByRole
	}
	var err error
	if params.From, params.To, err = parseUsagePeriod(query); err != nil {
		return params, err
	}
	if zone := query.Get("timezone"); zone != "" {
		if params.Location, err = usage.LoadLocation(zone); err != nil {
			return params, err
		}
	}
	return params, nil
}

// usageReport writes the error response itself and then returns nil.
func (s *Server) usageReport(w http.ResponseWriter, r *http.Request) *usage.Report {
	query := r.URL.Query()
	params, err := parseUsageParams(query)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return nil
	}
	report, err := s.usage.Report(r.Context(), params)
	if errors.Is(err, usage.ErrInvalid) {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return nil
	}
	if err != nil {
		s.logger.Errorf("UI usage report error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, requestErrorText(r, err))
		return nil
	}
	metric := query.Get("sort")
	if metric == "" {
		metric = usage.MetricNames[0]
	}
	report.Sort(metric, query.Get("order") == "asc")
	return report
}

// handleGetUsage handles GET /api/usage.
func (s *Server) handleGetUsage(w http.ResponseWriter, r *http.Request) {
	if s.usage == nil {
		writeJSON(w, http.StatusOK, usageResponse{Message: usageNotConfiguredMessage, MaxDays: usage.MaxRangeDays})
		return
	}
	page, size := 1, usagePageSize
	for name, target := range map[string]*int{"page": &page, "page_size": &size} {
		if value := r.URL.Query().Get(name); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 {
				writeJSONError(w, http.StatusBadRequest, name+" must be a positive integer")
				return
			}
			*target = parsed
		}
	}
	size = min(size, maxUsagePageSize)
	report := s.usageReport(w, r)
	if report == nil {
		return
	}
	response := usageResponse{
		Available: true, Report: report, RowCount: len(report.Rows), PageSize: size, MaxDays: usage.MaxRangeDays,
		// A page beyond the end, for example after a new filter, is the last one.
		Page: min(page, max(1, (len(report.Rows)+size-1)/size)),
	}
	start := (response.Page - 1) * size
	report.Rows = report.Rows[start:min(start+size, len(report.Rows))]
	if s.grpcServer != nil {
		queries, _ := s.grpcServer.ListQueries(r.Context(), &pbm.GetGPQueriesReq{RunningOnly: true})
		running := len(queries)
		response.Running = &running
	}
	writeJSON(w, http.StatusOK, response)
}

// handleExportUsage handles GET /api/usage/export. It takes the parameters of
// /api/usage and returns all rows.
func (s *Server) handleExportUsage(w http.ResponseWriter, r *http.Request) {
	format, ok := exportFormat(w, r)
	if !ok {
		return
	}
	if s.usage == nil {
		writeJSONError(w, http.StatusServiceUnavailable, usageNotConfiguredMessage)
		return
	}
	report := s.usageReport(w, r)
	if report == nil {
		return
	}
	var columns []exportColumn[usage.ExportRow]
	for _, column := range usage.ExportColumns() {
		columns = append(columns, exportColumn[usage.ExportRow]{column.Name, column.Value})
	}
	writeExport(s, w, r, format, exportTable[usage.ExportRow]{
		name: "usage", columns: columns,
		rows: func(yield func(usage.ExportRow, error) bool) {
			for row := range report.ExportRows() {
				if !yield(row, nil) {
					return
				}
			}
		},
	})
}

// usageHistoryScope limits a history search to the queries behind a number of
// the usage page, when the request has usage=true.
func (s *Server) usageHistoryScope(r *http.Request) (string, []any, error) {
	query := r.URL.Query()
	if s.usage == nil || query.Get("usage") != "true" {
		return "", nil, nil
	}
	if requestOwner(r) != "" {
		return "", nil, fmt.Errorf("%w: usage is not available for your role", errBadRequest)
	}
	from, to, err := parseUsagePeriod(query)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", errBadRequest, err)
	}
	return s.usage.HistoryScope(r.Context(), from, to, parseUsageFilter(query, "usage_"))
}
