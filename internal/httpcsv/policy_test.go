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

package httpcsv

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
)

type recordingMux struct {
	*http.ServeMux
	patterns []string
}

func (m *recordingMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, handler)
}

func TestEveryRouteAgainstEveryRole(t *testing.T) {
	h := NewHandler(zap.NewNop().Sugar(), nil)
	mux := &recordingMux{ServeMux: http.NewServeMux()}
	h.RegisterRoutes(mux)
	manager := authn.NewManager("csv-test-secret", time.Hour)
	registered := map[string]bool{}

	for _, pattern := range mux.patterns {
		registered[pattern] = true
		_, ok := authn.LookupPolicy(pattern)
		require.True(t, ok, "%s has no access policy", pattern)
		for role, want := range map[authn.Role]bool{
			authn.RoleSelf: false, authn.RoleBasic: true, authn.RoleOperator: true, authn.RoleAdmin: true,
		} {
			token, err := manager.Issue("bob", role)
			require.NoError(t, err)
			request := func(handler http.Handler) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodGet, pattern, nil)
				r.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				WithSessionAuth(handler, manager, "cc_session").ServeHTTP(w, r)
				return w
			}
			reached := false
			request(h.guard(pattern, func(http.ResponseWriter, *http.Request) { reached = true }))
			assert.Equal(t, want, reached, "%s as %s", pattern, role)
			if !want {
				assert.Equal(t, http.StatusForbidden, request(mux).Code, "%s as %s", pattern, role)
			}
		}
	}
	for pattern := range authn.Policies() {
		if strings.HasPrefix(pattern, "/csv/") {
			assert.True(t, registered[pattern], "%s has a policy but no route", pattern)
		}
	}
}

func TestRouteWithoutPolicyIsDenied(t *testing.T) {
	h := NewHandler(zap.NewNop().Sugar(), nil)
	w := httptest.NewRecorder()
	h.guard("/csv/new", func(http.ResponseWriter, *http.Request) { t.Error("reached") })(
		w, httptest.NewRequest(http.MethodGet, "/csv/new", nil))
	assert.Equal(t, http.StatusForbidden, w.Code)
}
