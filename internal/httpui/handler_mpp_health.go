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
	"net/http"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

// handleGetClusterXIDAge serves GET /api/cluster/xid-age.
func (s *Server) handleGetClusterXIDAge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	report, err := gp.GetClusterXIDAge(ctx, 30*time.Second)
	if err != nil {
		s.logger.Errorf("UI GetClusterXIDAge error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// handleGetClusterReplication serves GET /api/cluster/replication.
func (s *Server) handleGetClusterReplication(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	report, err := gp.GetClusterReplication(ctx, 10*time.Second)
	if err != nil {
		s.logger.Errorf("UI GetClusterReplication error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

type clusterVacuumResponse struct {
	GeneratedAt       time.Time               `json:"generatedAt"`
	InProgress        int                     `json:"inProgress"`
	AutovacuumWorkers int                     `json:"autovacuumWorkers"`
	Progress          []gp.VacuumProgressItem `json:"progress"`
	Backlog           []gp.Recommendation     `json:"backlog"`
	BacklogTotal      int                     `json:"backlogTotal"`
	BacklogFromCache  bool                    `json:"backlogFromCache"`
	BacklogError      string                  `json:"backlogError,omitempty"`
}

// handleGetClusterVacuum serves GET /api/cluster/vacuum. It combines current
// per-segment pg_stat_progress_vacuum rows with the existing cached
// recommendations' VACUUM backlog. A recommendation scan failure does not hide
// the live progress data.
func (s *Server) handleGetClusterVacuum(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	progress, err := gp.GetVacuumProgress(ctx, 10*time.Second)
	if err != nil {
		s.logger.Errorf("UI GetVacuumProgress error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp := clusterVacuumResponse{
		GeneratedAt:       progress.GeneratedAt,
		InProgress:        progress.InProgress,
		AutovacuumWorkers: progress.AutovacuumWorkers,
		Progress:          progress.Progress,
		Backlog:           make([]gp.Recommendation, 0),
		BacklogTotal:      0,
	}

	if s.recommendationService == nil {
		resp.BacklogError = "recommendations service is not configured"
		writeJSON(w, http.StatusOK, resp)
		return
	}
	force := r.URL.Query().Get("refresh") == "true" || r.URL.Query().Get("refresh") == "1"
	result, recErr := s.recommendationService.Get(ctx, force)
	if recErr != nil {
		s.logger.Warnf("UI vacuum backlog query error: %v", recErr)
		resp.BacklogError = recErr.Error()
		writeJSON(w, http.StatusOK, resp)
		return
	}
	for _, rec := range result.Snapshot.Recommendations {
		if rec.Kind == "VACUUM" {
			resp.Backlog = append(resp.Backlog, rec)
		}
	}
	resp.BacklogTotal = len(resp.Backlog)
	resp.BacklogFromCache = result.FromCache
	writeJSON(w, http.StatusOK, resp)
}
