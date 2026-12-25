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
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

type fakeAssignment struct {
	superuser bool
	err       error
	saved     []workload.AssignmentRule
}

func (f *fakeAssignment) State(context.Context) (*workload.AssignmentState, error) {
	return &workload.AssignmentState{Status: workload.AssignmentReady, Superuser: f.superuser}, f.err
}

func (f *fakeAssignment) Save(_ context.Context, rules []workload.AssignmentRule, _ bool, _ string) (string, error) {
	f.saved = rules
	return "added etl", f.err
}

func (f *fakeAssignment) Check(context.Context, string, string, string, string) (*workload.AssignmentCheck, error) {
	return &workload.AssignmentCheck{Rule: "etl", Group: "batch"}, f.err
}

func (f *fakeAssignment) Tags(context.Context) (map[int64]workload.SessionTags, error) {
	return map[int64]workload.SessionTags{7: {User: "ann", Tags: "app=etl", Rule: "etl"}}, f.err
}

func newAssignmentMux(fake *fakeAssignment, mode string, edit, auth bool) (*Server, *http.ServeMux) {
	s, mux := newTestMux()
	s.resourceManager = func(context.Context) (string, error) { return mode, nil }
	s.SetAssignmentService(fake, edit)
	if auth {
		s.ConfigureAuth(config.AuthConfig{Enabled: true}, config.PGConfig{})
	}
	return s, mux
}

func TestGetAssignment(t *testing.T) {
	get := func(s *Server) string {
		w := httptest.NewRecorder()
		s.handleGetAssignment(w, httptest.NewRequest(http.MethodGet, "/api/workload/assignment", nil))
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}
	s, _ := newAssignmentMux(&fakeAssignment{}, "queue", true, true)
	assert.Contains(t, get(s), `"supported":false`)
	s, _ = newAssignmentMux(&fakeAssignment{superuser: true}, "group", false, true)
	assert.Contains(t, get(s), "assignment_edit_enabled")
	s, _ = newAssignmentMux(&fakeAssignment{superuser: true}, "group", true, false)
	assert.Contains(t, get(s), "auth.enabled")
	s, _ = newAssignmentMux(&fakeAssignment{}, "group", true, true)
	assert.Contains(t, get(s), "must be a superuser")
	s, _ = newAssignmentMux(&fakeAssignment{superuser: true}, "group-v2", true, true)
	assert.NotContains(t, get(s), "editReason")
}

func TestSaveAssignment(t *testing.T) {
	saveBody := func(fake *fakeAssignment, edit bool, body string) (*Server, *httptest.ResponseRecorder) {
		s, _ := newAssignmentMux(fake, "group", edit, true)
		r := httptest.NewRequest(http.MethodPost, "/api/workload/assignment/save",
			strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.withActionAudit("save-assignment-rules", s.handleSaveAssignment)(w, r)
		return s, w
	}
	save := func(fake *fakeAssignment, edit bool) (*Server, *httptest.ResponseRecorder) {
		return saveBody(fake, edit, `{"rules":[{"name":"etl","group":"batch"}],"enabled":true,"ruleVersion":"v"}`)
	}

	// A missing field must not delete all rules or switch them off.
	for _, body := range []string{`{"ruleVersion":"v"}`, `{"enabled":true,"ruleVersion":"v"}`, `{"rules":[],"ruleVersion":"v"}`} {
		fake := &fakeAssignment{}
		_, w := saveBody(fake, true, body)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		assert.Nil(t, fake.saved)
	}

	fake := &fakeAssignment{}
	_, w := save(fake, false)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Nil(t, fake.saved)

	s, w := save(fake, true)
	assert.Equal(t, http.StatusOK, w.Code)
	require.Len(t, fake.saved, 1)
	entries := s.auditLog.List(1)
	require.Len(t, entries, 1)
	assert.Equal(t, "added etl", entries[0].Target)

	for err, status := range map[error]int{
		workload.ErrAssignmentConflict:    http.StatusConflict,
		workload.ErrAssignmentUnavailable: http.StatusConflict,
		workload.ErrAssignmentInvalid:     http.StatusBadRequest,
		errors.New("dial secret-host"):    http.StatusBadGateway,
	} {
		_, w = save(&fakeAssignment{err: err}, true)
		assert.Equal(t, status, w.Code)
		assert.NotContains(t, w.Body.String(), "secret-host")
	}
}

func TestCheckAssignment(t *testing.T) {
	_, mux := newAssignmentMux(&fakeAssignment{}, "group", false, false)
	for path, status := range map[string]int{
		"/api/workload/assignment/check":          http.StatusBadRequest,
		"/api/workload/assignment/check?role=etl": http.StatusOK,
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, status, w.Code, path)
	}
}

func TestAddSessionTags(t *testing.T) {
	row := func(id string) map[string]interface{} {
		return map[string]interface{}{"sessionKey": map[string]interface{}{"sessId": id}}
	}
	fake := &fakeAssignment{}
	s, _ := newAssignmentMux(fake, "group", false, false)
	tagged, other := row("7"), row("8")
	s.addSessionTags(context.Background(), tagged, other)
	assert.Equal(t, "app=etl", tagged["queryTags"])
	assert.Equal(t, "etl", tagged["assignmentRule"])
	assert.NotContains(t, other, "queryTags")

	// The tags can still be those of a session of another user.
	for owner, visible := range map[string]bool{"ann": true, "bob": false} {
		own := row("7")
		s.addSessionTags(context.WithValue(context.Background(), ownerContextKey{}, owner), own)
		_, tagged := own["queryTags"]
		assert.Equal(t, visible, tagged, owner)
	}

	// The list still works when the tags cannot be read.
	fake.err = errors.New("no connection")
	failed := row("7")
	s.addSessionTags(context.Background(), failed)
	assert.NotContains(t, failed, "queryTags")
}
