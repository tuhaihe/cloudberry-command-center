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
	"strconv"
	"strings"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// SetOperations attaches the service that runs utilities of the cluster.
func (s *Server) SetOperations(service *operations.Service) { s.operations = service }

func (s *Server) operationsReady(w http.ResponseWriter) bool {
	if s.operations == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "cluster operations are not initialized")
		return false
	}
	return true
}

func (s *Server) writeOperationError(w http.ResponseWriter, err error) int {
	status := http.StatusInternalServerError
	var invalid operations.InvalidError
	var busy operations.BusyError
	var unavailable operations.UnavailableError
	switch {
	case errors.As(err, &invalid):
		status = http.StatusBadRequest
	case errors.Is(err, operations.ErrDisabled):
		status = http.StatusForbidden
	case errors.Is(err, operations.ErrNotFound):
		status = http.StatusNotFound
	case errors.As(err, &busy), errors.Is(err, operations.ErrChanged):
		status = http.StatusConflict
	case errors.As(err, &unavailable):
		status = http.StatusServiceUnavailable
	default:
		s.logger.Errorf("UI cluster operation error: %v", err)
	}
	writeJSONError(w, status, err.Error())
	return status
}

// publicOperation leaves out the commands for a user who may not see the log.
// They have the same names of hosts and tables.
func publicOperation(r *http.Request, op operations.Operation) operations.Operation {
	identity, ok := authIdentityFromContext(r.Context())
	if ok && (identity.Role == authn.RoleOperator || identity.Role == authn.RoleAdmin) {
		return op
	}
	for i := range op.Steps {
		op.Steps[i].Command = ""
	}
	return op
}

func (s *Server) handleGetOperations(w http.ResponseWriter, r *http.Request) {
	if !s.operationsReady(w) {
		return
	}
	list := s.operations.List()
	for i := range list {
		list[i] = publicOperation(r, list[i])
	}
	writeJSON(w, http.StatusOK, struct {
		operations.Status
		Operations []operations.Operation `json:"operations"`
	}{s.operations.Status(r.Context()), list})
}

func (s *Server) handleGetOperation(w http.ResponseWriter, r *http.Request) {
	if !s.operationsReady(w) {
		return
	}
	op, err := s.operations.Get(r.URL.Query().Get("id"))
	if err != nil {
		s.writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, publicOperation(r, op))
}

func (s *Server) handleGetOperationLog(w http.ResponseWriter, r *http.Request) {
	if !s.operationsReady(w) {
		return
	}
	var offset int64
	if text := r.URL.Query().Get("offset"); text != "" {
		var err error
		if offset, err = strconv.ParseInt(text, 10, 64); err != nil {
			writeJSONError(w, http.StatusBadRequest, "offset must be a number")
			return
		}
	}
	part, err := s.operations.Log(r.URL.Query().Get("id"), offset)
	if err != nil {
		s.writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, part)
}

type cancelOperationRequest struct {
	ID string `json:"id"`
}

func (s *Server) handleCancelOperation(w http.ResponseWriter, r *http.Request) {
	recordActionItems(w, []actionItem{{target: "operation", status: http.StatusBadRequest}})
	var request cancelOperationRequest
	if !s.operationsReady(w) || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	op, err := s.operations.Cancel(request.ID, requestUser(r))
	target, status := operations.Describe(op), http.StatusOK
	if err != nil {
		status = s.writeOperationError(w, err)
		target += " error=" + err.Error()
	} else {
		writeJSON(w, http.StatusOK, publicOperation(r, op))
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
}

// startOperation answers a request to start an operation of a feature. A start
// is in the audit log already; a refusal is added here, with target.
func (s *Server) startOperation(w http.ResponseWriter, r *http.Request, kind, target string, build func(ctx context.Context) (operations.Spec, error)) {
	op, err := s.operations.Start(r.Context(), kind, func(ctx context.Context) (operations.Spec, error) {
		spec, err := build(ctx)
		spec.User, spec.ClientIP = requestUser(r), clientIP(r)
		spec.Reason = strings.TrimSpace(spec.Reason)
		return spec, err
	})
	if err != nil {
		status := s.writeOperationError(w, err)
		recordActionItems(w, []actionItem{{target: target + " error=" + err.Error(), status: status}})
		return
	}
	recordActionItems(w, []actionItem{})
	writeJSON(w, http.StatusOK, publicOperation(r, op))
}
