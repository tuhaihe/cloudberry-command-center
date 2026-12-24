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

	"github.com/apache/cloudberry-command-center/internal/gp"
)

type SegmentInfoResponse struct {
	Dbid          int32  `json:"dbid"`
	Content       int32  `json:"content"`
	Role          string `json:"role"`          // 'p' for primary, 'm' for mirror
	PreferredRole string `json:"preferredRole"` // 'p' for primary, 'm' for mirror
	Mode          string `json:"mode"`          // 's' for synchronized, 'n' for not in sync
	Status        string `json:"status"`        // 'u' for up, 'd' for down
	Port          int32  `json:"port"`
	Hostname      string `json:"hostname"`
	Address       string `json:"address"`
	DataDir       string `json:"datadir"`
}

type ClusterHealthResponse struct {
	Segments []SegmentInfoResponse `json:"segments"`
}

// handleGetClusterInfo handles GET /api/cluster/info.
func (s *Server) handleGetClusterInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	version, err := gp.GetVersion(ctx)
	if err != nil {
		s.logger.Errorf("UI GetVersion error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("error: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, gp.ParseDatabaseInfo(version.Version))
}

// handleGetClusterHealth handles GET /api/cluster/health
func (s *Server) handleGetClusterHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Get segment configuration from database
	segmentConfig, err := gp.GetSegmentConfig(ctx, 1*time.Minute)
	if err != nil {
		s.logger.Errorf("UI GetSegmentConfig error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("error: %v", err))
		return
	}

	// Convert to response format
	segments := make([]SegmentInfoResponse, len(segmentConfig))
	for i, seg := range segmentConfig {
		segments[i] = SegmentInfoResponse{
			Dbid:          int32(seg.DBID),
			Content:       int32(seg.Content),
			Role:          seg.Role,
			PreferredRole: seg.PreferredRole,
			Mode:          seg.Mode,
			Status:        seg.Status,
			Port:          int32(seg.Port),
			Hostname:      seg.Hostname,
			Address:       seg.Address,
			DataDir:       seg.Datadir,
		}
	}

	writeJSON(w, http.StatusOK, ClusterHealthResponse{Segments: segments})
}

const maxFailoverPageSize = 200

// handleGetFailoverHistory handles
// GET /api/cluster/failover-history?from=&to=&page=&page_size=.
func (s *Server) handleGetFailoverHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	query := r.URL.Query()
	from, fromErr := timeParam(query, "from")
	to, toErr := timeParam(query, "to")
	page, pageErr := positiveIntParam(query, "page", 1)
	pageSize, sizeErr := positiveIntParam(query, "page_size", 50)
	if err := errors.Join(fromErr, toErr, pageErr, sizeErr); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		writeJSONError(w, http.StatusBadRequest, "from must not be after to")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	history, err := gp.GetFailoverHistory(ctx, from, to, page, min(pageSize, maxFailoverPageSize))
	if err != nil {
		s.logger.Errorf("UI GetFailoverHistory error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "cannot read the failover history: check that the coordinator is up, and see the Command Center log")
		return
	}
	writeJSON(w, http.StatusOK, history)
}

func timeParam(query url.Values, name string) (time.Time, error) {
	raw := query.Get(name)
	if raw == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 time", name)
	}
	return parsed, nil
}

func positiveIntParam(query url.Values, name string, fallback int64) (int64, error) {
	raw := query.Get(name)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return parsed, nil
}
