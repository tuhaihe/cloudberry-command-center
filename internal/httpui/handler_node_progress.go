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
	"net/http"
	"time"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/nodeprogress"
)

const nodeProgressTimeout = 10 * time.Second

type nodeProgressFunc func(ctx context.Context, ssid, ccnt int32, owner string) (*nodeprogress.Progress, error)

// SetNodeProgress switches on GET /api/query/{ssid}/{ccnt}/node-progress.
func (s *Server) SetNodeProgress(sample nodeProgressFunc) {
	s.nodeProgress = sample
}

// handleGetNodeProgress samples the query. It runs only on request, so a query
// is sampled only while someone looks at it.
func (s *Server) handleGetNodeProgress(w http.ResponseWriter, r *http.Request, ssid, ccnt int32) {
	if s.nodeProgress == nil {
		writeJSON(w, http.StatusOK, nodeprogress.Progress{Status: nodeprogress.StatusDisabled, Nodes: []nodeprogress.Node{}})
		return
	}
	// Finish the sample when the client goes away: interrupting pg_query_state
	// halfway can disturb the query, and others may wait for the same answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), nodeProgressTimeout)
	defer cancel()
	progress, err := s.nodeProgress(ctx, ssid, ccnt, nodeProgressOwner(r))
	switch {
	case errors.Is(err, nodeprogress.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case err != nil:
		s.logger.Errorf("UI node progress error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "cannot read the plan node progress; see the server log")
	default:
		writeJSON(w, http.StatusOK, progress)
	}
}

// nodeProgressOwner returns the user whose queries the request may see, or ""
// for all. A role below basic sees only its own queries.
func nodeProgressOwner(r *http.Request) string {
	identity, ok := authIdentityFromContext(r.Context())
	if !ok || identity.Role == authn.RoleBasic || identity.Role.CanOperate() {
		return ""
	}
	return identity.Username
}
