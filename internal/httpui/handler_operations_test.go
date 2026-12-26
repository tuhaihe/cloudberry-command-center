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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

func TestOperationErrorStatus(t *testing.T) {
	server := &Server{logger: zap.NewNop().Sugar()}
	for err, want := range map[error]int{
		operations.ErrDisabled:                   http.StatusForbidden,
		operations.ErrChanged:                    http.StatusConflict,
		operations.BusyError("gpexpand runs"):    http.StatusConflict,
		operations.ErrNotFound:                   http.StatusNotFound,
		operations.InvalidError("host"):          http.StatusBadRequest,
		operations.UnavailableError("a standby"): http.StatusServiceUnavailable,
		errors.New("disk full"):                  http.StatusInternalServerError,
	} {
		recorder := httptest.NewRecorder()
		assert.Equal(t, want, server.writeOperationError(recorder, err), err)
		assert.Equal(t, want, recorder.Code, err)
	}
}

func TestRefusedStartIsAudited(t *testing.T) {
	log := audit.NewLogger("", 10)
	server := &Server{logger: zap.NewNop().Sugar(), auditLog: log}
	server.SetOperations(operations.NewService(config.ClusterOperationsConfig{}, config.PGConfig{}, server.logger, log.Append))
	handler := server.withActionAudit("recover-segments", func(w http.ResponseWriter, r *http.Request) {
		server.startOperation(w, r, "segment-recovery", "segments 3,4", func(context.Context) (operations.Spec, error) {
			t.Error("nothing must be prepared while operations are off")
			return operations.Spec{}, nil
		})
	})
	recorder := httptest.NewRecorder()
	handler(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}")))
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	entries := log.List(0)
	if assert.Len(t, entries, 1) {
		assert.Equal(t, "denied", entries[0].Outcome)
		assert.Contains(t, entries[0].Target, "segments 3,4")
	}
}

func TestCommandsAreForOperators(t *testing.T) {
	for role, visible := range map[authn.Role]bool{authn.RoleBasic: false, authn.RoleOperator: true, authn.RoleAdmin: true} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request = request.WithContext(withAuthIdentity(request.Context(), &authn.Identity{Username: "u", Role: role}))
		op := publicOperation(request, operations.Operation{Steps: []operations.StepRun{{Command: "gprecoverseg -a"}}})
		assert.Equal(t, visible, op.Steps[0].Command != "", role)
	}
}
