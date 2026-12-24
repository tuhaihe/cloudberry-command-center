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

package config

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The name is part of the redirect URL and is shown in the audit log.
var oidcNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// OIDCConfig is one OpenID Connect provider of the Web UI login.
type OIDCConfig struct {
	Name        string `config:"name" yaml:"name" json:"name"`
	DisplayName string `config:"display_name" yaml:"display_name" json:"displayName"`
	IssuerURL   string `config:"issuer_url" yaml:"issuer_url" json:"issuerUrl"`
	ClientID    string `config:"client_id" yaml:"client_id" json:"clientId"`
	// ClientSecret or the variable named by ClientSecretEnv; both are empty for
	// a public client.
	ClientSecret    string   `config:"client_secret" yaml:"client_secret" json:"-"`
	ClientSecretEnv string   `config:"client_secret_env" yaml:"client_secret_env" json:"clientSecretEnv"`
	Scopes          []string `config:"scopes" yaml:"scopes" json:"scopes"`
	// UsernameClaim holds the exact name of the database role. It has no default:
	// only the administrator knows which claim users cannot change themselves.
	UsernameClaim string `config:"username_claim" yaml:"username_claim" json:"usernameClaim"`
	// AllowedGroups limits the login to users with one of these values in
	// GroupsClaim. Empty means no limit.
	GroupsClaim   string   `config:"groups_claim" yaml:"groups_claim" json:"groupsClaim"`
	AllowedGroups []string `config:"allowed_groups" yaml:"allowed_groups" json:"allowedGroups"`
	// AllowSuperusers lets superusers and the role of coordinator_connection
	// sign in through this provider.
	AllowSuperusers bool `config:"allow_superusers" yaml:"allow_superusers" json:"allowSuperusers"`
}

// ResolveClientSecret returns the client secret, from the environment when
// client_secret_env is set. The error names the variable, never its value.
func (c OIDCConfig) ResolveClientSecret(lookup func(string) (string, bool)) (string, error) {
	if c.ClientSecretEnv == "" {
		return c.ClientSecret, nil
	}
	value, _ := lookup(c.ClientSecretEnv)
	if value = strings.TrimSpace(value); value == "" {
		return "", fmt.Errorf("auth.oidc %q: environment variable %s is not set", c.Name, c.ClientSecretEnv)
	}
	return value, nil
}

func (c *AuthConfig) normalizeOIDC() error {
	if len(c.OIDC) == 0 {
		return nil
	}
	external, err := SecureURL(c.ExternalURL)
	if err != nil {
		return fmt.Errorf("auth.external_url %w", err)
	}
	if strings.Trim(external.Path, "/") != "" {
		return fmt.Errorf("auth.external_url must not have a path")
	}
	c.ExternalURL = external.Scheme + "://" + external.Host

	seen := make(map[string]bool, len(c.OIDC))
	for i := range c.OIDC {
		provider := &c.OIDC[i]
		if !oidcNamePattern.MatchString(provider.Name) {
			return fmt.Errorf("auth.oidc[%d].name must be 1-32 lower-case letters, digits, '_' or '-'", i)
		}
		if seen[provider.Name] {
			return fmt.Errorf("auth.oidc: duplicate name %q", provider.Name)
		}
		seen[provider.Name] = true
		if err := provider.normalize(); err != nil {
			return fmt.Errorf("auth.oidc %q: %w", provider.Name, err)
		}
	}
	return nil
}

func (c *OIDCConfig) normalize() error {
	if _, err := SecureURL(c.IssuerURL); err != nil {
		return fmt.Errorf("issuer_url %w", err)
	}
	if c.ClientID == "" {
		return fmt.Errorf("client_id is required")
	}
	if c.UsernameClaim == "" {
		return fmt.Errorf("username_claim is required: a claim that users cannot change themselves, with the name of the database role")
	}
	if c.ClientSecret != "" && c.ClientSecretEnv != "" {
		return fmt.Errorf("set client_secret or client_secret_env, not both")
	}
	// The value is not repeated: it can be a secret put here by mistake.
	if c.ClientSecretEnv != "" && !envNamePattern.MatchString(c.ClientSecretEnv) {
		return fmt.Errorf("client_secret_env must be the name of an environment variable")
	}
	if c.DisplayName == "" {
		c.DisplayName = c.Name
	}
	if c.GroupsClaim == "" {
		c.GroupsClaim = "groups"
	}
	if len(c.Scopes) == 0 {
		c.Scopes = []string{"openid", "profile", "email"}
	} else if !slices.Contains(c.Scopes, "openid") {
		c.Scopes = append([]string{"openid"}, c.Scopes...)
	}
	return nil
}

// SecureURL accepts https, and http only for this host: the login codes and
// the session cookie travel over these URLs.
func SecureURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("must be a URL without credentials, query or fragment")
	}
	ip := net.ParseIP(parsed.Hostname())
	loopback := parsed.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !loopback) {
		return nil, fmt.Errorf("must start with https:// (http:// only for localhost)")
	}
	return parsed, nil
}
