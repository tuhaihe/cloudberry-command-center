/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed
 * with this work for additional information regarding copyright
 * ownership. The ASF licenses this file to You under the Apache
 * License, Version 2.0 (the "License"); you may not use this file
 * except in compliance with the License. You may obtain a copy of the
 * License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
 * implied. See the License for the specific language governing
 * permissions and limitations under the License.
 */

package httpui

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

const testClientSecret = "test-only-client-secret"

// fakeIDP is an OpenID provider that has already signed the user in. Like a
// real one it accepts each code once and checks the PKCE verifier.
type fakeIDP struct {
	*httptest.Server
	key       *rsa.PrivateKey
	challenge string
	claims    map[string]any
	used      bool
	noIDToken bool
}

// testDiscovery is the metadata of a provider at issuer.
func testDiscovery(issuer, tokenURL string) string {
	return `{"issuer":"` + issuer + `","authorization_endpoint":"` + issuer + `/auth?policy=p","token_endpoint":"` + tokenURL + `","jwks_uri":"` + issuer + `/keys"}`
}

func newFakeIDP(t *testing.T) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	idp := &fakeIDP{key: key}
	keys := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "k", Algorithm: "RS256"}}}
	mux := http.NewServeMux()
	mux.Handle("/", keys)
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_, secret, _ := r.BasicAuth()
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		w.Header().Set("Content-Type", "application/json")
		if idp.used || r.FormValue("code") != "good-code" || secret != testClientSecret ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != idp.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"internal detail"}`))
			return
		}
		idp.used = true
		response := map[string]any{"access_token": "a", "token_type": "Bearer"}
		if !idp.noIDToken {
			payload, _ := json.Marshal(idp.claims)
			response["id_token"] = oidctest.SignIDToken(idp.key, "k", "RS256", string(payload))
		}
		_ = json.NewEncoder(w).Encode(response)
	})
	idp.Server = httptest.NewServer(mux)
	t.Cleanup(idp.Close)
	keys.SetIssuer(idp.URL)
	return idp
}

func oidcTestServer(t *testing.T, idp *fakeIDP, change func(*config.OIDCConfig)) *Server {
	t.Helper()
	provider := config.OIDCConfig{
		Name: "corp", DisplayName: "Corp", IssuerURL: idp.URL, ClientID: "cc", ClientSecretEnv: "TEST_SECRET",
		Scopes: []string{"openid"}, UsernameClaim: "preferred_username", GroupsClaim: "groups",
	}
	if change != nil {
		change(&provider)
	}
	other := provider
	other.Name = "other"
	server := newTestServer()
	server.ConfigureAuth(config.AuthConfig{
		Enabled: true, SessionTTL: time.Hour, ExternalURL: "https://cc.example.com", OIDC: []config.OIDCConfig{provider, other},
	}, config.PGConfig{User: "cc_service"})
	require.NoError(t, server.ConfigureOIDC(func(string) (string, bool) { return testClientSecret, true }))
	server.authManager.SetRoleValidator(func(_ context.Context, username string) (authn.RoleState, error) {
		switch username {
		case "alice", "cc_service", "alice@example.com":
			return authn.RoleState{Role: authn.RoleOperator}, nil
		case "gpadmin":
			return authn.RoleState{Role: authn.RoleAdmin, Superuser: true}, nil
		case "db_down":
			return authn.RoleState{}, errors.New("connection refused to host-1")
		default:
			return authn.RoleState{}, authn.ErrRoleRevoked
		}
	}, time.Hour)
	return server
}

func oidcGet(server *Server, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	server.RegisterRoutes(mux)
	r := httptest.NewRequest(http.MethodGet, target, nil)
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	server.authMiddleware(mux).ServeHTTP(w, r)
	return w
}

// startOIDC starts a login and lets the provider prepare the claims of alice.
func startOIDC(t *testing.T, server *Server, idp *fakeIDP, returnPath string) (state string, cookie *http.Cookie) {
	t.Helper()
	w := oidcGet(server, "/api/auth/oidc/login?"+url.Values{"provider": {"corp"}, "return": {returnPath}}.Encode())
	require.Equal(t, http.StatusFound, w.Code)
	target, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	query := target.Query()
	assert.Equal(t, "S256", query.Get("code_challenge_method"))
	assert.Equal(t, "https://cc.example.com/api/auth/oidc/callback/corp", query.Get("redirect_uri"))
	require.Len(t, w.Result().Cookies(), 1)
	cookie = w.Result().Cookies()[0]
	assert.Equal(t, "__Host-cc_session_oidc", cookie.Name)
	assert.True(t, cookie.HttpOnly && cookie.Secure)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)

	idp.used = false
	idp.challenge = query.Get("code_challenge")
	idp.claims = map[string]any{
		"iss": idp.URL, "aud": "cc", "sub": "1", "nonce": query.Get("nonce"),
		"exp": time.Now().Add(time.Minute).Unix(), "preferred_username": "alice", "groups": []string{"staff", "dba"},
	}
	return query.Get("state"), cookie
}

func callbackURL(state string) string {
	return "/api/auth/oidc/callback/corp?" + url.Values{"code": {"good-code"}, "state": {state}}.Encode()
}

func sessionCookieOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == "cc_session" {
			return cookie
		}
	}
	return nil
}

func TestOIDCLogin(t *testing.T) {
	idp := newFakeIDP(t)
	server := oidcTestServer(t, idp, nil)
	core, logs := observer.New(zap.DebugLevel)
	server.logger = zap.New(core).Sugar()
	state, cookie := startOIDC(t, server, idp, "/queries?user=bob")

	w := oidcGet(server, callbackURL(state), cookie)
	require.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/queries?user=bob", w.Header().Get("Location"))
	session := sessionCookieOf(w)
	require.NotNil(t, session)
	assert.True(t, session.HttpOnly && session.Secure, "TLS ends at the proxy")
	assert.Equal(t, http.SameSiteStrictMode, session.SameSite)

	me := oidcGet(server, "/api/auth/me", session)
	assert.Contains(t, me.Body.String(), `"username":"alice","role":"operator"`)
	entry := server.auditLog.List(1)[0]
	assert.Equal(t, "user=alice provider=corp", entry.Target)
	assert.Equal(t, "success", entry.Outcome)

	// The same answer of the provider a second time: the browser has dropped the
	// cookie. With a copy of the cookie the provider refuses the code.
	w = oidcGet(server, callbackURL(state))
	assert.Equal(t, "/?sso_error=expired", w.Header().Get("Location"))
	w = oidcGet(server, callbackURL(state), cookie)
	assert.Equal(t, "/queries?sso_error=failed&user=bob", w.Header().Get("Location"))
	assert.Nil(t, sessionCookieOf(w))

	for _, line := range logs.All() {
		assert.NotContains(t, line.Message, testClientSecret)
		assert.NotContains(t, line.Message, "internal detail")
	}
}

func TestOIDCRejectsAttacks(t *testing.T) {
	idp := newFakeIDP(t)
	server := oidcTestServer(t, idp, func(c *config.OIDCConfig) { c.AllowedGroups = []string{"dba"} })
	foreignKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	claim := func(name string, value any) func() { return func() { idp.claims[name] = value } }
	tests := map[string]struct {
		change func()
		code   string
	}{
		"wrong audience":       {claim("aud", "another-app"), ssoFailed},
		"wrong issuer":         {claim("iss", "https://evil.example.com"), ssoFailed},
		"expired token":        {claim("exp", time.Now().Add(-time.Minute).Unix()), ssoFailed},
		"wrong nonce":          {claim("nonce", "x"), ssoFailed},
		"missing nonce":        {func() { delete(idp.claims, "nonce") }, ssoFailed},
		"foreign key":          {func() { idp.key = foreignKey }, ssoFailed},
		"no ID token":          {func() { idp.noIDToken = true }, ssoFailed},
		"wrong PKCE verifier":  {func() { idp.challenge = "x" }, ssoFailed},
		"no user name":         {func() { delete(idp.claims, "preferred_username") }, ssoDenied},
		"unknown role":         {claim("preferred_username", "nobody"), ssoDenied},
		"other case":           {claim("preferred_username", "Alice"), ssoDenied},
		"superuser":            {claim("preferred_username", "gpadmin"), ssoDenied},
		"service account":      {claim("preferred_username", "cc_service"), ssoDenied},
		"name that is cut":     {claim("preferred_username", strings.Repeat("a", 64)), ssoDenied},
		"no allowed group":     {claim("groups", []string{"staff"}), ssoDenied},
		"no group claim":       {func() { delete(idp.claims, "groups") }, ssoDenied},
		"database unavailable": {claim("preferred_username", "db_down"), ssoUnavailable},
		"unverified e-mail as user name": {func() {
			idp.claims["preferred_username"], idp.claims["email"] = "alice@example.com", "Alice@example.com"
		}, ssoDenied},
		"e-mail as user name without the e-mail claim": {claim("preferred_username", "alice@example.com"), ssoDenied},
		"e-mail of someone else as user name": {func() {
			idp.claims["preferred_username"] = "alice@example.com"
			idp.claims["email"], idp.claims["email_verified"] = "mallory@example.com", true
		}, ssoDenied},
	}
	key := idp.key
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			idp.key, idp.noIDToken = key, false
			state, cookie := startOIDC(t, server, idp, "/")
			test.change()
			w := oidcGet(server, callbackURL(state), cookie)
			assert.Equal(t, http.StatusFound, w.Code)
			assert.Equal(t, "/?sso_error="+test.code, w.Header().Get("Location"))
			assert.Nil(t, sessionCookieOf(w))
			assert.Zero(t, server.authManager.SessionCount())
			entry := server.auditLog.List(1)[0]
			assert.NotEqual(t, "success", entry.Outcome)
			if name == "no allowed group" {
				assert.Equal(t, "alice", entry.User)
			}
		})
	}
}

func TestOIDCStateIsBoundToTheBrowser(t *testing.T) {
	idp := newFakeIDP(t)
	server := oidcTestServer(t, idp, nil)
	state, cookie := startOIDC(t, server, idp, "/")
	otherState, _ := startOIDC(t, server, idp, "/")

	for name, w := range map[string]*httptest.ResponseRecorder{
		"changed state":              oidcGet(server, callbackURL(state+"x"), cookie),
		"no state":                   oidcGet(server, callbackURL(""), cookie),
		"login of another browser":   oidcGet(server, callbackURL(otherState), cookie),
		"no cookie":                  oidcGet(server, callbackURL(state)),
		"empty cookie":               oidcGet(server, callbackURL(""), &http.Cookie{Name: cookie.Name, Value: "e30"}),
		"answer of another provider": oidcGet(server, strings.Replace(callbackURL(state), "/corp?", "/other?", 1), cookie),
	} {
		assert.Equal(t, "/?sso_error=expired", w.Header().Get("Location"), name)
		assert.Nil(t, sessionCookieOf(w), name)
	}
	assert.False(t, idp.used, "no code may reach the provider")
	assert.Equal(t, http.StatusNotFound, oidcGet(server, "/api/auth/oidc/callback/nope").Code)
	assert.Equal(t, http.StatusNotFound, oidcGet(server, "/api/auth/oidc/login?provider=nope").Code)
}

func TestOIDCProviderErrors(t *testing.T) {
	idp := newFakeIDP(t)
	server := oidcTestServer(t, idp, nil)
	for providerError, want := range map[string]string{
		"access_denied": ssoCancelled, "temporarily_unavailable": ssoUnavailable, "<script>": ssoFailed,
	} {
		state, cookie := startOIDC(t, server, idp, "/locks")
		w := oidcGet(server, callbackURL(state)+"&error="+url.QueryEscape(providerError), cookie)
		assert.Equal(t, "/locks?sso_error="+want, w.Header().Get("Location"))
	}
	idp.Close()
	server = oidcTestServer(t, idp, nil)
	w := oidcGet(server, "/api/auth/oidc/login?provider=corp&return=/locks")
	assert.Equal(t, "/locks?sso_error=unavailable", w.Header().Get("Location"))
}

func TestOIDCKeepsToSecureEndpoints(t *testing.T) {
	var metadata string
	redirected := false
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(metadata))
	})
	mux.HandleFunc("/moved/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/target", func(http.ResponseWriter, *http.Request) { redirected = true })
	idp := &fakeIDP{Server: httptest.NewServer(mux)}
	defer idp.Close()
	login := func(server *Server) string {
		return oidcGet(server, "/api/auth/oidc/login?provider=corp").Header().Get("Location")
	}

	metadata = testDiscovery(idp.URL, "http://sso.example.com/token")
	assert.Equal(t, "/?sso_error=unavailable", login(oidcTestServer(t, idp, nil)))
	metadata = testDiscovery(idp.URL, "https://sso.example.com/token")
	assert.True(t, strings.HasPrefix(login(oidcTestServer(t, idp, nil)), idp.URL+"/auth?policy=p&"))
	moved := oidcTestServer(t, idp, func(c *config.OIDCConfig) { c.IssuerURL += "/moved" })
	assert.Equal(t, "/?sso_error=unavailable", login(moved))
	assert.False(t, redirected)
}

func TestOIDCVerifiedEmail(t *testing.T) {
	idp := newFakeIDP(t)
	server := oidcTestServer(t, idp, func(c *config.OIDCConfig) { c.UsernameClaim = "email" })
	for value, want := range map[any]string{true: "/", false: "/?sso_error=denied", "true": "/?sso_error=denied", nil: "/?sso_error=denied"} {
		state, cookie := startOIDC(t, server, idp, "/")
		idp.claims["email"], idp.claims["email_verified"] = "alice@example.com", value
		assert.Equal(t, want, oidcGet(server, callbackURL(state), cookie).Header().Get("Location"), "%v", value)
	}
}

func TestOIDCSuperuser(t *testing.T) {
	idp := newFakeIDP(t)
	server := oidcTestServer(t, idp, func(c *config.OIDCConfig) { c.AllowSuperusers = true })
	state, cookie := startOIDC(t, server, idp, "/")
	idp.claims["preferred_username"] = "gpadmin"
	assert.NotNil(t, sessionCookieOf(oidcGet(server, callbackURL(state), cookie)))

	// A role that becomes a superuser later loses the session at the re-check.
	server = oidcTestServer(t, idp, nil)
	state, cookie = startOIDC(t, server, idp, "/")
	session := sessionCookieOf(oidcGet(server, callbackURL(state), cookie))
	require.NotNil(t, session)
	server.authManager.SetRoleValidator(func(context.Context, string) (authn.RoleState, error) {
		return authn.RoleState{Role: authn.RoleAdmin, Superuser: true}, nil
	}, 0)
	assert.Contains(t, oidcGet(server, "/api/auth/me", session).Body.String(), `"authenticated":false`)
	assert.Zero(t, server.authManager.SessionCount())
}

func TestSafeReturnPath(t *testing.T) {
	for _, path := range []string{"/", "/queries?user=a%20b&x=/y", "/query/1/2"} {
		assert.Equal(t, path, safeReturnPath(path))
	}
	for _, path := range []string{
		"", "queries", "https://evil.example.com", "//evil.example.com", "/\\evil.example.com", "\\\\evil.example.com",
		"/\t/evil.example.com", "/\n/evil.example.com", " //evil.example.com", "javascript:alert(1)", "/api/auth/logout",
		"/" + strings.Repeat("a", maxReturnPathBytes),
	} {
		assert.Equal(t, "/", safeReturnPath(path), "%q", path)
	}
}

func TestDatabaseLoginCanBeTurnedOff(t *testing.T) {
	server := newLoginTestServer()
	server.authConfig.DisableDatabaseLogin = true
	server.authenticateLogin = func(context.Context, config.PGConfig, config.AuthConfig, string, string) (*authn.Identity, error) {
		t.Error("the password must not reach the database")
		return nil, authn.ErrInvalidCredentials
	}
	assert.Equal(t, http.StatusForbidden, postLogin(server, `{"username":"alice","password":"x"}`).Code)
	assert.Contains(t, oidcGet(server, "/api/auth/me").Body.String(), `"databaseLogin":false,"providers":[]`)
}

func TestConfigureOIDCWarnsAboutLockout(t *testing.T) {
	warnings := func(cfg config.AuthConfig) string {
		server := newTestServer()
		cfg.Enabled = true
		server.ConfigureAuth(cfg, config.PGConfig{})
		core, logs := observer.New(zap.WarnLevel)
		server.logger = zap.New(core).Sugar()
		require.NoError(t, server.ConfigureOIDC(func(string) (string, bool) { return "", false }))
		if logs.Len() == 0 {
			return ""
		}
		return logs.All()[0].Message
	}
	corp := config.OIDCConfig{Name: "corp"}
	assert.Contains(t, warnings(config.AuthConfig{DisableDatabaseLogin: true}), "NOBODY can sign in")
	assert.Contains(t, warnings(config.AuthConfig{DisableDatabaseLogin: true, OIDC: []config.OIDCConfig{corp}}), "superusers may not")
	assert.Empty(t, warnings(config.AuthConfig{OIDC: []config.OIDCConfig{corp}}))
	corp.AllowSuperusers = true
	assert.Empty(t, warnings(config.AuthConfig{DisableDatabaseLogin: true, OIDC: []config.OIDCConfig{corp}}))
}
