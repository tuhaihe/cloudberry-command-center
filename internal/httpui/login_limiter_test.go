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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestLoginLimiterLocksUserAfterFailuresAndExpires(t *testing.T) {
	limiter := newLoginLimiter()
	now := time.Unix(1700000000, 0)
	limiter.now = func() time.Time { return now }

	for i := 0; i < loginMaxFailuresPerUser; i++ {
		allowed, _ := limiter.Allow("Alice", "10.0.0.1")
		require.True(t, allowed, "attempt %d should be allowed", i)
		limiter.RecordFailure("Alice", "10.0.0.1")
	}
	allowed, retry := limiter.Allow("alice", "10.0.0.2")
	assert.False(t, allowed, "username lockout must be case-insensitive and IP-independent")
	assert.Equal(t, loginFailureWindow, retry)

	allowed, _ = limiter.Allow("bob", "10.0.0.1")
	assert.True(t, allowed, "other users from the same IP stay below the IP limit")

	now = now.Add(loginFailureWindow + time.Second)
	allowed, _ = limiter.Allow("alice", "10.0.0.1")
	assert.True(t, allowed, "lockout expires after the window")
}

func TestLoginLimiterLocksIPAcrossUsernames(t *testing.T) {
	limiter := newLoginLimiter()
	for i := 0; i < loginMaxFailuresPerIP; i++ {
		limiter.RecordFailure("user"+strings.Repeat("x", i), "10.0.0.9")
	}
	allowed, _ := limiter.Allow("fresh-user", "10.0.0.9")
	assert.False(t, allowed)
	allowed, _ = limiter.Allow("fresh-user", "10.0.0.10")
	assert.True(t, allowed)
}

func TestLoginLimiterSuccessClearsUserFailures(t *testing.T) {
	limiter := newLoginLimiter()
	for i := 0; i < loginMaxFailuresPerUser-1; i++ {
		limiter.RecordFailure("alice", "10.0.0.1")
	}
	limiter.RecordSuccess("alice")
	limiter.RecordFailure("alice", "10.0.0.1")
	allowed, _ := limiter.Allow("alice", "10.0.0.1")
	assert.True(t, allowed)
}

func TestLoginLimiterCapsConcurrentAttempts(t *testing.T) {
	limiter := newLoginLimiter()
	for i := 0; i < loginMaxConcurrent; i++ {
		require.True(t, limiter.Acquire())
	}
	assert.False(t, limiter.Acquire())
	limiter.Release()
	assert.True(t, limiter.Acquire())
}

func newLoginTestServer() *Server {
	server := newTestServer()
	server.ConfigureAuth(config.AuthConfig{
		Enabled:    true,
		SessionTTL: time.Hour,
		CookieName: "cc_session",
	}, config.PGConfig{Addrs: []string{"127.0.0.1:1"}, DB: "postgres"})
	// Every password is wrong.
	server.authenticateLogin = func(context.Context, config.PGConfig, config.AuthConfig, string, string) (*authn.Identity, error) {
		return nil, authn.ErrInvalidCredentials
	}
	return server
}

func TestLoginDatabaseOutageIsNotCountedAsFailure(t *testing.T) {
	server := newTestServer()
	// Nothing listens on port 1: the database is unreachable, which is not a
	// wrong password.
	server.ConfigureAuth(config.AuthConfig{
		Enabled:    true,
		SessionTTL: time.Hour,
		CookieName: "cc_session",
	}, config.PGConfig{Addrs: []string{"127.0.0.1:1", "127.0.0.1:2"}, DB: "postgres", SSLMode: "disable"})
	for i := 0; i < loginMaxFailuresPerUser+1; i++ {
		rec := postLogin(server, `{"username":"alice","password":"pw"}`)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.NotContains(t, rec.Body.String(), "127.0.0.1")
	}
}

func postLogin(server *Server, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	server.handleAuthLogin(rec, req)
	return rec
}

func TestLoginRejectsEmptyPassword(t *testing.T) {
	rec := postLogin(newLoginTestServer(), `{"username":"gpadmin","password":""}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "password is required")
}

func TestLoginHidesUnverifiedPasswordCauseFromClient(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	server := newLoginTestServer()
	wrongPassword := postLogin(server, `{"username":"gpadmin","password":"wrong"}`)

	server.logger = zap.New(core).Sugar()
	server.authenticateLogin = func(context.Context, config.PGConfig, config.AuthConfig, string, string) (*authn.Identity, error) {
		return nil, fmt.Errorf("%w; the pg_hba.conf rule uses trust", authn.ErrPasswordNotVerified)
	}
	rec := postLogin(server, `{"username":"gpadmin","password":"anything"}`)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, wrongPassword.Body.String(), rec.Body.String())
	assert.Empty(t, rec.Result().Cookies())
	assert.Equal(t, 1, logs.FilterMessageSnippet("pg_hba.conf").Len())
}

func TestLoginReturnsTooManyRequestsAfterRepeatedFailures(t *testing.T) {
	server := newLoginTestServer()
	for i := 0; i < loginMaxFailuresPerUser; i++ {
		rec := postLogin(server, `{"username":"alice","password":"wrong"}`)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	}
	rec := postLogin(server, `{"username":"alice","password":"wrong"}`)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
}

func TestLoginRejectsOversizedBody(t *testing.T) {
	body := `{"username":"alice","password":"` + strings.Repeat("a", maxJSONBodyBytes) + `"}`
	rec := postLogin(newLoginTestServer(), body)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestLoginIssuesRevocableSession(t *testing.T) {
	server := newLoginTestServer()
	server.authenticateLogin = func(_ context.Context, _ config.PGConfig, _ config.AuthConfig, username, _ string) (*authn.Identity, error) {
		return &authn.Identity{Username: username, Role: authn.RoleOperator}, nil
	}
	// The role re-check runs against an unreachable database here; that must
	// not fail a login whose password was just accepted.
	rec := postLogin(server, `{"username":"alice","password":"right"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	identity, err := server.authManager.Verify(cookies[0].Value)
	require.NoError(t, err)
	assert.Equal(t, authn.RoleOperator, identity.Role)
	assert.Equal(t, 1, server.authManager.SessionCount())

	// A role that lost LOGIN between the password check and the session
	// check does not get a session.
	server.authManager.SetRoleValidator(func(context.Context, string) (authn.RoleState, error) {
		return authn.RoleState{}, authn.ErrRoleRevoked
	}, time.Minute)
	rec = postLogin(server, `{"username":"bob","password":"right"}`)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, 1, server.authManager.SessionCount())
}
