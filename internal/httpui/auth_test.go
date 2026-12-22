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
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestAuthMiddlewareRequiresCookie(t *testing.T) {
	server := newTestServer()
	server.ConfigureAuth(config.AuthConfig{
		Enabled:    true,
		SessionTTL: time.Hour,
		CookieName: "cc_session",
	}, config.PGConfig{})
	handler := server.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := authIdentityFromContext(r.Context())
		require.True(t, ok)
		_, _ = w.Write([]byte(identity.Username))
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	token, err := server.authManager.Issue("alice", authn.RoleBasic)
	require.NoError(t, err)
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "alice", rec.Body.String())
}

func authTestServer(t *testing.T, cookieSecure string) *Server {
	t.Helper()
	server := newTestServer()
	server.ConfigureAuth(config.AuthConfig{
		Enabled:      true,
		SessionTTL:   time.Hour,
		CookieName:   "cc_session",
		CookieSecure: cookieSecure,
	}, config.PGConfig{})
	return server
}

func TestLogoutRevokesSessionServerSide(t *testing.T) {
	server := authTestServer(t, "")
	handler := server.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	token, err := server.authManager.Issue("alice", authn.RoleAdmin)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	rec := httptest.NewRecorder()
	server.handleAuthLogout(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// A copy of the token taken before logout no longer works.
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestMutatingRequestUsesFreshRole(t *testing.T) {
	server := authTestServer(t, "")
	role := authn.RoleOperator
	var lookupErr error
	server.authManager.SetRoleValidator(func(ctx context.Context, username string) (authn.RoleState, error) {
		return authn.RoleState{Role: role}, lookupErr
	}, time.Hour)
	handler := server.authMiddleware(server.guard("/api/action/terminate-session", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	token, err := server.authManager.Issue("alice", authn.RoleOperator)
	require.NoError(t, err)
	call := func(method string) int {
		req := httptest.NewRequest(method, "/api/action/terminate-query", nil)
		req.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	assert.Equal(t, http.StatusOK, call(http.MethodPost))

	// The role was downgraded in the database: the next action is refused
	// even though the cached role is still within the re-check interval.
	role = authn.RoleBasic
	assert.Equal(t, http.StatusForbidden, call(http.MethodPost))

	// Database unreachable: mutating requests fail closed, reads still work.
	lookupErr = errors.New("connection refused")
	assert.Equal(t, http.StatusServiceUnavailable, call(http.MethodPost))

	// Role dropped / NOLOGIN: the session is revoked for every request.
	lookupErr = authn.ErrRoleRevoked
	assert.Equal(t, http.StatusUnauthorized, call(http.MethodPost))
	lookupErr = nil
	assert.Equal(t, http.StatusUnauthorized, call(http.MethodGet))
}

func TestSessionCookieSecureModes(t *testing.T) {
	tests := []struct {
		mode    string
		tls     bool
		wantSec bool
	}{
		{mode: "", tls: false, wantSec: false},
		{mode: "auto", tls: true, wantSec: true},
		{mode: "always", tls: false, wantSec: true},
		{mode: "never", tls: true, wantSec: false},
		{mode: "bogus", tls: false, wantSec: false},
	}
	for _, test := range tests {
		t.Run(test.mode+"/"+map[bool]string{true: "tls", false: "plain"}[test.tls], func(t *testing.T) {
			server := authTestServer(t, test.mode)
			req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
			if test.tls {
				req.TLS = &tls.ConnectionState{}
			}
			rec := httptest.NewRecorder()
			server.setSessionCookie(rec, req, "token", time.Hour)
			server.handleAuthLogout(rec, req)
			cookies := rec.Result().Cookies()
			require.Len(t, cookies, 2)
			for _, cookie := range cookies {
				assert.Equal(t, test.wantSec, cookie.Secure, cookie.String())
			}
		})
	}
}
