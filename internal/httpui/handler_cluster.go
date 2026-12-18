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
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

type SegmentInfoResponse struct {
	Dbid          int32  `json:"dbid"`
	Content       int32  `json:"content"`
	Role          string `json:"role"`          // 'p' for primary, 'm' for mirror
	PreferredRole string `json:"preferredRole"` // 'p' for primary, 'm' for mirror
	Mode          string `json:"mode"`          // 'c' for synchronized, 'r' for not in sync
	Status        string `json:"status"`        // 'u' for up, 'd' for down
	Port          int32  `json:"port"`
	Hostname      string `json:"hostname"`
	Address       string `json:"address"`
	DataDir       string `json:"datadir"`
}

type ClusterHealthResponse struct {
	Segments []SegmentInfoResponse `json:"segments"`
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
			Dbid:          seg.Dbid,
			Content:       seg.Content,
			Role:          seg.Role,
			PreferredRole: seg.PreferredRole,
			Mode:          seg.Mode,
			Status:        seg.Status,
			Port:          seg.Port,
			Hostname:      seg.Hostname,
			Address:       seg.Address,
			DataDir:       seg.DataDir,
		}
	}

	writeJSON(w, http.StatusOK, ClusterHealthResponse{Segments: segments})
}
