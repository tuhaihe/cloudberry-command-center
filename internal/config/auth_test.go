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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeCookieSecure(t *testing.T) {
	for input, want := range map[string]string{"": "auto", "auto": "auto", "Always": "always", "never": "never"} {
		got, err := NormalizeCookieSecure(input)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, err := NormalizeCookieSecure("sometimes")
	assert.Error(t, err)
}

func TestDefaultRole(t *testing.T) {
	for input, want := range map[string]string{"": "basic", "basic": "basic", "Self": "self"} {
		cfg := AuthConfig{Enabled: true, DefaultRole: input + " "}
		require.NoError(t, cfg.normalizeDefaultRole())
		assert.Equal(t, want, cfg.DefaultRole)
	}
	for _, role := range []string{"operator", "admin", "none"} {
		cfg := AuthConfig{Enabled: true, DefaultRole: role}
		assert.ErrorContains(t, cfg.normalizeDefaultRole(), "auth.default_role must be basic or self")
	}
	assert.Equal(t, "basic", DefaultAuthConfig().DefaultRole)
}

func TestSelfNeedsAuthentication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	read := func(auth string) (*Config, error) {
		require.NoError(t, os.WriteFile(path, []byte(auth), 0o600))
		return ReadFromFile(path)
	}
	_, err := read("auth:\n  enabled: false\n  default_role: self\n")
	require.ErrorContains(t, err, "auth.default_role: self needs auth.enabled: true")

	cfg, err := read("auth:\n  enabled: true\n  default_role: self\n  basic_roles: [analysts]\n")
	require.NoError(t, err)
	assert.Equal(t, "self", cfg.Auth.DefaultRole)
	assert.Equal(t, []string{"analysts"}, cfg.Auth.BasicRoles)

	cfg, err = read("auth:\n  enabled: false\n")
	require.NoError(t, err)
	assert.Equal(t, "basic", cfg.Auth.DefaultRole)
}
