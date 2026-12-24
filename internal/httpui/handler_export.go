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
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/queryhistory"
)

const (
	maxHistoryExportRows = 10000
	historyExportTimeout = 5 * time.Minute

	// maxAuditFilterBytes bounds the filters copied to an audit entry.
	maxAuditFilterBytes = 500
)

// exportColumn is one CSV column. JSON exports have the whole row instead.
type exportColumn[T any] struct {
	name  string
	value func(row T) any
}

// exportTable describes one export.
type exportTable[T any] struct {
	name      string // "queries", "sessions" or "history"
	columns   []exportColumn[T]
	rows      iter.Seq2[T, error]
	truncated bool
}

// mapColumns returns CSV columns that read nested maps, for example
// "sessionKey.sessId".
func mapColumns(paths ...string) []exportColumn[map[string]any] {
	columns := make([]exportColumn[map[string]any], 0, len(paths))
	for _, path := range paths {
		keys := strings.Split(path, ".")
		columns = append(columns, exportColumn[map[string]any]{name: path, value: func(row map[string]any) any {
			for _, key := range keys[:len(keys)-1] {
				row, _ = row[key].(map[string]any)
			}
			return row[keys[len(keys)-1]]
		}})
	}
	return columns
}

var queryExportColumns = mapColumns(
	"queryKey.ssid", "queryKey.ccnt", "sessionKey.tmId", "user", "database", "status",
	"queryStart", "queryDurationSeconds", "rsgName", "queuedSeconds", "blockedBySessId", "spillBytes",
	"host", "pid", "state", "waitEventType", "waitEvent",
	"runningQueryLevel", "runningQuerySlices", "runningQueryError", "queryText",
)

var sessionExportColumns = mapColumns(
	"sessionKey.sessId", "sessionKey.tmId", "clusterId", "collectTime", "host", "pid", "user", "database",
	"applicationName", "clientAddr", "clientHostname", "clientPort",
	"backendStart", "xactStart", "queryStart", "stateChange", "state",
	"waiting", "waitingReason", "waitEventType", "waitEvent",
	"rsgId", "rsgName", "queuedSeconds",
	"blockedBySessId", "waitMode", "lockedItem", "lockedMode", "totalRunningTimeSeconds",
	"runningQuery.ssid", "runningQuery.ccnt", "runningQueryStatus",
	"runningQueryInfo.queryId", "runningQueryInfo.planId",
	"runningQueryLevel", "runningQuerySlices", "runningQueryError",
	"lastMetrics.cpuUsage", "lastMetrics.diskRead", "lastMetrics.diskWrite",
	"lastMetrics.spill.totalBytes", "runningQueryText",
)

type historyRow = *queryhistory.ExportRow

// The names match the JSON field names of queryhistory.ExportRow.
var historyExportColumns = []exportColumn[historyRow]{
	{"clusterId", func(r historyRow) any { return r.ClusterID }},
	{"hostname", func(r historyRow) any { return r.Hostname }},
	{"ssid", func(r historyRow) any { return r.SessID }},
	{"tmId", func(r historyRow) any { return r.TmID }},
	{"ccnt", func(r historyRow) any { return r.Ccnt }},
	{"queryId", func(r historyRow) any { return r.QueryID }},
	{"planId", func(r historyRow) any { return r.PlanID }},
	{"user", func(r historyRow) any { return r.UserName }},
	{"database", func(r historyRow) any { return r.DatabaseName }},
	{"rsgName", func(r historyRow) any { return r.RsgName }},
	{"statKind", func(r historyRow) any { return r.StatKind }},
	{"queryStatus", func(r historyRow) any { return r.QueryStatus }},
	{"startTime", func(r historyRow) any { return r.StartTime }},
	{"endTime", func(r historyRow) any { return r.EndTime }},
	{"collectTime", func(r historyRow) any { return r.CollectTime }},
	{"completed", func(r historyRow) any { return r.Completed }},
	{"querySlices", func(r historyRow) any { return r.QuerySlices }},
	{"calls", func(r historyRow) any { return r.Calls }},
	{"durationSeconds", func(r historyRow) any { return r.DurationSeconds }},
	{"totalRunningSeconds", func(r historyRow) any { return r.TotalRunningSeconds }},
	{"totalUserSeconds", func(r historyRow) any { return r.TotalUserSeconds }},
	{"totalKernelSeconds", func(r historyRow) any { return r.TotalKernelSeconds }},
	{"totalRss", func(r historyRow) any { return r.TotalRss }},
	{"totalVmPeakKb", func(r historyRow) any { return r.TotalVmPeakKb }},
	{"totalSpillTotalBytes", func(r historyRow) any { return r.TotalSpillTotalBytes }},
	{"totalReadBytes", func(r historyRow) any { return r.TotalReadBytes }},
	{"totalWriteBytes", func(r historyRow) any { return r.TotalWriteBytes }},
	{"totalNtuples", func(r historyRow) any { return r.TotalNtuples }},
	{"totalNloops", func(r historyRow) any { return r.TotalNloops }},
	{"planCost", func(r historyRow) any { return r.PlanCost }},
	{"errorMessage", func(r historyRow) any { return r.ErrorMessage }},
	{"queryText", func(r historyRow) any { return r.QueryText }},
}

// handleExportQueries handles GET /api/queries/export. It takes the filters of
// /api/queries and returns every match.
func (s *Server) handleExportQueries(w http.ResponseWriter, r *http.Request) {
	format, ok := exportFormat(w, r)
	if !ok || !s.grpcServerReady(w) {
		return
	}
	req, err := parseQueriesRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	states := s.grpcServer.ListQueries(r.Context(), req)
	writeExport(s, w, r, format, exportTable[map[string]any]{
		name:    "queries",
		columns: queryExportColumns,
		rows:    convertedRows(states, convertRunningQuery),
	})
}

// handleExportSessions handles GET /api/sessions/export. It takes the filters
// of /api/sessions and returns every match.
func (s *Server) handleExportSessions(w http.ResponseWriter, r *http.Request) {
	format, ok := exportFormat(w, r)
	if !ok || !s.grpcServerReady(w) {
		return
	}
	states, err := s.grpcServer.ListSessions(r.Context(), parseSessionsRequest(r))
	if err != nil {
		s.failExport(w, r, "sessions", format, err)
		return
	}
	writeExport(s, w, r, format, exportTable[map[string]any]{
		name:    "sessions",
		columns: sessionExportColumns,
		rows:    convertedRows(states, exportSession),
	})
}

// handleExportHistory handles GET /api/history/export. It takes the filters of
// /api/history/queries and returns the newest maxHistoryExportRows matches.
func (s *Server) handleExportHistory(w http.ResponseWriter, r *http.Request) {
	format, ok := exportFormat(w, r)
	if !ok {
		return
	}
	if s.exportHistory == nil {
		writeJSONError(w, http.StatusServiceUnavailable, historyNotConfiguredMessage)
		return
	}
	params, err := parseHistorySearchParams(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), historyExportTimeout)
	defer cancel()
	export, err := s.exportHistory(ctx, params, maxHistoryExportRows)
	if err != nil {
		s.failExport(w, r, "history", format, err)
		return
	}
	writeExport(s, w, r, format, exportTable[historyRow]{
		name:      "history",
		columns:   historyExportColumns,
		rows:      export.Rows,
		truncated: export.Truncated,
	})
}

// exportFormat checks the method and returns the requested format.
func exportFormat(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return "", false
	}
	switch format := r.URL.Query().Get("format"); format {
	case "", "csv":
		return "csv", true
	case "json":
		return "json", true
	default:
		writeJSONError(w, http.StatusBadRequest, "format must be csv or json")
		return "", false
	}
}

// exportSession is convertSessionState with 64-bit identifiers as strings, so
// that a JSON reader using doubles keeps them exact.
func exportSession(state *pbc.SessionState) map[string]any {
	row := convertSessionState(state)
	if info, _ := row["runningQueryInfo"].(map[string]any); info != nil {
		info["queryId"] = strconv.FormatUint(state.GetRunningQueryInfo().GetQueryId(), 10)
		info["planId"] = strconv.FormatUint(state.GetRunningQueryInfo().GetPlanId(), 10)
	}
	return row
}

func convertedRows(states []*pbc.SessionState, convert func(*pbc.SessionState) map[string]any) iter.Seq2[map[string]any, error] {
	return func(yield func(map[string]any, error) bool) {
		for _, state := range states {
			if row := convert(state); row != nil && !yield(row, nil) {
				return
			}
		}
	}
}

// failExport reports an error that happened before any output.
func (s *Server) failExport(w http.ResponseWriter, r *http.Request, name, format string, err error) {
	s.logger.Errorf("UI export of %s failed: %v", name, err)
	status, text := historySearchStatus(err), err.Error()
	if status == 0 {
		status, text = http.StatusInternalServerError, requestErrorText(r, err)
	}
	s.auditExport(r, name, format, 0, false, status)
	writeJSONError(w, status, text)
}

// writeExport streams the rows. When it cannot finish, it aborts the
// connection, so the client sees a failed download and not a short file.
func writeExport[T any](s *Server, w http.ResponseWriter, r *http.Request, format string, table exportTable[T]) {
	now := time.Now().UTC()
	contentType := "text/csv; charset=utf-8"
	if format == "json" {
		contentType = "application/json; charset=utf-8"
	}
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.%s"`, table.name, now.Format("20060102-150405"), format))
	header.Set("Cache-Control", "no-store")
	if table.truncated {
		header.Set("X-Truncated", "true")
	}

	var count int
	var err error
	if format == "json" {
		count, err = writeJSONRows(w, table, now)
	} else {
		count, err = writeCSVRows(w, table)
	}
	if err != nil {
		s.logger.Errorf("UI export of %s aborted after %d rows: %v", table.name, count, err)
		s.auditExport(r, table.name, format, count, table.truncated, http.StatusInternalServerError)
		panic(http.ErrAbortHandler)
	}
	s.auditExport(r, table.name, format, count, table.truncated, http.StatusOK)
}

func writeCSVRows[T any](w io.Writer, table exportTable[T]) (int, error) {
	writer := csv.NewWriter(w)
	record := make([]string, len(table.columns))
	for i, column := range table.columns {
		record[i] = column.name
	}
	if err := writer.Write(record); err != nil {
		return 0, err
	}
	count := 0
	for row, err := range table.rows {
		if err != nil {
			return count, err
		}
		for i, column := range table.columns {
			record[i] = csvCell(column.value(row))
		}
		if err := writer.Write(record); err != nil {
			return count, err
		}
		count++
	}
	writer.Flush()
	return count, writer.Error()
}

// writeJSONRows writes {"generatedAt", "truncated", "rows"} without holding all
// rows in memory.
func writeJSONRows[T any](w io.Writer, table exportTable[T], generatedAt time.Time) (int, error) {
	if _, err := fmt.Fprintf(w, `{"generatedAt":%q,"truncated":%t,"rows":[`, generatedAt.Format(time.RFC3339), table.truncated); err != nil {
		return 0, err
	}
	count := 0
	for row, err := range table.rows {
		if err != nil {
			return count, err
		}
		data, err := json.Marshal(row)
		if err != nil {
			return count, err
		}
		if count > 0 {
			data = append([]byte(",\n"), data...)
		}
		if _, err := w.Write(data); err != nil {
			return count, err
		}
		count++
	}
	_, err := io.WriteString(w, "]}\n")
	return count, err
}

// csvCell formats one value. Text that a spreadsheet would run as a formula
// gets a leading quote; numbers never do, so "-1" stays a number.
func csvCell(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
			return "'" + v
		}
		return v
	case *float64:
		if v == nil {
			return ""
		}
		return csvCell(*v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprint(v)
	}
}

func (s *Server) auditExport(r *http.Request, name, format string, rows int, truncated bool, status int) {
	user, role := "anonymous", "disabled"
	if identity, ok := authIdentityFromContext(r.Context()); ok {
		user, role = identity.Username, string(identity.Role)
	}
	s.recordAudit(audit.Entry{
		User: user, Role: role, Action: "export." + name,
		Target:  fmt.Sprintf("format=%s rows=%d truncated=%t filters=%q", format, rows, truncated, exportFilters(r.URL.Query())),
		Outcome: auditOutcome(status), Status: status, ClientIP: clientIP(r),
	})
}

func exportFilters(query url.Values) string {
	for _, name := range []string{"format", "page", "page_size", "page_token"} {
		query.Del(name)
	}
	filters := query.Encode()
	if len(filters) > maxAuditFilterBytes {
		filters = filters[:maxAuditFilterBytes] + "..."
	}
	return filters
}
