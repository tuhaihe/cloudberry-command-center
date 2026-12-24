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
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/recommendations"
)

type scannedDatabase struct {
	Database   string    `json:"database"`
	ScannedAt  time.Time `json:"scannedAt"`
	DurationMs int64     `json:"durationMs"`
	Tables     int       `json:"tables"`
	Warnings   []string  `json:"warnings"`
}

type recommendationsResponse struct {
	Thresholds config.RecommendationsConfig `json:"thresholds"`
	// Limits says whether the thresholds were changed in the UI.
	Limits          recommendations.LimitsState `json:"limits"`
	Counts          map[string]int              `json:"counts"`
	Recommendations []gp.Recommendation         `json:"recommendations"`
	Databases       []scannedDatabase           `json:"databases"`
	// DatabaseErrors lists databases that failed in the last run. What is
	// shown for them, if anything, is older.
	DatabaseErrors []gp.DatabaseError     `json:"databaseErrors"`
	Scan           recommendations.Status `json:"scan"`
}

// recommendationsReady reports whether the scan service is available, and
// writes an HTTP 503 response when it is not.
func (s *Server) recommendationsReady(w http.ResponseWriter) bool {
	if s.recommendationService == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "recommendations service is not configured")
		return false
	}
	return true
}

// handleGetRecommendations handles GET /api/recommendations. It returns the
// result of the last maintenance scan and never starts one.
func (s *Server) handleGetRecommendations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.recommendationsReady(w) {
		return
	}
	items, _ := s.recommendationService.Recommendations()
	scans, failures := s.recommendationService.Databases()
	thresholds, limits := s.recommendationService.Limits()
	response := recommendationsResponse{
		Thresholds:      thresholds,
		Limits:          limits,
		Counts:          make(map[string]int),
		Recommendations: items,
		Databases:       make([]scannedDatabase, 0, len(scans)),
		DatabaseErrors:  append([]gp.DatabaseError{}, failures...),
		Scan:            s.recommendationService.Status(),
	}
	for _, item := range items {
		response.Counts[item.Kind]++
	}
	for _, scan := range scans {
		tables := len(scan.Tables)
		for _, rest := range scan.Rest {
			tables += rest.Tables
		}
		response.Databases = append(response.Databases, scannedDatabase{
			Database: scan.Database, ScannedAt: scan.ScannedAt, DurationMs: scan.DurationMs,
			Tables: tables, Warnings: append([]string{}, scan.Warnings...),
		})
	}
	writeJSON(w, http.StatusOK, response)
}

// handleRunRecommendations handles POST /api/recommendations/run. The scan goes
// on after the response.
func (s *Server) handleRunRecommendations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.recommendationsReady(w) {
		return
	}
	user := ""
	if identity, ok := authIdentityFromContext(r.Context()); ok {
		user = identity.Username
	}
	err := s.recommendationService.Start(user)
	if errors.Is(err, recommendations.ErrRunning) {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, s.recommendationService.Status())
}

type scanScheduleRequest struct {
	recommendations.Schedule
	Version int `json:"version"`
}

func describeSchedule(schedule recommendations.Schedule) string {
	if !schedule.Enabled {
		return "off"
	}
	return schedule.Start + "-" + schedule.End
}

// handleSetScanSchedule handles POST /api/recommendations/schedule.
func (s *Server) handleSetScanSchedule(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.recommendationsReady(w) {
		return
	}
	var request scanScheduleRequest
	if !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	if _, _, err := config.ParseScanWindow(request.Start, request.End); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	old, err := s.recommendationService.SetSchedule(request.Schedule, request.Version)
	switch {
	case errors.Is(err, recommendations.ErrConflict):
		writeJSONError(w, http.StatusConflict, "someone else changed the schedule; reload it and try again")
	case errors.Is(err, recommendations.ErrNoStateFile):
		writeJSONError(w, http.StatusConflict, err.Error())
	case err != nil:
		s.logger.Errorf("UI SetScanSchedule error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "cannot save the schedule; see the service log")
	default:
		recordActionItems(w, []actionItem{{
			target: fmt.Sprintf("schedule old=%s new=%s", describeSchedule(old), describeSchedule(request.Schedule)),
			status: http.StatusOK,
		}})
		writeJSON(w, http.StatusOK, s.recommendationService.Status())
	}
}

type setRecommendationLimitsRequest struct {
	Version int `json:"version"`
	// Limits is null to go back to the values of the config file.
	Limits *recommendations.Limits `json:"limits"`
}

// handleSetRecommendationLimits handles POST /api/recommendations/limits. The
// next scan uses the new limits.
func (s *Server) handleSetRecommendationLimits(w http.ResponseWriter, r *http.Request) {
	if !s.recommendationsReady(w) {
		return
	}
	var request setRecommendationLimitsRequest
	if !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	before, after, err := s.recommendationService.SetLimits(request.Limits, request.Version, requestUser(r))
	switch {
	case errors.Is(err, recommendations.ErrInvalidLimits):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, recommendations.ErrConflict):
		writeJSONError(w, http.StatusConflict, "someone else changed the limits; reload them and try again")
	case errors.Is(err, recommendations.ErrNoStateFile):
		writeJSONError(w, http.StatusConflict, err.Error())
	case err != nil:
		s.logger.Errorf("UI SetRecommendationLimits error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "cannot save the limits; see the service log")
	default:
		recordActionItems(w, []actionItem{{target: "old=" + auditJSON(before) + " new=" + auditJSON(after), status: http.StatusOK}})
		_, state := s.recommendationService.Limits()
		writeJSON(w, http.StatusOK, state)
	}
}
