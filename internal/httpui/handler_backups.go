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

	"github.com/apache/cloudberry-command-center/internal/backup"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// backupTimeout is for reading a large table of contents and counting files.
const backupTimeout = time.Minute

// SetBackups attaches the service for backups, restores and their schedules.
func (s *Server) SetBackups(service *backup.Service) { s.backups = service }

func (s *Server) backupsReady(w http.ResponseWriter) bool {
	if s.backups == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "backups are not initialized")
		return false
	}
	return true
}

func (s *Server) writeBackupError(w http.ResponseWriter, err error) int {
	status := 0
	switch {
	case errors.Is(err, backup.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, backup.ErrConflict):
		status = http.StatusConflict
	default:
		return s.writeOperationError(w, err)
	}
	writeJSONError(w, status, err.Error())
	return status
}

func (s *Server) writeBackupResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		s.writeBackupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleGetBackups handles GET /api/backups.
func (s *Server) handleGetBackups(w http.ResponseWriter, r *http.Request) {
	if !s.grpcServerReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	report, err := gp.GetBackupHistory(ctx)
	if err != nil {
		s.logger.Errorf("UI GetBackupHistory error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	response := struct {
		*gp.BackupHistoryReport
		// Tools is null when it is not known what is installed.
		Tools *backup.Tools `json:"tools"`
	}{BackupHistoryReport: report}
	if s.backups != nil {
		if tools, err := s.backups.Tools(ctx); err != nil {
			s.logger.Warnf("UI backup tools: %v", err)
		} else {
			response.Tools = &tools
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleGetBackup(w http.ResponseWriter, r *http.Request) {
	if !s.backupsReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupTimeout)
	defer cancel()
	detail, err := s.backups.Detail(ctx, r.URL.Query().Get("timestamp"))
	s.writeBackupResult(w, detail, err)
}

func (s *Server) handleGetBackupOutput(w http.ResponseWriter, r *http.Request) {
	if !s.backupsReady(w) {
		return
	}
	output, err := s.backups.Output(r.Context(), r.URL.Query().Get("timestamp"))
	s.writeBackupResult(w, output, err)
}

func (s *Server) handleGetBackupObjects(w http.ResponseWriter, r *http.Request) {
	if !s.backupsReady(w) {
		return
	}
	objects, err := s.backups.Objects(r.Context(), r.URL.Query().Get("database"))
	s.writeBackupResult(w, objects, err)
}

func (s *Server) handleGetBackupSchedules(w http.ResponseWriter, _ *http.Request) {
	if !s.backupsReady(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.backups.Schedules())
}

// decodeBackup reads the body of a request. It writes the error itself.
func (s *Server) decodeBackup(w http.ResponseWriter, r *http.Request, body any) bool {
	return s.backupsReady(w) && validateActionRequest(w, r) && decodeJSONBodyStrict(w, r, body)
}

// backupPreview answers with what a request would do. It changes nothing.
func backupPreview[Request, Preview any](s *Server, preview func(*backup.Service, context.Context, Request) (Preview, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request Request
		if !s.decodeBackup(w, r, &request) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), backupTimeout)
		defer cancel()
		result, err := preview(s.backups, ctx, request)
		s.writeBackupResult(w, result, err)
	}
}

type startBackupRequest struct {
	Options backup.Options `json:"options"`
	backup.Start
}

func (s *Server) handleStartBackup(w http.ResponseWriter, r *http.Request) {
	var request startBackupRequest
	if !s.operationsReady(w) || !s.decodeBackup(w, r, &request) {
		return
	}
	s.startOperation(w, r, backup.KindBackup, "options="+auditJSON(request.Options), func(ctx context.Context) (operations.Spec, error) {
		return s.backups.BackupSpec(ctx, request.Options, request.Start)
	})
}

type startRestoreRequest struct {
	Options backup.RestoreOptions `json:"options"`
	backup.Start
}

func (s *Server) handleStartRestore(w http.ResponseWriter, r *http.Request) {
	var request startRestoreRequest
	if !s.operationsReady(w) || !s.decodeBackup(w, r, &request) {
		return
	}
	s.startOperation(w, r, backup.KindRestore, "options="+auditJSON(request.Options), func(ctx context.Context) (operations.Spec, error) {
		return s.backups.RestoreSpec(ctx, request.Options, request.Start)
	})
}

type cleanupRequest struct {
	ID string `json:"id"`
}

type startCleanupRequest struct {
	cleanupRequest
	backup.Start
}

func (s *Server) handleStartBackupCleanup(w http.ResponseWriter, r *http.Request) {
	var request startCleanupRequest
	if !s.operationsReady(w) || !s.decodeBackup(w, r, &request) {
		return
	}
	s.startOperation(w, r, backup.KindCleanup, "schedule="+auditJSON(request.ID), func(ctx context.Context) (operations.Spec, error) {
		return s.backups.CleanupSpec(ctx, request.ID, request.Start)
	})
}

func (s *Server) handleSaveBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var schedule backup.Schedule
	if !s.decodeBackup(w, r, &schedule) {
		return
	}
	before, after, err := s.backups.Save(schedule, requestUser(r))
	target, status := "old="+auditJSON(before)+" new=", http.StatusOK
	if err != nil {
		status = s.writeBackupError(w, err)
		target += auditJSON(schedule) + " error=" + err.Error()
	} else {
		target += auditJSON(after)
		writeJSON(w, http.StatusOK, after)
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
}

type deleteBackupScheduleRequest struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

func (s *Server) handleDeleteBackupSchedule(w http.ResponseWriter, r *http.Request) {
	var request deleteBackupScheduleRequest
	if !s.decodeBackup(w, r, &request) {
		return
	}
	before, err := s.backups.Delete(request.ID, request.Version)
	target, status := "old="+auditJSON(before)+" new=null", http.StatusOK
	if err != nil {
		status = s.writeBackupError(w, err)
		target = "id=" + auditJSON(request.ID) + " error=" + err.Error()
	} else {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
}

func (s *Server) registerBackupRoutes(handle func(string, http.HandlerFunc), action func(string, string, http.HandlerFunc)) {
	handle("/api/backups", s.handleGetBackups)
	handle("/api/backups/detail", s.handleGetBackup)
	handle("/api/backups/output", s.handleGetBackupOutput)
	handle("/api/backups/objects", s.handleGetBackupObjects)
	handle("/api/backups/schedules", s.handleGetBackupSchedules)
	handle("/api/backups/run/preview", backupPreview(s, (*backup.Service).PreviewBackup))
	handle("/api/backups/restore/preview", backupPreview(s, (*backup.Service).PreviewRestore))
	handle("/api/backups/schedules/preview", backupPreview(s, (*backup.Service).PreviewSchedule))
	handle("/api/backups/cleanup/preview", backupPreview(s, func(b *backup.Service, ctx context.Context, request cleanupRequest) (*backup.CleanupPreview, error) {
		return b.PreviewCleanup(ctx, request.ID)
	}))
	action("/api/backups/run", "start-backup", s.handleStartBackup)
	action("/api/backups/restore", "start-restore", s.handleStartRestore)
	action("/api/backups/cleanup", "delete-old-backups", s.handleStartBackupCleanup)
	action("/api/backups/schedules/save", "save-backup-schedule", s.handleSaveBackupSchedule)
	action("/api/backups/schedules/delete", "delete-backup-schedule", s.handleDeleteBackupSchedule)
}
