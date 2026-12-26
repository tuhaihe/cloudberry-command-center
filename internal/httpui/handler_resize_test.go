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
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/apache/cloudberry-command-center/internal/resize"
)

// fakeResize fails with err and remembers the limits of the last list.
type fakeResize struct {
	err           error
	limit, offset int
}

func (f *fakeResize) Get(context.Context) (resize.Overview, error)   { return resize.Overview{}, f.err }
func (f *fakeResize) Checks(context.Context) ([]resize.Check, error) { return nil, f.err }
func (f *fakeResize) Finish(context.Context) error                   { return f.err }
func (f *fakeResize) Tables(_ context.Context, _, _ string, limit, offset int) ([]resize.Table, int, error) {
	f.limit, f.offset = limit, offset
	return []resize.Table{}, 0, f.err
}
func (f *fakeResize) Preview(context.Context, resize.Request) (resize.Preview, error) {
	return resize.Preview{}, f.err
}
func (f *fakeResize) Plan(context.Context, resize.Request, string, string) (operations.Spec, error) {
	return operations.Spec{}, f.err
}

func TestResizeTables(t *testing.T) {
	service := &fakeResize{}
	server := &Server{logger: zap.NewNop().Sugar(), resize: service}
	for query, want := range map[string]int{
		"page=3&pageSize=20&status=waiting": http.StatusOK,
		"page=0&pageSize=20":                http.StatusBadRequest,
		"page=1&pageSize=201":               http.StatusBadRequest,
		"page=1&pageSize=20&status=other":   http.StatusBadRequest,
		"":                                  http.StatusBadRequest,
	} {
		recorder := httptest.NewRecorder()
		server.handleGetResizeTables(recorder, httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		assert.Equal(t, want, recorder.Code, query)
	}
	assert.Equal(t, 20, service.limit)
	assert.Equal(t, 40, service.offset)
}

func TestFinishResizeIsAudited(t *testing.T) {
	for _, tc := range []struct {
		err     error
		status  int
		outcome string
	}{
		{nil, http.StatusOK, "success"},
		{operations.InvalidError("tables are left"), http.StatusBadRequest, "failure"},
		{operations.BusyError("gpexpand runs"), http.StatusConflict, "failure"},
	} {
		log := audit.NewLogger("", 10)
		server := &Server{logger: zap.NewNop().Sugar(), auditLog: log, resize: &fakeResize{err: tc.err}}
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		server.withActionAudit("finish-expansion", server.handleFinishResize)(recorder, request)
		assert.Equal(t, tc.status, recorder.Code)
		if entries := log.List(0); assert.Len(t, entries, 1) {
			assert.Equal(t, tc.outcome, entries[0].Outcome)
			assert.Contains(t, entries[0].Target, "schema gpexpand")
		}
	}
}

func TestResizeWithoutService(t *testing.T) {
	server := &Server{logger: zap.NewNop().Sugar()}
	recorder := httptest.NewRecorder()
	server.handleGetResize(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

func TestResizePreviewNeedsALogin(t *testing.T) {
	server := &Server{logger: zap.NewNop().Sugar(), resize: &fakeResize{}}
	request := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	recorder := httptest.NewRecorder()
	server.handlePreviewResize(recorder, request())
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	recorder = httptest.NewRecorder()
	r := request()
	server.handlePreviewResize(recorder, r.WithContext(withAuthIdentity(r.Context(), &authn.Identity{Username: "u", Role: authn.RoleAdmin})))
	assert.Equal(t, http.StatusOK, recorder.Code)
}
