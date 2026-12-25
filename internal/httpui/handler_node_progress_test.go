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
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/nodeprogress"
)

func TestHandleGetNodeProgress(t *testing.T) {
	get := func(server *Server, role authn.Role) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/query/5/7/node-progress", nil)
		request = request.WithContext(context.WithValue(request.Context(), authContextKey{}, &authn.Identity{Username: "ann", Role: role}))
		ctx, cancel := context.WithCancel(request.Context())
		cancel()
		request = request.WithContext(ctx)
		recorder := httptest.NewRecorder()
		server.guard("/api/query/", server.handleGetQuery)(recorder, request)
		return recorder
	}
	server := NewServer(zap.NewNop().Sugar(), &ygrpc.GetCoordinatorInfoServer{}, nil, "")
	server.ConfigureAuth(config.AuthConfig{Enabled: true}, config.PGConfig{})
	assert.Contains(t, get(server, authn.RoleBasic).Body.String(), `"status":"disabled"`)

	var owner string
	var failure error
	server.SetNodeProgress(func(ctx context.Context, ssid, ccnt int32, requestedOwner string) (*nodeprogress.Progress, error) {
		assert.Equal(t, int32(5), ssid)
		assert.Equal(t, int32(7), ccnt)
		assert.NoError(t, ctx.Err(), "a client that has gone must not interrupt the sample")
		owner = requestedOwner
		return &nodeprogress.Progress{Status: nodeprogress.StatusNoData}, failure
	})
	for _, role := range []authn.Role{authn.RoleBasic, authn.RoleOperator, authn.RoleAdmin} {
		assert.Contains(t, get(server, role).Body.String(), `"status":"noData"`)
		assert.Empty(t, owner, "role %s sees all queries", role)
	}
	get(server, authn.RoleSelf)
	assert.Equal(t, "ann", owner, "a role below basic sees only its own queries")

	failure = nodeprogress.ErrNotFound
	assert.Equal(t, http.StatusNotFound, get(server, authn.RoleBasic).Code)
	failure = errors.New("host seg-a: connection refused")
	response := get(server, authn.RoleBasic)
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.NotContains(t, response.Body.String(), "seg-a")
}
