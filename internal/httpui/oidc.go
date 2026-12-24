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
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
)

const (
	// Each provider has its own redirect URL below this path, so that a code of
	// one provider cannot be sent to another.
	oidcCallbackPath = "/api/auth/oidc/callback/"

	oidcAttemptTTL     = 10 * time.Minute
	oidcLoginTimeout   = 20 * time.Second
	maxReturnPathBytes = 1024
)

// Values of the sso_error parameter. The login page has a text for each.
const (
	ssoCancelled   = "cancelled"
	ssoExpired     = "expired"
	ssoDenied      = "denied"
	ssoUnavailable = "unavailable"
	ssoFailed      = "failed"
)

// oidcAttempt is one started login. It is kept in a cookie, which binds the
// login to the browser. The cookie is not signed: a user who changes it can
// only break the own login, and Return is checked again when it is read.
type oidcAttempt struct {
	Provider string `json:"p"`
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
}

// ConfigureOIDC sets up single sign-on. Call it after ConfigureAuth. lookupEnv
// is os.LookupEnv in production.
func (s *Server) ConfigureOIDC(lookupEnv func(string) (string, bool)) error {
	if !s.authConfig.Enabled {
		return nil
	}
	s.oidcProviders = nil
	superusers := false
	for _, cfg := range s.authConfig.OIDC {
		secret, err := cfg.ResolveClientSecret(lookupEnv)
		if err != nil {
			return err
		}
		redirectURL := s.authConfig.ExternalURL + oidcCallbackPath + cfg.Name
		s.oidcProviders = append(s.oidcProviders, authn.NewOIDCProvider(cfg, secret, redirectURL))
		superusers = superusers || cfg.AllowSuperusers
		s.logger.Infof("single sign-on enabled: provider=%s issuer=%s redirect_url=%s", cfg.Name, cfg.IssuerURL, redirectURL)
	}
	if s.authConfig.DisableDatabaseLogin {
		switch {
		case len(s.oidcProviders) == 0:
			s.logger.Warnf("NOBODY can sign in: auth.disable_database_login is true and auth.oidc has no provider")
		case !superusers:
			s.logger.Warnf("auth.disable_database_login is true and superusers may not use single sign-on: only members of auth.admin_roles (%v) that are not superusers can be admin", s.authConfig.AdminRoles)
		}
	}
	return nil
}

func (s *Server) oidcProvider(name string) *authn.OIDCProvider {
	for _, provider := range s.oidcProviders {
		if provider.Config().Name == name {
			return provider
		}
	}
	return nil
}

// oidcSecure reports whether the browser reaches Command Center over HTTPS. A
// proxy may end TLS, so the request cannot tell.
func (s *Server) oidcSecure() bool {
	return strings.HasPrefix(s.authConfig.ExternalURL, "https://")
}

func (s *Server) oidcCookie(value string, maxAge int) *http.Cookie {
	name := s.authConfig.CookieName + "_oidc"
	if s.oidcSecure() {
		// Browsers refuse this prefix from other hosts of the same domain.
		name = "__Host-" + name
	}
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.oidcSecure(),
		// Strict would keep the cookie away from the provider's redirect.
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

// handleOIDCLogin sends the browser to the login page of a provider.
func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	attempt := oidcAttempt{
		Provider: r.URL.Query().Get("provider"),
		State:    oauth2.GenerateVerifier(),
		Nonce:    oauth2.GenerateVerifier(),
		Verifier: oauth2.GenerateVerifier(),
		Return:   safeReturnPath(r.URL.Query().Get("return")),
	}
	provider := s.oidcProvider(attempt.Provider)
	if provider == nil {
		writeJSONError(w, http.StatusNotFound, "unknown identity provider")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), oidcLoginTimeout)
	defer cancel()
	target, err := provider.AuthCodeURL(ctx, attempt.State, attempt.Nonce, attempt.Verifier)
	if err != nil {
		s.logger.Errorf("single sign-on with %s: %v", attempt.Provider, err)
		redirectWithSSOError(w, r, attempt.Return, ssoUnavailable)
		return
	}
	value, err := json.Marshal(attempt)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start the login")
		return
	}
	http.SetCookie(w, s.oidcCookie(base64.RawURLEncoding.EncodeToString(value), int(oidcAttemptTTL.Seconds())))
	http.Redirect(w, r, target, http.StatusFound)
}

// handleOIDCCallback receives the browser back from the provider.
func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	provider := s.oidcProvider(strings.TrimPrefix(r.URL.Path, oidcCallbackPath))
	if provider == nil {
		writeJSONError(w, http.StatusNotFound, "unknown identity provider")
		return
	}
	name := provider.Config().Name
	query := r.URL.Query()
	attempt, ok := s.readOIDCAttempt(r)
	if !ok || attempt.Provider != name || subtle.ConstantTimeCompare([]byte(attempt.State), []byte(query.Get("state"))) != 1 {
		// The cookie stays: it can belong to a login in another tab.
		s.logger.Warnf("single sign-on with %s: the state does not belong to a login of this browser", name)
		redirectWithSSOError(w, r, "/", ssoExpired)
		return
	}
	http.SetCookie(w, s.oidcCookie("", -1))

	if code := query.Get("error"); code != "" {
		s.logger.Warnf("single sign-on with %s: the provider answered %.64q", name, code)
		switch code {
		case "access_denied":
			redirectWithSSOError(w, r, attempt.Return, ssoCancelled)
		case "temporarily_unavailable", "server_error":
			redirectWithSSOError(w, r, attempt.Return, ssoUnavailable)
		default:
			redirectWithSSOError(w, r, attempt.Return, ssoFailed)
		}
		return
	}
	if !s.oidcLimiter.Acquire() {
		redirectWithSSOError(w, r, attempt.Return, ssoUnavailable)
		return
	}
	defer s.oidcLimiter.Release()
	ctx, cancel := context.WithTimeout(r.Context(), oidcLoginTimeout)
	defer cancel()

	username, err := provider.Username(ctx, query.Get("code"), attempt.Nonce, attempt.Verifier)
	var token string
	if err == nil {
		token, err = s.authManager.IssueChecked(ctx, username, s.acceptOIDCRole(username, provider.Config().AllowSuperusers))
	}
	var identity *authn.Identity
	if err == nil {
		identity, err = s.authManager.Verify(token)
	}
	entry := audit.Entry{User: username, Action: "auth.login", Target: fmt.Sprintf("user=%s provider=%s", username, name), ClientIP: clientIP(r)}
	if err != nil {
		s.logger.Warnf("single sign-on with %s failed for %q: %v", name, username, err)
		code, status := ssoFailed, http.StatusUnauthorized
		switch {
		case errors.Is(err, authn.ErrOIDCDenied), errors.Is(err, authn.ErrRoleRevoked):
			code, status = ssoDenied, http.StatusForbidden
		case errors.Is(err, authn.ErrOIDCUnavailable), errors.Is(err, authn.ErrSessionCheckUnavailable):
			code, status = ssoUnavailable, http.StatusServiceUnavailable
		}
		entry.Outcome, entry.Status = auditOutcome(status), status
		s.recordAudit(entry)
		redirectWithSSOError(w, r, attempt.Return, code)
		return
	}
	s.writeSessionCookie(w, token, s.authConfig.SessionTTL, s.oidcSecure())
	entry.Role, entry.Outcome, entry.Status = string(identity.Role), "success", http.StatusOK
	s.recordAudit(entry)
	http.Redirect(w, r, attempt.Return, http.StatusFound)
}

// acceptOIDCRole keeps superusers out unless the provider may sign them in: a
// mistake at the provider must not give full control of the database. The role
// of the service account counts as one, whatever its rights are.
func (s *Server) acceptOIDCRole(username string, allowSuperusers bool) func(authn.RoleState) error {
	return func(state authn.RoleState) error {
		if !allowSuperusers && (state.Superuser || username == s.pgConfig.User) {
			return fmt.Errorf("%w: %q is a superuser or the service account, and allow_superusers is false", authn.ErrOIDCDenied, username)
		}
		return nil
	}
}

func (s *Server) readOIDCAttempt(r *http.Request) (oidcAttempt, bool) {
	var attempt oidcAttempt
	cookie, err := r.Cookie(s.oidcCookie("", 0).Name)
	if err != nil {
		return attempt, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || json.Unmarshal(raw, &attempt) != nil || attempt.State == "" || attempt.Nonce == "" || attempt.Verifier == "" {
		return attempt, false
	}
	attempt.Return = safeReturnPath(attempt.Return)
	return attempt, true
}

// safeReturnPath returns path when it is a page of this UI, or "/".
func safeReturnPath(path string) string {
	// A browser reads "//host" and "/\\host" as another host and drops tabs and
	// line breaks before that.
	if len(path) > maxReturnPathBytes || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.HasPrefix(path, "/api/") || strings.ContainsFunc(path, func(c rune) bool { return c <= ' ' || c == 0x7f || c == '\\' }) {
		return "/"
	}
	parsed, err := url.Parse(path)
	if err != nil || parsed.IsAbs() || parsed.Host != "" {
		return "/"
	}
	return path
}

func redirectWithSSOError(w http.ResponseWriter, r *http.Request, returnPath, code string) {
	target, err := url.Parse(returnPath)
	if err != nil {
		target = &url.URL{Path: "/"}
	}
	query := target.Query()
	query.Set("sso_error", code)
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}
