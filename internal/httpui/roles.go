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

	authn "github.com/apache/cloudberry-command-center/internal/auth"
)

type rolesResponse struct {
	Roles         []authn.DatabaseRole `json:"roles"`
	AdminRoles    []string             `json:"adminRoles"`
	OperatorRoles []string             `json:"operatorRoles"`
	DefaultRole   string               `json:"defaultRole"`
	BasicRoles    []string             `json:"basicRoles"`
}

func (s *Server) handleGetRoles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	roles, err := authn.ListDatabaseRoles(ctx, s.pgConfig, s.authConfig)
	if err != nil {
		s.logger.Errorf("list database roles: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to query database roles")
		return
	}
	writeJSON(w, http.StatusOK, rolesResponse{
		Roles:         roles,
		AdminRoles:    s.authConfig.AdminRoles,
		OperatorRoles: s.authConfig.OperatorRoles,
		DefaultRole:   s.authConfig.DefaultRole,
		BasicRoles:    s.authConfig.BasicRoles,
	})
}
