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

	"github.com/apache/cloudberry-command-center/internal/workload"
)

type workloadQueuesResponse struct {
	Mode        string                   `json:"mode"`
	Supported   bool                     `json:"supported"`
	Queues      []workload.ResourceQueue `json:"queues"`
	GeneratedAt time.Time                `json:"generatedAt"`
	Message     string                   `json:"message,omitempty"`
}

func (s *Server) handleGetWorkloadQueues(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	mode, err := s.resourceManager(ctx)
	if err != nil {
		s.logger.Errorf("workload resource manager lookup: %v", err)
		writeJSONError(w, http.StatusServiceUnavailable, "could not determine cluster resource manager")
		return
	}
	if mode != "queue" {
		writeJSON(w, http.StatusOK, workloadQueuesResponse{
			Mode:        mode,
			Supported:   false,
			Queues:      []workload.ResourceQueue{},
			GeneratedAt: time.Now(),
			Message:     "This cluster does not use resource queues.",
		})
		return
	}
	queues, err := workload.ListQueues(ctx, s.pgConfig)
	if err != nil {
		s.logger.Errorf("workload list resource queues: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to query resource queues")
		return
	}
	writeJSON(w, http.StatusOK, workloadQueuesResponse{
		Mode:        mode,
		Supported:   true,
		Queues:      queues,
		GeneratedAt: time.Now(),
	})
}
