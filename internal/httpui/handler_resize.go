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
	"strconv"
	"time"

	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/apache/cloudberry-command-center/internal/resize"
)

// resizeService adds and removes segments. Tests replace it.
type resizeService interface {
	Get(ctx context.Context) (resize.Overview, error)
	Checks(ctx context.Context) ([]resize.Check, error)
	Tables(ctx context.Context, status, search string, limit, offset int) ([]resize.Table, int, error)
	Preview(ctx context.Context, r resize.Request) (resize.Preview, error)
	Plan(ctx context.Context, r resize.Request, hash, confirm string) (operations.Spec, error)
	Finish(ctx context.Context) error
}

// SetResize attaches the service that adds and removes segments.
func (s *Server) SetResize(service resizeService) { s.resize = service }

// resizeTime is enough to look at all hosts and databases.
const resizeTime = 2 * time.Minute

func (s *Server) withResize(w http.ResponseWriter, r *http.Request, run func(ctx context.Context) (any, error)) {
	if s.resize == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "expanding the cluster is not initialized")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), resizeTime)
	defer cancel()
	result, err := run(ctx)
	if err != nil {
		s.writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleGetResize(w http.ResponseWriter, r *http.Request) {
	s.withResize(w, r, func(ctx context.Context) (any, error) { return s.resize.Get(ctx) })
}

func (s *Server) handleGetResizeChecks(w http.ResponseWriter, r *http.Request) {
	s.withResize(w, r, func(ctx context.Context) (any, error) {
		checks, err := s.resize.Checks(ctx)
		return map[string]any{"checks": checks}, err
	})
}

func (s *Server) handleGetResizeTables(w http.ResponseWriter, r *http.Request) {
	s.withResize(w, r, func(ctx context.Context) (any, error) {
		query := r.URL.Query()
		page, err := strconv.Atoi(query.Get("page"))
		size, sizeErr := strconv.Atoi(query.Get("pageSize"))
		if err != nil || sizeErr != nil || page < 1 || page > 1_000_000 || size < 1 || size > 200 {
			return nil, operations.InvalidError("page and pageSize must be numbers, pageSize at most 200")
		}
		status := query.Get("status")
		switch status {
		case "", "waiting", "running", "done", "dropped":
		default:
			return nil, operations.InvalidError("unknown status")
		}
		tables, total, err := s.resize.Tables(ctx, status, query.Get("search"), size, (page-1)*size)
		return map[string]any{"tables": tables, "total": total}, err
	})
}

func (s *Server) handlePreviewResize(w http.ResponseWriter, r *http.Request) {
	// It connects to hosts that the user names, so somebody must be logged in.
	if _, ok := authIdentityFromContext(r.Context()); !ok {
		writeJSONError(w, http.StatusForbidden, "a preview needs auth.enabled in the config file")
		return
	}
	var request resize.Request
	if !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	s.withResize(w, r, func(ctx context.Context) (any, error) { return s.resize.Preview(ctx, request) })
}

type startResizeRequest struct {
	resize.Request
	Hash    string `json:"hash"`
	Confirm string `json:"confirm"`
	Reason  string `json:"reason"`
}

func (s *Server) handleStartResize(w http.ResponseWriter, r *http.Request) {
	recordActionItems(w, []actionItem{{target: "cluster", status: http.StatusBadRequest}})
	var request startResizeRequest
	if !s.operationsReady(w) || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	if s.resize == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "expanding the cluster is not initialized")
		return
	}
	s.startOperation(w, r, request.Action, request.Action, func(ctx context.Context) (operations.Spec, error) {
		ctx, cancel := context.WithTimeout(ctx, resizeTime)
		defer cancel()
		spec, err := s.resize.Plan(ctx, request.Request, request.Hash, request.Confirm)
		spec.Reason = request.Reason
		return spec, err
	})
}

func (s *Server) handleFinishResize(w http.ResponseWriter, r *http.Request) {
	recordActionItems(w, []actionItem{{target: "schema gpexpand", status: http.StatusBadRequest}})
	var request struct{}
	if s.resize == nil || !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		if s.resize == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "expanding the cluster is not initialized")
		}
		return
	}
	target, status := "schema gpexpand", http.StatusOK
	if err := s.resize.Finish(r.Context()); err != nil {
		status = s.writeOperationError(w, err)
		target += " error=" + err.Error()
	} else {
		writeJSON(w, http.StatusOK, map[string]bool{"finished": true})
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
}
