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

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/sqleditor"
)

func (s *Server) SetSQLEditorService(service *sqleditor.Service) {
	s.sqlEditor = service
}

func (s *Server) sqlIdentity(r *http.Request) (string, authn.Role) {
	if identity, ok := authIdentityFromContext(r.Context()); ok {
		return identity.Username, identity.Role
	}
	// Authentication is disabled: preserve the pre-auth single-user behavior.
	return "anonymous", authn.RoleAdmin
}

func (s *Server) handleGetSQLMeta(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sqlEditor == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "SQL editor service is not initialized")
		return
	}
	_, role := s.sqlIdentity(r)
	if !s.sqlEditor.CanUse(string(role)) {
		writeJSONError(w, http.StatusForbidden, "SQL editor is not allowed for this role")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	databases, err := s.sqlEditor.Databases(ctx)
	if err != nil {
		s.logger.Errorf("SQL editor databases: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to list databases")
		return
	}
	cfg := s.sqlEditor.Config()
	defaultDatabase := s.pgConfig.DB
	foundDefault := false
	for _, name := range databases {
		if name == defaultDatabase {
			foundDefault = true
			break
		}
	}
	if !foundDefault && len(databases) > 0 {
		defaultDatabase = databases[0]
	}
	writeJSON(w, http.StatusOK, sqleditor.Meta{
		Enabled:                 cfg.Enabled,
		Databases:               databases,
		DefaultDatabase:         defaultDatabase,
		MaxRows:                 cfg.MaxRows,
		StatementTimeoutSeconds: cfg.StatementTimeout.Seconds(),
		CanWrite:                s.sqlEditor.CanWrite(string(role)),
		WriteRoles:              cfg.WriteRoles,
		AllowedRoles:            cfg.AllowedRoles,
	})
}

func (s *Server) handleGetSQLHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sqlEditor == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "SQL editor service is not initialized")
		return
	}
	username, role := s.sqlIdentity(r)
	if !s.sqlEditor.CanUse(string(role)) {
		writeJSONError(w, http.StatusForbidden, "SQL editor is not allowed for this role")
		return
	}
	writeJSON(w, http.StatusOK, sqleditor.HistoryResponse{Entries: s.sqlEditor.History(username)})
}

func (s *Server) handleSQLExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.sqlEditor == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "SQL editor service is not initialized")
		return
	}
	if !validateActionRequest(w, r) {
		return
	}
	var request sqleditor.ExecuteRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	username, role := s.sqlIdentity(r)
	result, err := s.sqlEditor.Execute(r.Context(), username, string(role), request)
	action := "sql.read"
	if request.AllowWrite {
		action = "sql.write"
	}
	if err != nil {
		status := http.StatusBadRequest
		outcome := "failure"
		switch {
		case errors.Is(err, sqleditor.ErrWriteForbidden):
			status = http.StatusForbidden
			outcome = "denied"
		case errors.Is(err, sqleditor.ErrEditorForbidden):
			status = http.StatusForbidden
			outcome = "denied"
		case errors.Is(err, sqleditor.ErrUnavailable):
			status = http.StatusServiceUnavailable
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		}
		s.recordAudit(audit.Entry{
			User: username, Role: string(role), Action: action,
			Target: sqlAuditTarget(request), Outcome: outcome, Status: status, ClientIP: clientIP(r),
		})
		s.logger.Warnf("SQL editor execute failed for user=%s db=%s: %v", username, request.Database, err)
		message := err.Error()
		if errors.Is(err, sqleditor.ErrUnavailable) {
			// Connection errors carry host, port and user names.
			message = sqleditor.ErrUnavailable.Error()
		}
		writeJSONError(w, status, message)
		return
	}
	s.recordAudit(audit.Entry{
		User: username, Role: string(role), Action: action,
		Target: sqlAuditTarget(request), Outcome: "success", Status: http.StatusOK, ClientIP: clientIP(r),
	})
	if request.AllowWrite && strings.Contains(strings.ToLower(request.SQL), "extension") {
		// The Extensions page must show what was just installed or dropped.
		gp.ForgetExtensions()
	}
	writeJSON(w, http.StatusOK, result)
}

// sqlAuditTarget identifies the statement in the audit log by a hash of the
// full text plus a short preview; see sqleditor.AuditSummary.
func sqlAuditTarget(request sqleditor.ExecuteRequest) string {
	return "database=" + strings.TrimSpace(request.Database) + " " + sqleditor.AuditSummary(strings.TrimSpace(request.SQL))
}
