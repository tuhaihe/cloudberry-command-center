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
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validWebhook() NotificationChannelConfig {
	return NotificationChannelConfig{Name: "oncall", Type: "webhook", URLEnv: "HOOK_URL"}
}

func validEmail() NotificationChannelConfig {
	return NotificationChannelConfig{Name: "mail", Type: "email", SMTPAddr: "smtp.example.com:587", From: "cc@example.com", To: []string{"dba@example.com"}}
}

func validateChannels(channels ...NotificationChannelConfig) (NotificationsConfig, error) {
	cfg := DefaultNotificationsConfig()
	cfg.Channels = channels
	err := cfg.NormalizeAndValidate(DefaultAlertsConfig().RulesByID())
	return cfg, err
}

func TestNotificationDefaults(t *testing.T) {
	cfg, err := validateChannels(validWebhook(), validEmail())
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, cfg.GroupWait)
	assert.Equal(t, 4*time.Hour, cfg.RepeatInterval)
	assert.False(t, cfg.IncludeQueryText)
	assert.Equal(t, "warning", cfg.Channels[0].MinSeverity)
	assert.Equal(t, 10*time.Second, cfg.Channels[0].Timeout)
	assert.True(t, cfg.Channels[0].ShouldSendResolved())
	assert.Equal(t, SMTPStartTLS, cfg.Channels[1].TLS)
	assert.Equal(t, 30*time.Second, cfg.Channels[1].Timeout)
}

func TestNotificationValidation(t *testing.T) {
	for want, change := range map[string]func(hook, mail *NotificationChannelConfig){
		"duplicate channel name": func(_, mail *NotificationChannelConfig) { mail.Name = "oncall" },
		"channels[0].name":       func(hook, _ *NotificationChannelConfig) { hook.Name = "bad name" },
		"unknown rule id":        func(hook, _ *NotificationChannelConfig) { hook.Rules = []string{"nope"} },
		"min_severity":           func(hook, _ *NotificationChannelConfig) { hook.MinSeverity = "info" },
		"type must be":           func(hook, _ *NotificationChannelConfig) { hook.Type = "slack" },
		"url_env is required":    func(hook, _ *NotificationChannelConfig) { hook.URLEnv = "" },
		"timeout":                func(hook, _ *NotificationChannelConfig) { hook.Timeout = -1 },
		"smtp_addr":              func(_, mail *NotificationChannelConfig) { mail.SMTPAddr = "smtp.example.com" },
		"tls must be":            func(_, mail *NotificationChannelConfig) { mail.TLS = "ssl" },
		"must be set together":   func(_, mail *NotificationChannelConfig) { mail.UsernameEnv = "U" },
		"from is not":            func(_, mail *NotificationChannelConfig) { mail.From = "a@b\r\nBcc: c@d" },
		"to needs":               func(_, mail *NotificationChannelConfig) { mail.To = nil },
		"to[0] is not":           func(_, mail *NotificationChannelConfig) { mail.To = []string{"nobody"} },
		"not allowed with tls: none": func(_, mail *NotificationChannelConfig) {
			mail.TLS, mail.UsernameEnv, mail.PasswordEnv = "none", "U", "P"
		},
		"name of an environment variable,": func(hook, _ *NotificationChannelConfig) { hook.URLEnv = "https://hooks.example.com/SECRET" },
	} {
		hook, mail := validWebhook(), validEmail()
		change(&hook, &mail)
		_, err := validateChannels(hook, mail)
		require.Error(t, err, want)
		assert.Contains(t, err.Error(), want)
		assert.NotContains(t, err.Error(), "SECRET")
	}

	cfg := DefaultNotificationsConfig()
	cfg.UIBaseURL = "javascript:alert(1)"
	assert.Error(t, cfg.NormalizeAndValidate(nil))
}

func TestResolveSecrets(t *testing.T) {
	channel := validWebhook()
	channel.TokenEnv = "HOOK_TOKEN"
	lookup := func(values map[string]string) func(string) (string, bool) {
		return func(name string) (string, bool) { value, ok := values[name]; return value, ok }
	}
	secrets, err := channel.ResolveSecrets(lookup(map[string]string{"HOOK_URL": "https://h.example.com/x\n", "HOOK_TOKEN": "tok\n"}))
	require.NoError(t, err)
	assert.Equal(t, NotificationSecrets{URL: "https://h.example.com/x", Token: "tok"}, secrets)

	for want, values := range map[string]map[string]string{
		"HOOK_URL is not set":   {"HOOK_TOKEN": "tok"},
		"HOOK_TOKEN is not set": {"HOOK_URL": "https://h.example.com", "HOOK_TOKEN": " "},
		"HOOK_URL does not":     {"HOOK_URL": "ftp://SECRET", "HOOK_TOKEN": "tok"},
		"HOOK_TOKEN holds":      {"HOOK_URL": "https://h.example.com", "HOOK_TOKEN": "SECRET\r\nX: y"},
	} {
		_, err := channel.ResolveSecrets(lookup(values))
		require.Error(t, err, want)
		assert.Contains(t, err.Error(), want)
		assert.NotContains(t, err.Error(), "SECRET")
	}
}

func TestCoordinatorExampleNotificationsLoad(t *testing.T) {
	data, err := os.ReadFile("../../cmd/server/coordinator.yaml")
	require.NoError(t, err)
	_, example, found := strings.Cut(string(data), "# alerts:\n")
	require.True(t, found)
	example = "alerts:\n" + regexp.MustCompile(`(?m)^# `).ReplaceAllString(example, "")
	path := filepath.Join(t.TempDir(), "cc.yaml")
	require.NoError(t, os.WriteFile(path, []byte(example), 0o600))
	// Missing variables are reported when the service starts, not here, so
	// that the schema commands work without the secrets.
	cfg, err := ReadFromFile(path)
	require.NoError(t, err)
	require.Len(t, cfg.Alerts.Notifications.Channels, 2)
	assert.Equal(t, "critical", cfg.Alerts.Notifications.Channels[1].MinSeverity)
	assert.Equal(t, 4*time.Hour, cfg.Alerts.Notifications.RepeatInterval)
	assert.Equal(t, 15*time.Second, cfg.Alerts.EvaluationInterval)

	// A partial block keeps the other defaults.
	require.NoError(t, os.WriteFile(path, []byte("alerts:\n  notifications:\n    repeat_interval: 0s\n"), 0o600))
	cfg, err = ReadFromFile(path)
	require.NoError(t, err)
	assert.Zero(t, cfg.Alerts.Notifications.RepeatInterval)
	assert.Equal(t, 30*time.Second, cfg.Alerts.Notifications.GroupWait)
}
