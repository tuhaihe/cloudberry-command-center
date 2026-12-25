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
	"fmt"
	"net/http"
	"time"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
)

// handleGetExtensions handles GET /api/extensions. The lists are cached; add
// ?refresh=true to read them again.
func (s *Server) handleGetExtensions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.grpcServerReady(w) {
		return
	}

	databaseName := r.URL.Query().Get("database_name")
	if refresh := r.URL.Query().Get("refresh"); refresh == "true" || refresh == "1" {
		gp.ForgetExtensions()
	}

	req := &pbm.GetGPExtensionsReq{
		DatabaseName: databaseName,
	}

	resp, err := s.grpcServer.GetGPExtensions(r.Context(), req)
	if err != nil {
		s.logger.Errorf("UI GetGPExtensions error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("error: %v", err))
		return
	}

	databases := extensionDatabaseResponses(resp)

	availableError := ""
	availableExtensions, err := gp.GetAvailableExtensions(r.Context(), 5*time.Minute)
	if err != nil {
		s.logger.Errorf("UI GetAvailableExtensions error: %v", err)
		availableError = "failed to read available extensions"
	}
	available := make([]map[string]interface{}, 0, len(availableExtensions))
	for _, ext := range availableExtensions {
		available = append(available, map[string]interface{}{
			"name":           ext.Name,
			"defaultVersion": ext.DefaultVersion,
			"comment":        ext.Comment,
		})
	}

	response := map[string]interface{}{
		"databases": databases,
		"available": available,
		"readAt":    gp.ExtensionsReadAt(),
	}
	if availableError != "" {
		response["availableError"] = availableError
	}
	writeJSON(w, http.StatusOK, response)
}

func extensionDatabaseResponses(resp *pbm.GetGPExtensionsResponse) []map[string]interface{} {
	// Proto Extension includes installed and default versions and a comment.
	// Frontend PgExtensionInfo expects: name, defaultVersion, installedVersion, comment
	databases := make([]map[string]interface{}, 0, len(resp.GetDatabases()))
	for _, db := range resp.GetDatabases() {
		extensions := make([]map[string]interface{}, 0, len(db.GetExtensions()))
		for _, ext := range db.GetExtensions() {
			extensions = append(extensions, map[string]interface{}{
				"name":             ext.GetName(),
				"defaultVersion":   ext.GetDefaultVersion(),
				"installedVersion": ext.GetVersion(),
				"comment":          ext.GetComment(),
			})
		}
		dbEntry := map[string]interface{}{
			"databaseName": db.GetDatabaseName(),
			"extensions":   extensions,
		}
		if db.GetError() != "" {
			dbEntry["error"] = db.GetError()
		}
		databases = append(databases, dbEntry)
	}
	return databases
}

// handleListDatabases handles GET /api/databases
func (s *Server) handleListDatabases(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.grpcServerReady(w) {
		return
	}

	req := &pbm.ListDatabasesReq{}

	resp, err := s.grpcServer.ListDatabases(r.Context(), req)
	if err != nil {
		s.logger.Errorf("UI ListDatabases error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("error: %v", err))
		return
	}

	// Convert to the format expected by the frontend.
	// Proto ListDatabasesResponse has repeated DatabaseInfo (with name field).
	// Frontend DatabasesResponse expects databases as string[].
	names := make([]string, 0, len(resp.GetDatabases()))
	for _, db := range resp.GetDatabases() {
		names = append(names, db.GetName())
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"databases": names,
	})
}
