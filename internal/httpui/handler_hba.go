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
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/hba"
)

// maxHBAAuditBytes caps the diff in one audit entry. The whole old file is kept
// in the history directory.
const maxHBAAuditBytes = 16 << 10

// SetHBAService attaches the service for pg_hba.conf.
func (s *Server) SetHBAService(service *hba.Service) { s.hba = service }

func (s *Server) writeHBAError(w http.ResponseWriter, err error) int {
	status := http.StatusInternalServerError
	var invalid hba.InvalidError
	var restored hba.RestoredError
	switch {
	case errors.As(err, &invalid):
		status = http.StatusBadRequest
	case errors.Is(err, hba.ErrDisabled):
		status = http.StatusForbidden
	case errors.Is(err, hba.ErrNoVersion):
		status = http.StatusNotFound
	case errors.Is(err, hba.ErrConflict):
		status = http.StatusConflict
	case errors.As(err, &restored):
		status = http.StatusUnprocessableEntity
	default:
		s.logger.Errorf("UI pg_hba.conf error: %v", err)
	}
	writeJSONError(w, status, err.Error())
	return status
}

// withHBA runs a request that needs the service and a database connection.
func (s *Server) withHBA(w http.ResponseWriter, r *http.Request, run func(ctx context.Context) (any, error)) {
	if s.hba == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "the pg_hba.conf service is not initialized")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := run(ctx)
	if err != nil {
		s.writeHBAError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleGetHBA(w http.ResponseWriter, r *http.Request) {
	s.withHBA(w, r, func(ctx context.Context) (any, error) { return s.hba.Get(ctx) })
}

func (s *Server) handleGetHBAStandby(w http.ResponseWriter, r *http.Request) {
	s.withHBA(w, r, func(ctx context.Context) (any, error) { return s.hba.CompareStandby(ctx) })
}

func (s *Server) handleGetHBAVersions(w http.ResponseWriter, r *http.Request) {
	s.withHBA(w, r, func(context.Context) (any, error) {
		versions, err := s.hba.Versions()
		return map[string]any{"versions": versions}, err
	})
}

func (s *Server) handleGetHBAVersion(w http.ResponseWriter, r *http.Request) {
	s.withHBA(w, r, func(context.Context) (any, error) {
		content, err := s.hba.Version(r.URL.Query().Get("id"))
		return map[string]string{"content": content}, err
	})
}

type matchHBARequest struct {
	User     string `json:"user"`
	Database string `json:"database"`
	// Address is empty for a connection over the Unix socket.
	Address string `json:"address"`
	SSL     bool   `json:"ssl"`
	// Replication looks for the rule of a WAL stream instead of a database.
	Replication bool `json:"replication"`
	// Content is a file that is not saved yet; without it the current one is used.
	Content *string `json:"content"`
}

func (s *Server) handleMatchHBA(w http.ResponseWriter, r *http.Request) {
	var request matchHBARequest
	if !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	s.withHBA(w, r, func(ctx context.Context) (any, error) {
		ip, err := hba.ParseIP(strings.TrimSpace(request.Address))
		if err != nil {
			return nil, err
		}
		if request.User == "" || request.Database == "" && !request.Replication {
			return nil, hba.InvalidError("user and database are required")
		}
		return s.hba.Match(ctx, hba.Client{
			User: request.User, Database: request.Database, IP: ip, SSL: request.SSL, Replication: request.Replication,
		}, request.Content)
	})
}

type changeHBARequest struct {
	// Hash is the one of the file the change is based on.
	Hash    string `json:"hash"`
	Content string `json:"content"`
}

func (s *Server) handlePreviewHBA(w http.ResponseWriter, r *http.Request) {
	var request changeHBARequest
	if !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	s.withHBA(w, r, func(ctx context.Context) (any, error) {
		return s.hba.Preview(ctx, request.Content, request.Hash, requestUser(r))
	})
}

func (s *Server) handleSaveHBA(w http.ResponseWriter, r *http.Request) {
	// The target of an entry without a diff.
	recordActionItems(w, []actionItem{{target: "pg_hba.conf", status: http.StatusBadRequest}})
	if s.hba == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "the pg_hba.conf service is not initialized")
		return
	}
	var request changeHBARequest
	if !validateActionRequest(w, r) || !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	diff, err := s.hba.Save(r.Context(), request.Content, request.Hash, requestUser(r))
	target, status := "pg_hba.conf", http.StatusOK
	if err != nil {
		status = s.writeHBAError(w, err)
		target += " error=" + err.Error()
	}
	if len(diff) > maxHBAAuditBytes {
		diff = strings.ToValidUTF8(diff[:maxHBAAuditBytes], "") + "\n(cut)"
	}
	if diff != "" {
		target += "\n" + diff
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
	if err == nil {
		writeJSON(w, status, map[string]bool{"saved": true})
	}
}
