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
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/recommendations"
)

const (
	defaultActivityDays = 30
	defaultGrowthDays   = 30
	maxHistoryDays      = 400
	defaultTablePage    = 20
	maxTablePage        = 200

	sizeHistoryUnavailable = "Growth needs the size history in ClickHouse. Add a type: clickhouse target to writers.targets, run --migrate-only and restart the coordinator."
	sizeHistoryOutdated    = "The ClickHouse schema is older than this Command Center. Run --migrate-only."
)

// tableHistory reads sizes over time from ClickHouse.
type tableHistory interface {
	TableGrowth(ctx context.Context, q metricshistory.GrowthQuery) (*metricshistory.GrowthReport, error)
	TableHistory(ctx context.Context, database, schema, table string, since time.Time) ([]metricshistory.SizePoint, error)
	DiskForecasts(ctx context.Context) ([]metricshistory.DiskForecast, error)
}

// queryInt reads an integer parameter between lowest and highest.
func queryInt(query url.Values, name string, fallback, lowest, highest int) (int, error) {
	raw := query.Get(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < lowest || value > highest {
		return 0, fmt.Errorf("%s must be a number from %d to %d", name, lowest, highest)
	}
	return value, nil
}

func queryPage(query url.Values) (page, pageSize int, err error) {
	if page, err = queryInt(query, "page", 1, 1, 1_000_000); err != nil {
		return 0, 0, err
	}
	pageSize, err = queryInt(query, "pageSize", defaultTablePage, 1, maxTablePage)
	return page, pageSize, err
}

func parseActivityQuery(query url.Values) (recommendations.ActivityQuery, error) {
	q := recommendations.ActivityQuery{
		Database: query.Get("database"), Search: query.Get("search"), Use: query.Get("use"),
		Sort: query.Get("sort"), Desc: query.Get("order") != "asc",
	}
	if !slices.Contains([]string{"", recommendations.UseCold, recommendations.UseUnclear, recommendations.UseRead}, q.Use) {
		return q, fmt.Errorf("use must be cold, unclear or read")
	}
	if !slices.Contains([]string{"", "size", "lastRead", "lastWrite", "name"}, q.Sort) {
		return q, fmt.Errorf("sort must be size, lastRead, lastWrite or name")
	}
	var err error
	if q.Days, err = queryInt(query, "days", defaultActivityDays, 1, 3650); err != nil {
		return q, err
	}
	if raw := query.Get("minBytes"); raw != "" {
		if q.MinBytes, err = strconv.ParseInt(raw, 10, 64); err != nil || q.MinBytes < 0 {
			return q, fmt.Errorf("minBytes must be a number of bytes")
		}
	}
	q.Page, q.PageSize, err = queryPage(query)
	return q, err
}

// handleGetTableActivity handles GET /api/tables/activity: when the largest
// tables were read and written, from the last maintenance scan.
func (s *Server) handleGetTableActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.recommendationsReady(w) {
		return
	}
	q, err := parseActivityQuery(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.recommendationService.TableActivity(q))
}

// historyState says whether ClickHouse has sizes over time.
type historyState struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

func (s *Server) historyState(err error) historyState {
	switch {
	case s.tableHistory == nil:
		return historyState{Reason: sizeHistoryUnavailable}
	case metricshistory.SchemaOutdated(err):
		return historyState{Reason: sizeHistoryOutdated}
	default:
		return historyState{Available: true}
	}
}

type growthResponse struct {
	*metricshistory.GrowthReport
	Days    int          `json:"days"`
	History historyState `json:"history"`
}

// handleGetTableGrowth handles GET /api/tables/growth.
func (s *Server) handleGetTableGrowth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	query := r.URL.Query()
	days, err := queryInt(query, "days", defaultGrowthDays, 1, maxHistoryDays)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, pageSize, err := queryPage(query)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	response := growthResponse{Days: days, GrowthReport: &metricshistory.GrowthReport{
		Databases: make([]metricshistory.Growth, 0), Points: make([]metricshistory.SizePoint, 0),
		Items: make([]metricshistory.Growth, 0), Page: page, PageSize: pageSize,
	}}
	if s.tableHistory != nil {
		report, growthErr := s.tableHistory.TableGrowth(r.Context(), metricshistory.GrowthQuery{
			Since: time.Now().AddDate(0, 0, -days), Database: query.Get("database"), Search: query.Get("search"),
			Page: page, PageSize: pageSize,
		})
		if growthErr != nil && !metricshistory.SchemaOutdated(growthErr) {
			s.logger.Errorf("UI table growth error: %v", growthErr)
			writeJSONError(w, http.StatusBadGateway, "cannot read the size history from ClickHouse; see the service log")
			return
		}
		err = growthErr
		if report != nil {
			response.GrowthReport = report
		}
	}
	response.History = s.historyState(err)
	writeJSON(w, http.StatusOK, response)
}

type tableHistoryResponse struct {
	// Use is nil when the last scan does not list the table.
	Use     *recommendations.TableUse  `json:"use"`
	Points  []metricshistory.SizePoint `json:"points"`
	Days    int                        `json:"days"`
	History historyState               `json:"history"`
}

// handleGetTableHistory handles GET /api/tables/history: the use and the sizes
// of one table.
func (s *Server) handleGetTableHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	query := r.URL.Query()
	database, schema, table := query.Get("database"), query.Get("schema"), query.Get("table")
	if database == "" || schema == "" || table == "" {
		writeJSONError(w, http.StatusBadRequest, "database, schema and table are required")
		return
	}
	days, err := queryInt(query, "days", defaultGrowthDays, 1, maxHistoryDays)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	response := tableHistoryResponse{Days: days, Points: make([]metricshistory.SizePoint, 0)}
	if s.recommendationService != nil {
		response.Use = s.recommendationService.Table(database, schema, table, days)
	}
	if s.tableHistory != nil {
		points, historyErr := s.tableHistory.TableHistory(r.Context(), database, schema, table, time.Now().AddDate(0, 0, -days))
		if historyErr != nil && !metricshistory.SchemaOutdated(historyErr) {
			s.logger.Errorf("UI table history error: %v", historyErr)
			writeJSONError(w, http.StatusBadGateway, "cannot read the size history from ClickHouse; see the service log")
			return
		}
		err = historyErr
		if points != nil {
			response.Points = points
		}
	}
	response.History = s.historyState(err)
	writeJSON(w, http.StatusOK, response)
}
