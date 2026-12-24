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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
)

type authContextKey struct{}

type authUserResponse struct {
	Username  string     `json:"username"`
	Role      authn.Role `json:"role"`
	ExpiresAt time.Time  `json:"expiresAt"`
}

type authStatusResponse struct {
	Enabled       bool              `json:"enabled"`
	Authenticated bool              `json:"authenticated"`
	User          *authUserResponse `json:"user,omitempty"`
	// The ways to sign in, for the login page.
	DatabaseLogin bool                   `json:"databaseLogin"`
	Providers     []authProviderResponse `json:"providers"`
}

type authProviderResponse struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// authStatus is the state of authentication for a client that is signed in as
// user, or not signed in when user is nil.
func (s *Server) authStatus(user *authUserResponse) authStatusResponse {
	status := authStatusResponse{
		Enabled:       s.authEnabled(),
		Authenticated: user != nil,
		User:          user,
		DatabaseLogin: s.authEnabled() && !s.authConfig.DisableDatabaseLogin,
		Providers:     []authProviderResponse{},
	}
	for _, provider := range s.oidcProviders {
		status.Providers = append(status.Providers, authProviderResponse{Name: provider.Config().Name, DisplayName: provider.Config().DisplayName})
	}
	return status
}

func (s *Server) authEnabled() bool {
	return s.authManager != nil && s.authConfig.Enabled
}

func (s *Server) ConfigureAuth(authConfig config.AuthConfig, pgConfig config.PGConfig) {
	if authConfig.CookieName == "" {
		authConfig.CookieName = "cc_session"
	}
	if authConfig.SessionTTL <= 0 {
		authConfig.SessionTTL = 12 * time.Hour
	}
	if authConfig.AuditLogLimit <= 0 {
		authConfig.AuditLogLimit = 1000
	}
	if authConfig.SessionRevalidateInterval <= 0 {
		authConfig.SessionRevalidateInterval = config.DefaultSessionRevalidateInterval
	}
	cookieSecure, err := config.NormalizeCookieSecure(authConfig.CookieSecure)
	if err != nil {
		s.logger.Errorf("%v; using %q", err, cookieSecure)
	}
	authConfig.CookieSecure = cookieSecure
	s.authConfig = authConfig
	s.pgConfig = pgConfig
	s.authManager = authn.NewManager(authConfig.SessionSecret, authConfig.SessionTTL)
	s.attachRoleValidator()
	s.auditLog = audit.NewLogger(authConfig.AuditLogFile, authConfig.AuditLogLimit)
	if authConfig.Enabled {
		if authConfig.SessionSecret == "" {
			s.logger.Warnf("auth.session_secret is empty; using a per-process random session secret")
		}
		if cookieSecure == config.CookieSecureNever {
			s.logger.Warnf("auth.cookie_secure is never; session cookies are sent without the Secure attribute")
		}
		s.logger.Infof("UI authentication enabled with database role login (admin_roles=%v, operator_roles=%v, default_role=%s, basic_roles=%v)",
			authConfig.AdminRoles, authConfig.OperatorRoles, authConfig.DefaultRole, authConfig.BasicRoles)
	} else {
		s.logger.Warnf("UI authentication is DISABLED; anyone who can reach the UI can perform management actions")
	}
}

// SetAuthManager replaces the manager created by ConfigureAuth so the UI and
// CSV API share the same session-signing key and token format.
func (s *Server) SetAuthManager(manager *authn.Manager) {
	if manager != nil {
		s.authManager = manager
		s.attachRoleValidator()
	}
}

// sessionValidationTimeout bounds one database re-check of a session.
const sessionValidationTimeout = 10 * time.Second

// attachRoleValidator lets the session manager re-check a signed-in user's
// role, LOGIN right and password against the database, so that a dropped or
// downgraded role loses access without waiting for the session to expire.
func (s *Server) attachRoleValidator() {
	if s.authManager == nil || !s.authConfig.Enabled || len(s.pgConfig.Addrs) == 0 {
		return
	}
	pg, authConfig := s.pgConfig, s.authConfig
	s.authManager.SetRoleValidator(func(ctx context.Context, username string) (authn.RoleState, error) {
		// The check may be shared by several requests, so it must not be
		// cut short when the request that started it goes away.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionValidationTimeout)
		defer cancel()
		state, err := authn.LookupDatabaseRole(ctx, pg, authConfig, username)
		if err != nil && !errors.Is(err, authn.ErrRoleRevoked) {
			s.logger.Warnf("session re-check for %q failed: %v", username, err)
		}
		return state, err
	}, authConfig.SessionRevalidateInterval)
}

// cookieSecure reports whether the session cookie gets the Secure attribute.
func (s *Server) cookieSecure(r *http.Request) bool {
	switch s.authConfig.CookieSecure {
	case config.CookieSecureAlways:
		return true
	case config.CookieSecureNever:
		return false
	default:
		return r.TLS != nil
	}
}

func withAuthIdentity(ctx context.Context, identity *authn.Identity) context.Context {
	return context.WithValue(ctx, authContextKey{}, identity)
}

func authIdentityFromContext(ctx context.Context) (*authn.Identity, bool) {
	identity, ok := ctx.Value(authContextKey{}).(*authn.Identity)
	return identity, ok && identity != nil
}

func (s *Server) sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(s.authConfig.CookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// identityFromRequest returns the signed-in user. A fresh check re-reads the
// user's role from the database first; it is used for requests that change
// something.
func (s *Server) identityFromRequest(r *http.Request, fresh bool) (*authn.Identity, error) {
	if !s.authEnabled() || s.authManager == nil {
		return nil, authn.ErrSessionInvalid
	}
	token := s.sessionToken(r)
	if token == "" {
		return nil, authn.ErrSessionInvalid
	}
	return s.authManager.Authenticate(r.Context(), token, fresh)
}

// isMutatingMethod reports whether a request may change state and therefore
// needs an up-to-date role.
func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func isAuthPublicPath(path string) bool {
	if strings.HasPrefix(path, oidcCallbackPath) {
		path = oidcCallbackPath
	}
	policy, ok := authn.LookupPolicy(path)
	return ok && policy.Public
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	if !s.authEnabled() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || isAuthPublicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		identity, err := s.identityFromRequest(r, isMutatingMethod(r.Method))
		if errors.Is(err, authn.ErrSessionCheckUnavailable) {
			writeJSONError(w, http.StatusServiceUnavailable, "could not verify the session with the database; try again later")
			return
		}
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		next.ServeHTTP(w, r.WithContext(withAuthIdentity(r.Context(), identity)))
	})
}

func (s *Server) authUser(identity *authn.Identity) *authUserResponse {
	if identity == nil {
		return nil
	}
	return &authUserResponse{Username: identity.Username, Role: identity.Role, ExpiresAt: identity.ExpiresAt}
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.authEnabled() {
		writeJSON(w, http.StatusOK, s.authStatus(&authUserResponse{Username: "local", Role: authn.RoleAdmin}))
		return
	}
	identity, err := s.identityFromRequest(r, false)
	if err != nil {
		writeJSON(w, http.StatusOK, s.authStatus(nil))
		return
	}
	writeJSON(w, http.StatusOK, s.authStatus(s.authUser(identity)))
}

type authLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.authEnabled() {
		writeJSONError(w, http.StatusBadRequest, "authentication is disabled")
		return
	}
	if s.authConfig.DisableDatabaseLogin {
		writeJSONError(w, http.StatusForbidden, "sign-in with a database password is turned off")
		return
	}
	if !validateActionRequest(w, r) {
		return
	}
	var body authLoginRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	username := strings.TrimSpace(body.Username)
	if username == "" {
		writeJSONError(w, http.StatusBadRequest, "username is required")
		return
	}
	// An empty password must never reach the database: a pg_hba trust/peer
	// rule covering this host (gpinitsystem trusts gpadmin locally by
	// default) would otherwise accept it and grant a session without a secret.
	if body.Password == "" {
		writeJSONError(w, http.StatusBadRequest, "password is required")
		return
	}

	ip := clientIP(r)
	if allowed, retryAfter := s.loginLimiter.Allow(username, ip); !allowed {
		seconds := int(retryAfter.Round(time.Second) / time.Second)
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		s.recordAudit(audit.Entry{User: username, Role: "", Action: "auth.login", Target: "user=" + username, Outcome: "denied", Status: http.StatusTooManyRequests, ClientIP: ip})
		writeJSONError(w, http.StatusTooManyRequests, "too many failed login attempts; try again later")
		return
	}
	if !s.loginLimiter.Acquire() {
		w.Header().Set("Retry-After", "1")
		writeJSONError(w, http.StatusTooManyRequests, "too many concurrent login attempts; try again later")
		return
	}
	defer s.loginLimiter.Release()

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	identity, err := s.authenticateLogin(ctx, s.pgConfig, s.authConfig, username, body.Password)
	if err != nil {
		if errors.Is(err, authn.ErrInvalidCredentials) {
			s.loginLimiter.RecordFailure(username, ip)
		}
		s.logger.Warnf("UI login failed for %q: %v", username, err)
		if !errors.Is(err, authn.ErrInvalidCredentials) {
			s.recordAudit(audit.Entry{User: username, Role: "", Action: "auth.login", Target: "user=" + username, Outcome: "failure", Status: http.StatusServiceUnavailable, ClientIP: ip})
			writeJSONError(w, http.StatusServiceUnavailable, "login is temporarily unavailable; try again later")
			return
		}
		s.recordAudit(audit.Entry{User: username, Role: "", Action: "auth.login", Target: "user=" + username, Outcome: "failure", Status: http.StatusUnauthorized, ClientIP: ip})
		writeJSONError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	token, err := s.authManager.Issue(identity.Username, identity.Role)
	if err != nil {
		s.logger.Errorf("UI login session issue error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	// Record the role's current state (including its password fingerprint)
	// right away so a later password change is noticed. A database hiccup
	// here does not fail the login that just succeeded.
	if _, checkErr := s.authManager.Authenticate(ctx, token, true); checkErr != nil && !errors.Is(checkErr, authn.ErrSessionCheckUnavailable) {
		s.logger.Warnf("UI login session check for %q failed: %v", username, checkErr)
		writeJSONError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	verified, err := s.authManager.Verify(token)
	if err != nil {
		s.logger.Errorf("UI login session verify error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	s.loginLimiter.RecordSuccess(username)
	s.setSessionCookie(w, r, token, s.authConfig.SessionTTL)
	s.recordAudit(audit.Entry{User: identity.Username, Role: string(identity.Role), Action: "auth.login", Target: "user=" + identity.Username, Outcome: "success", Status: http.StatusOK, ClientIP: clientIP(r)})
	writeJSON(w, http.StatusOK, s.authStatus(s.authUser(verified)))
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var identity *authn.Identity
	if s.authEnabled() {
		if token := s.sessionToken(r); token != "" {
			identity, _ = s.authManager.Verify(token)
			// Drop the server-side session so a copied token stops working.
			s.authManager.RevokeToken(token)
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.authConfig.CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
	if identity != nil {
		s.recordAudit(audit.Entry{User: identity.Username, Role: string(identity.Role), Action: "auth.logout", Target: "user=" + identity.Username, Outcome: "success", Status: http.StatusOK, ClientIP: clientIP(r)})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	s.writeSessionCookie(w, token, ttl, s.cookieSecure(r))
}

func (s *Server) writeSessionCookie(w http.ResponseWriter, token string, ttl time.Duration, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.authConfig.CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	// items replaces the single audit entry of a batch action with one entry
	// per item. See recordActionItems.
	items []actionItem
}

// actionItem is the outcome of one item of a batch action.
type actionItem struct {
	target string
	status int
}

// recordActionItems makes withActionAudit write one entry per item instead of
// one entry for the request.
func recordActionItems(w http.ResponseWriter, items []actionItem) {
	if recorder, ok := w.(*statusRecorder); ok {
		recorder.items = items
	}
}

func auditOutcome(status int) string {
	switch {
	case status == http.StatusForbidden:
		return "denied"
	case status >= 400:
		return "failure"
	default:
		return "success"
	}
}

func (w *statusRecorder) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

// withActionAudit writes an audit entry for the action. next checks the access
// policy, so a denied request is audited too.
func (s *Server) withActionAudit(action string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next(w, r)
			return
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		identity, _ := authIdentityFromContext(r.Context())
		recorder := &statusRecorder{ResponseWriter: w}
		next(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		user, role := "anonymous", "disabled"
		if identity != nil {
			user, role = identity.Username, string(identity.Role)
		}
		items := recorder.items
		if items == nil {
			items = []actionItem{{target: describeActionTarget(action, bodyBytes), status: status}}
		}
		now := time.Now()
		for i, item := range items {
			entry := audit.Entry{Time: now, User: user, Role: role, Action: "action." + action, Target: item.target, Outcome: auditOutcome(item.status), Status: item.status, ClientIP: clientIP(r)}
			if len(items) > 1 {
				entry.ID = fmt.Sprintf("%d-%d", now.UnixNano(), i)
			}
			s.recordAudit(entry)
		}
	}
}

func describeQuery(ssid, ccnt int32, reason string) string {
	return fmt.Sprintf("ssid=%d ccnt=%d", ssid, ccnt) + describeReason(reason)
}

// describeReason formats an optional reason for the audit log, cleaned and cut
// the same way as the message sent to the database.
func describeReason(reason string) string {
	if reason = gp.CleanReason(reason); reason != "" {
		return fmt.Sprintf(" reason=%q", reason)
	}
	return ""
}

func describeActionTarget(action string, body []byte) string {
	if strings.HasPrefix(action, resourceGroupAuditPrefix) {
		return describeResourceGroupChange(body)
	}
	switch action {
	case "terminate-session":
		var request terminateSessionRequest
		if json.Unmarshal(body, &request) == nil {
			return fmt.Sprintf("session=%d tm=%d", request.SessID, request.TmID) + describeReason(request.Reason)
		}
	case "terminate-query":
		var request terminateQueryRequest
		if json.Unmarshal(body, &request) == nil {
			return describeQuery(request.SSID, request.CCNT, request.Reason)
		}
	case "terminate-queries":
		var request terminateQueriesRequest
		if json.Unmarshal(body, &request) == nil {
			return fmt.Sprintf("queries=%d", len(request.Queries)) + describeReason(request.Reason)
		}
	case "terminate-sessions":
		var request terminateSessionsRequest
		if json.Unmarshal(body, &request) == nil {
			return fmt.Sprintf("database=%s username=%s query_id=%d", request.Database, request.Username, request.QueryID) + describeReason(request.Reason)
		}
	case "ack-alert":
		var request ackAlertRequest
		if json.Unmarshal(body, &request) == nil {
			return "alert=" + request.ID
		}
	case "run-maintenance-scan":
		return "all databases"
	case "set-scan-schedule":
		var request scanScheduleRequest
		if json.Unmarshal(body, &request) == nil {
			if _, _, err := config.ParseScanWindow(request.Start, request.End); err == nil {
				return "schedule new=" + describeSchedule(request.Schedule)
			}
		}
	case "test-notification":
		var request testNotificationRequest
		if json.Unmarshal(body, &request) == nil {
			// Anything else, such as a pasted address, stays out of the log.
			if !config.ValidNotificationChannelName(request.Channel) {
				return "channel=(invalid)"
			}
			return "channel=" + request.Channel
		}
	case "move-query-rsg":
		var request moveQueryRSGRequest
		if json.Unmarshal(body, &request) == nil {
			return fmt.Sprintf("ssid=%d ccnt=%d resource_group=%s", request.SSID, request.CCNT, request.ResourceGroupName)
		}
	}
	return "request"
}

func (s *Server) recordAudit(entry audit.Entry) {
	if s.auditLog == nil {
		return
	}
	if err := s.auditLog.Append(entry); err != nil {
		s.logger.Warnf("audit log append failed: %v", err)
	}
}

func (s *Server) handleGetAuditLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeJSONError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = parsed
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"entries": s.auditLog.List(limit),
	})
}
