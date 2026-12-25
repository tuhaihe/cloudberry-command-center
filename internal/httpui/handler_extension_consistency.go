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

	"github.com/apache/cloudberry-command-center/internal/gp"
)

// extensionCheckTimeout bounds a check that visits every database.
const extensionCheckTimeout = 60 * time.Second

type ExtensionConsistencyCheckResult struct {
	ExtensionName  string                `json:"extensionName"`
	IsConsistent   bool                  `json:"isConsistent"`
	CheckStatus    string                `json:"checkStatus"` // consistent | inconsistent
	VersionsByHost map[string]string     `json:"versionsByHost"`
	Problems       []gp.ExtensionProblem `json:"problems"`
	Databases      []string              `json:"databases"` // which databases have this extension
}

type ExtensionConsistencyResponse struct {
	Checked        bool                              `json:"checked"`
	CheckedAt      time.Time                         `json:"checkedAt"`
	Hosts          []string                          `json:"hosts"`
	Results        []ExtensionConsistencyCheckResult `json:"results"`
	DatabaseErrors []gp.DatabaseError                `json:"databaseErrors"`
	Summary        struct {
		TotalExtensions   int `json:"totalExtensions"`
		ConsistentCount   int `json:"consistentCount"`
		InconsistentCount int `json:"inconsistentCount"`
	} `json:"summary"`
}

// handleGetExtensionConsistency handles GET /api/extensions/consistency-check.
// It compares the extension files and catalogs of the segments with the
// coordinator. The result is never cached.
func (s *Server) handleGetExtensionConsistency(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.grpcServerReady(w) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), extensionCheckTimeout)
	defer cancel()

	check, err := gp.CheckExtensionConsistency(ctx)
	if err != nil {
		s.logger.Errorf("UI extension consistency check error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "the extensions could not be compared; see the service log")
		return
	}
	writeJSON(w, http.StatusOK, extensionConsistencyResponse(check))
}

func extensionConsistencyResponse(check *gp.ExtensionConsistency) ExtensionConsistencyResponse {
	response := ExtensionConsistencyResponse{
		Checked:        true,
		CheckedAt:      check.CheckedAt,
		Hosts:          check.Hosts,
		Results:        make([]ExtensionConsistencyCheckResult, 0, len(check.Extensions)),
		DatabaseErrors: append(make([]gp.DatabaseError, 0), check.Failures...),
	}
	for _, ext := range check.Extensions {
		result := ExtensionConsistencyCheckResult{
			ExtensionName:  ext.Name,
			IsConsistent:   len(ext.Problems) == 0,
			CheckStatus:    "consistent",
			VersionsByHost: ext.VersionsByHost,
			Problems:       append(make([]gp.ExtensionProblem, 0), ext.Problems...),
			Databases:      ext.Databases,
		}
		if result.IsConsistent {
			response.Summary.ConsistentCount++
		} else {
			result.CheckStatus = "inconsistent"
			response.Summary.InconsistentCount++
		}
		response.Results = append(response.Results, result)
	}
	response.Summary.TotalExtensions = len(response.Results)
	return response
}
