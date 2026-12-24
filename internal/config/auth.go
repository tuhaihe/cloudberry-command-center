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
	"strings"
	"time"
)

// Cookie Secure attribute modes for auth.cookie_secure.
const (
	CookieSecureAuto   = "auto"
	CookieSecureAlways = "always"
	CookieSecureNever  = "never"
)

// DefaultSessionRevalidateInterval is how often a live session's database role
// is re-checked when auth.session_revalidate_interval is not set.
const DefaultSessionRevalidateInterval = 5 * time.Minute

// Values of auth.default_role. They are also the names of the UI roles.
const (
	DefaultRoleBasic = "basic"
	DefaultRoleSelf  = "self"
)

// AuthConfig controls the first authentication/authorization slice. Users log
// in with a Cloudberry database role; role membership maps to UI permissions.
type AuthConfig struct {
	Enabled       bool          `config:"enabled" yaml:"enabled" json:"enabled"`
	SessionSecret string        `config:"session_secret" yaml:"session_secret" json:"-"`
	SessionTTL    time.Duration `config:"session_ttl" yaml:"session_ttl" json:"sessionTtl"`
	CookieName    string        `config:"cookie_name" yaml:"cookie_name" json:"cookieName"`
	// CookieSecure controls the session cookie Secure attribute: "auto" sets it
	// only when the request arrived over TLS, "always" sets it unconditionally
	// (use behind a TLS-terminating proxy), "never" never sets it.
	CookieSecure string `config:"cookie_secure" yaml:"cookie_secure" json:"cookieSecure"`
	// SessionRevalidateInterval is how long a session's role and login ability
	// are trusted before they are re-checked against the database. Mutating
	// requests always re-check.
	SessionRevalidateInterval time.Duration `config:"session_revalidate_interval" yaml:"session_revalidate_interval" json:"sessionRevalidateInterval"`
	AdminRoles                []string      `config:"admin_roles" yaml:"admin_roles" json:"adminRoles"`
	OperatorRoles             []string      `config:"operator_roles" yaml:"operator_roles" json:"operatorRoles"`
	// DefaultRole is the UI role of a database role that is in none of the
	// lists: "basic" or "self". BasicRoles is only for "self": its members are
	// still "basic".
	DefaultRole   string   `config:"default_role" yaml:"default_role" json:"defaultRole"`
	BasicRoles    []string `config:"basic_roles" yaml:"basic_roles" json:"basicRoles"`
	AuditLogFile  string   `config:"audit_log_file" yaml:"audit_log_file" json:"-"`
	AuditLogLimit int      `config:"audit_log_limit" yaml:"audit_log_limit" json:"auditLogLimit"`
	// DisableDatabaseLogin turns off the login with a database password, so that
	// only the OIDC providers are left.
	DisableDatabaseLogin bool `config:"disable_database_login" yaml:"disable_database_login" json:"disableDatabaseLogin"`
	// ExternalURL is the address users open in the browser. The OIDC redirect
	// URL is built from it and never from request headers.
	ExternalURL string       `config:"external_url" yaml:"external_url" json:"externalUrl"`
	OIDC        []OIDCConfig `config:"oidc" yaml:"oidc" json:"oidc"`
}

func DefaultAuthConfig() AuthConfig {
	return AuthConfig{
		Enabled:                   true,
		SessionTTL:                12 * time.Hour,
		CookieName:                "cc_session",
		CookieSecure:              CookieSecureAuto,
		SessionRevalidateInterval: DefaultSessionRevalidateInterval,
		AdminRoles:                []string{"gpadmin"},
		OperatorRoles:             nil,
		DefaultRole:               DefaultRoleBasic,
		AuditLogLimit:             1000,
	}
}

// normalizeDefaultRole checks default_role. "self" without authentication is an
// error: everyone would have full access while the configuration says otherwise.
func (c *AuthConfig) normalizeDefaultRole() error {
	switch role := strings.ToLower(strings.TrimSpace(c.DefaultRole)); role {
	case "", DefaultRoleBasic:
		c.DefaultRole = DefaultRoleBasic
	case DefaultRoleSelf:
		if !c.Enabled {
			return fmt.Errorf("auth.default_role: self needs auth.enabled: true")
		}
		c.DefaultRole = DefaultRoleSelf
	default:
		return fmt.Errorf("auth.default_role must be basic or self, got %q", c.DefaultRole)
	}
	return nil
}

// NormalizeCookieSecure returns the canonical cookie_secure mode. An empty
// value means "auto"; an unknown value is an error.
func NormalizeCookieSecure(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", CookieSecureAuto:
		return CookieSecureAuto, nil
	case CookieSecureAlways:
		return CookieSecureAlways, nil
	case CookieSecureNever:
		return CookieSecureNever, nil
	default:
		return CookieSecureAuto, fmt.Errorf("auth.cookie_secure must be auto, always or never, got %q", mode)
	}
}
