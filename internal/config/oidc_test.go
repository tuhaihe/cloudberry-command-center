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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOIDCConfigFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
auth:
  external_url: https://cc.example.com/
  disable_database_login: true
  oidc:
    - name: corp
      issuer_url: https://sso.example.com/realms/main
      client_id: command-center
      client_secret_env: CC_OIDC_CLIENT_SECRET
      username_claim: preferred_username
      scopes: [profile]
      allowed_groups: [cc-users]
`), 0o600))
	cfg, err := ReadFromFile(path)
	require.NoError(t, err)
	assert.Equal(t, "https://cc.example.com", cfg.Auth.ExternalURL)
	assert.True(t, cfg.Auth.DisableDatabaseLogin)
	require.Len(t, cfg.Auth.OIDC, 1)
	provider := cfg.Auth.OIDC[0]
	assert.Equal(t, "corp", provider.DisplayName)
	assert.Equal(t, []string{"openid", "profile"}, provider.Scopes)
	assert.Equal(t, "groups", provider.GroupsClaim)
	assert.False(t, provider.AllowSuperusers)

	secret, err := provider.ResolveClientSecret(func(name string) (string, bool) { return name + "\n", true })
	require.NoError(t, err)
	assert.Equal(t, "CC_OIDC_CLIENT_SECRET", secret)
	_, err = provider.ResolveClientSecret(func(string) (string, bool) { return "", false })
	assert.ErrorContains(t, err, "CC_OIDC_CLIENT_SECRET is not set")
}

func TestOIDCConfigErrors(t *testing.T) {
	for want, change := range map[string]func(*AuthConfig, *OIDCConfig){
		"external_url must be a URL":         func(c *AuthConfig, _ *OIDCConfig) { c.ExternalURL = "" },
		"external_url must start with":       func(c *AuthConfig, _ *OIDCConfig) { c.ExternalURL = "http://cc.example.com" },
		"external_url must not have":         func(c *AuthConfig, _ *OIDCConfig) { c.ExternalURL = "https://cc.example.com/cc" },
		"issuer_url must start with":         func(_ *AuthConfig, p *OIDCConfig) { p.IssuerURL = "http://sso.example.com" },
		"name must be":                       func(_ *AuthConfig, p *OIDCConfig) { p.Name = "a/b" },
		"client_id is required":              func(_ *AuthConfig, p *OIDCConfig) { p.ClientID = "" },
		"username_claim is required":         func(_ *AuthConfig, p *OIDCConfig) { p.UsernameClaim = "" },
		"not both":                           func(_ *AuthConfig, p *OIDCConfig) { p.ClientSecret, p.ClientSecretEnv = "a", "B" },
		"must be the name of an environment": func(_ *AuthConfig, p *OIDCConfig) { p.ClientSecretEnv = "pasted-secret" },
	} {
		provider := OIDCConfig{Name: "corp", IssuerURL: "http://localhost:8080", ClientID: "cc", UsernameClaim: "sub"}
		cfg := AuthConfig{ExternalURL: "http://127.0.0.1:1441"}
		change(&cfg, &provider)
		cfg.OIDC = []OIDCConfig{provider}
		err := cfg.normalizeOIDC()
		require.ErrorContains(t, err, want)
		assert.NotContains(t, err.Error(), "pasted-secret")
	}
	twice := OIDCConfig{Name: "corp", IssuerURL: "https://sso.example.com", ClientID: "cc", UsernameClaim: "sub"}
	cfg := AuthConfig{ExternalURL: "https://cc.example.com", OIDC: []OIDCConfig{twice, twice}}
	assert.ErrorContains(t, cfg.normalizeOIDC(), "duplicate name")
}
