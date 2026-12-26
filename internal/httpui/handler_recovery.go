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

	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/apache/cloudberry-command-center/internal/recovery"
)

// SetRecovery attaches the service that brings segments and the standby back.
func (s *Server) SetRecovery(service *recovery.Service) { s.recovery = service }

func (s *Server) recoveryReady(w http.ResponseWriter) bool {
	if s.recovery == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "segment recovery is not initialized")
		return false
	}
	return true
}

func (s *Server) handleGetRecovery(w http.ResponseWriter, r *http.Request) {
	if !s.recoveryReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	state, err := s.recovery.State(ctx)
	if err != nil {
		s.writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handlePreviewRecovery(w http.ResponseWriter, r *http.Request) {
	var request recovery.Request
	if !s.recoveryReady(w) || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	// It connects to hosts that the user names, so somebody must be logged in.
	if _, ok := authIdentityFromContext(r.Context()); !ok {
		writeJSONError(w, http.StatusForbidden, "a preview needs auth.enabled in the config file")
		return
	}
	preview, _, err := s.recovery.Prepare(r.Context(), request)
	if err != nil {
		s.writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

type startRecoveryRequest struct {
	recovery.Request
	Hash    string `json:"hash"`
	Confirm string `json:"confirm"`
	Reason  string `json:"reason"`
}

func (s *Server) handleStartRecovery(w http.ResponseWriter, r *http.Request) {
	recordActionItems(w, []actionItem{{target: "recovery", status: http.StatusBadRequest}})
	var request startRecoveryRequest
	if !s.recoveryReady(w) || !s.operationsReady(w) || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	kind := request.Kind()
	if kind == "" {
		writeJSONError(w, http.StatusBadRequest, "there is no such action")
		return
	}
	target := fmt.Sprintf("%s segments=%v standby=%q", request.Action, request.DBIDs, request.StandbyHost)
	s.startOperation(w, r, kind, target, func(ctx context.Context) (operations.Spec, error) {
		preview, spec, err := s.recovery.Prepare(ctx, request.Request)
		if err != nil {
			return operations.Spec{}, err
		}
		if err = preview.Check(request.Hash, request.Confirm); err != nil {
			return operations.Spec{}, err
		}
		spec.Reason = request.Reason
		return spec, nil
	})
}
