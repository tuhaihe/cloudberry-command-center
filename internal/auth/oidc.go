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

package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/apache/cloudberry-command-center/internal/config"
)

var (
	// ErrOIDCUnavailable means the provider could not be reached.
	ErrOIDCUnavailable = errors.New("identity provider is not available")
	// ErrOIDCDenied means the provider vouched for the user, but the user may
	// not use Command Center.
	ErrOIDCDenied = errors.New("user may not sign in")
)

const (
	oidcTimeout = 10 * time.Second
	// maxRoleNameBytes is the longest name of a database role. PostgreSQL can
	// cut a longer one, which then matches another role.
	maxRoleNameBytes = 63
)

// OIDCProvider signs users in through one OpenID Connect provider.
type OIDCProvider struct {
	config      config.OIDCConfig
	secret      string
	redirectURL string
	client      *http.Client

	discovered atomic.Pointer[oidc.Provider]
	discovery  singleflight.Group
}

func NewOIDCProvider(cfg config.OIDCConfig, secret, redirectURL string) *OIDCProvider {
	client := &http.Client{
		Timeout: oidcTimeout,
		// A redirect could send the client secret and the code somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &OIDCProvider{config: cfg, secret: secret, redirectURL: redirectURL, client: client}
}

func (p *OIDCProvider) Config() config.OIDCConfig { return p.config }

// discover reads the provider's metadata at the first login, so that an outage
// of the provider does not stop Command Center from starting.
func (p *OIDCProvider) discover(ctx context.Context) (*oidc.Provider, error) {
	if provider := p.discovered.Load(); provider != nil {
		return provider, nil
	}
	result, err, _ := p.discovery.Do("", func() (any, error) {
		// Shared by all waiting logins, so it must outlive this request.
		provider, err := oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), p.client), p.config.IssuerURL)
		if err != nil {
			return nil, err
		}
		if err := checkEndpoints(provider); err != nil {
			return nil, err
		}
		p.discovered.Store(provider)
		return provider, nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: discovery: %w", ErrOIDCUnavailable, err)
	}
	return result.(*oidc.Provider), nil
}

// checkEndpoints refuses metadata that leads from an https issuer to plain http,
// for example behind a proxy that is not set up correctly.
func checkEndpoints(provider *oidc.Provider) error {
	var metadata struct {
		JWKSURL string `json:"jwks_uri"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return err
	}
	for name, endpoint := range map[string]string{
		"authorization_endpoint": provider.Endpoint().AuthURL,
		"token_endpoint":         provider.Endpoint().TokenURL,
		"jwks_uri":               metadata.JWKSURL,
	} {
		// Some providers put a policy name into the query.
		address, _, _ := strings.Cut(endpoint, "?")
		if _, err := config.SecureURL(address); err != nil {
			return fmt.Errorf("%s of the provider %w", name, err)
		}
	}
	return nil
}

func (p *OIDCProvider) oauth2Config(provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     p.config.ClientID,
		ClientSecret: p.secret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  p.redirectURL,
		Scopes:       p.config.Scopes,
	}
}

// AuthCodeURL returns the address of the provider's login page.
func (p *OIDCProvider) AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	provider, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	return p.oauth2Config(provider).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil
}

// Username exchanges the authorization code and returns the name of the
// database role from the verified ID token. The caller has checked the state,
// and still has to check the role. With ErrOIDCDenied the name can be set too,
// for the audit log.
func (p *OIDCProvider) Username(ctx context.Context, code, nonce, verifier string) (string, error) {
	provider, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	ctx = oidc.ClientContext(ctx, p.client)
	token, err := p.oauth2Config(provider).Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) {
			// The body stays out of the log: it is under the provider's control.
			return "", fmt.Errorf("code exchange refused: status=%d error=%.64q", refused.Response.StatusCode, refused.ErrorCode)
		}
		return "", fmt.Errorf("%w: code exchange: %w", ErrOIDCUnavailable, err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return "", errors.New("the token response has no ID token")
	}
	// Checks the signature, issuer, audience and expiry.
	idToken, err := provider.Verifier(&oidc.Config{ClientID: p.config.ClientID}).Verify(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("ID token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return "", errors.New("ID token: nonce does not match")
	}
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		return "", fmt.Errorf("ID token claims: %w", err)
	}
	return usernameFromClaims(p.config, claims)
}

func usernameFromClaims(cfg config.OIDCConfig, claims map[string]any) (string, error) {
	username, _ := claims[cfg.UsernameClaim].(string)
	if username == "" {
		return "", fmt.Errorf("%w: claim %q is missing", ErrOIDCDenied, cfg.UsernameClaim)
	}
	if len(username) > maxRoleNameBytes || strings.ContainsFunc(username, unicode.IsControl) {
		return "", fmt.Errorf("%w: claim %q is not a role name", ErrOIDCDenied, cfg.UsernameClaim)
	}
	// Anyone can type an address they do not own into some providers, which can
	// also use it as the user name.
	if cfg.UsernameClaim == "email" || strings.Contains(username, "@") {
		email, _ := claims["email"].(string)
		if verified, _ := claims["email_verified"].(bool); !verified || !strings.EqualFold(username, email) {
			return username, fmt.Errorf("%w: the e-mail address is not verified", ErrOIDCDenied)
		}
	}
	if len(cfg.AllowedGroups) > 0 && !inGroups(claims[cfg.GroupsClaim], cfg.AllowedGroups) {
		return username, fmt.Errorf("%w: the user is in none of the allowed groups", ErrOIDCDenied)
	}
	return username, nil
}

// inGroups accepts one group as a string or several as a list.
func inGroups(claim any, allowed []string) bool {
	values, ok := claim.([]any)
	if !ok {
		values = []any{claim}
	}
	return slices.ContainsFunc(values, func(value any) bool {
		group, ok := value.(string)
		return ok && slices.Contains(allowed, group)
	})
}
