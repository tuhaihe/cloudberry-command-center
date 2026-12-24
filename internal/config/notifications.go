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
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Notification channel types.
const (
	NotificationWebhook = "webhook"
	NotificationEmail   = "email"
)

// SMTP transport security modes for alerts.notifications.channels[].tls.
const (
	SMTPStartTLS = "starttls"
	SMTPTLS      = "tls"
	SMTPNone     = "none"
)

const (
	defaultWebhookTimeout = 10 * time.Second
	defaultEmailTimeout   = 30 * time.Second
)

var (
	channelNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	envNamePattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// NotificationsConfig configures delivery of alert events. Secrets are never
// part of it: the *_env fields name the environment variables that hold them.
type NotificationsConfig struct {
	// UIBaseURL is the external address of the web UI, used for links. Optional.
	UIBaseURL string `config:"ui_base_url" yaml:"ui_base_url" json:"uiBaseUrl"`
	// GroupWait is how long events of one channel are collected before they
	// are sent together. The first critical event does not wait.
	GroupWait time.Duration `config:"group_wait" yaml:"group_wait" json:"groupWait"`
	// RepeatInterval is how often an unacknowledged critical alert is sent
	// again. 0 disables reminders.
	RepeatInterval time.Duration `config:"repeat_interval" yaml:"repeat_interval" json:"repeatInterval"`
	// IncludeQueryText adds the SQL text, which may hold business data, to
	// query alerts.
	IncludeQueryText bool                        `config:"include_query_text" yaml:"include_query_text" json:"includeQueryText"`
	Channels         []NotificationChannelConfig `config:"channels" yaml:"channels" json:"channels"`
}

// NotificationChannelConfig is one delivery target.
type NotificationChannelConfig struct {
	Name        string `config:"name" yaml:"name" json:"name"`
	Type        string `config:"type" yaml:"type" json:"type"`
	MinSeverity string `config:"min_severity" yaml:"min_severity" json:"minSeverity"`
	// Rules limits the channel to these rule ids; empty means all rules.
	Rules []string `config:"rules" yaml:"rules" json:"rules"`
	// SendResolved defaults to true when unset.
	SendResolved *bool `config:"send_resolved" yaml:"send_resolved" json:"sendResolved"`
	// Timeout bounds one delivery attempt, including the connection.
	Timeout time.Duration `config:"timeout" yaml:"timeout" json:"timeout"`

	URLEnv   string `config:"url_env" yaml:"url_env" json:"urlEnv"`
	TokenEnv string `config:"token_env" yaml:"token_env" json:"tokenEnv"`

	SMTPAddr    string   `config:"smtp_addr" yaml:"smtp_addr" json:"smtpAddr"`
	TLS         string   `config:"tls" yaml:"tls" json:"tls"`
	UsernameEnv string   `config:"username_env" yaml:"username_env" json:"usernameEnv"`
	PasswordEnv string   `config:"password_env" yaml:"password_env" json:"passwordEnv"`
	From        string   `config:"from" yaml:"from" json:"from"`
	To          []string `config:"to" yaml:"to" json:"to"`
	// ReportTo has the addresses that may get usage reports besides To. With
	// only ReportTo, the channel sends no alerts.
	ReportTo []string `config:"report_to" yaml:"report_to" json:"reportTo"`
}

// NotificationSecrets holds the values read from a channel's environment
// variables. Never log or serialize it.
type NotificationSecrets struct {
	URL      string
	Token    string
	Username string
	Password string
}

func DefaultNotificationsConfig() NotificationsConfig {
	return NotificationsConfig{GroupWait: 30 * time.Second, RepeatInterval: 4 * time.Hour}
}

// ValidNotificationChannelName reports whether name may be a channel name.
func ValidNotificationChannelName(name string) bool {
	return channelNamePattern.MatchString(name)
}

// NormalizeAndValidate fills in channel defaults and checks everything that
// does not need the environment. knownRules holds the valid rule ids.
func (cfg *NotificationsConfig) NormalizeAndValidate(knownRules map[string]AlertRuleConfig) error {
	const prefix = "alerts.notifications"
	if cfg.GroupWait < 0 || cfg.RepeatInterval < 0 {
		return fmt.Errorf("%s.group_wait and repeat_interval must be >= 0", prefix)
	}
	if cfg.UIBaseURL != "" {
		base, err := url.Parse(cfg.UIBaseURL)
		if err != nil || !isHTTPURL(base) || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
			return fmt.Errorf("%s.ui_base_url must be an http(s) URL without credentials, query or fragment", prefix)
		}
	}
	seen := make(map[string]struct{}, len(cfg.Channels))
	for i := range cfg.Channels {
		channel := &cfg.Channels[i]
		if !ValidNotificationChannelName(channel.Name) {
			return fmt.Errorf("%s.channels[%d].name must be 1-64 letters, digits, '.', '_' or '-'", prefix, i)
		}
		if _, duplicate := seen[channel.Name]; duplicate {
			return fmt.Errorf("%s: duplicate channel name %q", prefix, channel.Name)
		}
		seen[channel.Name] = struct{}{}
		if err := channel.normalizeAndValidate(knownRules); err != nil {
			return fmt.Errorf("%s channel %q: %w", prefix, channel.Name, err)
		}
	}
	return nil
}

func (channel *NotificationChannelConfig) normalizeAndValidate(knownRules map[string]AlertRuleConfig) error {
	if channel.MinSeverity == "" {
		channel.MinSeverity = "warning"
	}
	if channel.MinSeverity != "warning" && channel.MinSeverity != "critical" {
		return fmt.Errorf("min_severity must be warning or critical")
	}
	for _, rule := range channel.Rules {
		if _, known := knownRules[rule]; !known {
			return fmt.Errorf("unknown rule id %q", rule)
		}
	}
	if channel.Timeout < 0 {
		return fmt.Errorf("timeout must be > 0")
	}
	// The value is not repeated in the error: a secret put here by mistake
	// must not reach the log.
	for field, name := range map[string]string{
		"url_env": channel.URLEnv, "token_env": channel.TokenEnv,
		"username_env": channel.UsernameEnv, "password_env": channel.PasswordEnv,
	} {
		if name != "" && !envNamePattern.MatchString(name) {
			return fmt.Errorf("%s must be the name of an environment variable, not the secret itself", field)
		}
	}
	switch channel.Type {
	case NotificationWebhook:
		if channel.Timeout == 0 {
			channel.Timeout = defaultWebhookTimeout
		}
		if channel.URLEnv == "" {
			return fmt.Errorf("url_env is required")
		}
		return nil
	case NotificationEmail:
		if channel.Timeout == 0 {
			channel.Timeout = defaultEmailTimeout
		}
		return channel.normalizeAndValidateEmail()
	default:
		return fmt.Errorf("type must be webhook or email")
	}
}

func (channel *NotificationChannelConfig) normalizeAndValidateEmail() error {
	host, port, err := net.SplitHostPort(channel.SMTPAddr)
	if err != nil || host == "" || port == "" {
		return fmt.Errorf("smtp_addr must be host:port")
	}
	if channel.TLS == "" {
		channel.TLS = SMTPStartTLS
	}
	switch channel.TLS {
	case SMTPStartTLS, SMTPTLS:
	case SMTPNone:
		if channel.UsernameEnv != "" || channel.PasswordEnv != "" {
			return fmt.Errorf("username_env and password_env are not allowed with tls: none")
		}
	default:
		return fmt.Errorf("tls must be starttls, tls or none")
	}
	if (channel.UsernameEnv == "") != (channel.PasswordEnv == "") {
		return fmt.Errorf("username_env and password_env must be set together")
	}
	if _, err = mail.ParseAddress(channel.From); err != nil {
		return fmt.Errorf("from is not a valid email address")
	}
	if len(channel.To)+len(channel.ReportTo) == 0 {
		return fmt.Errorf("to needs at least one address")
	}
	for field, addresses := range map[string][]string{"to": channel.To, "report_to": channel.ReportTo} {
		for i, address := range addresses {
			if _, err = mail.ParseAddress(address); err != nil {
				return fmt.Errorf("%s[%d] is not a valid email address", field, i)
			}
		}
	}
	return nil
}

// ShouldSendResolved reports whether resolved events go to this channel.
func (channel NotificationChannelConfig) ShouldSendResolved() bool {
	return channel.SendResolved == nil || *channel.SendResolved
}

// ResolveSecrets reads the channel's secrets with lookup (os.LookupEnv in
// production). Errors name the variable, never its value.
func (channel NotificationChannelConfig) ResolveSecrets(lookup func(string) (string, bool)) (NotificationSecrets, error) {
	var secrets NotificationSecrets
	for _, item := range []struct {
		name  string
		value *string
	}{
		{channel.URLEnv, &secrets.URL},
		{channel.TokenEnv, &secrets.Token},
		{channel.UsernameEnv, &secrets.Username},
		{channel.PasswordEnv, &secrets.Password},
	} {
		if item.name == "" {
			continue
		}
		value, _ := lookup(item.name)
		if strings.TrimSpace(value) == "" {
			return NotificationSecrets{}, fmt.Errorf("alerts.notifications channel %q: environment variable %s is not set", channel.Name, item.name)
		}
		*item.value = value
	}
	if channel.Type == NotificationWebhook {
		// Values read from a file often end with a newline.
		secrets.URL = strings.TrimSpace(secrets.URL)
		secrets.Token = strings.TrimSpace(secrets.Token)
		target, err := url.Parse(secrets.URL)
		if err != nil || !isHTTPURL(target) {
			return NotificationSecrets{}, fmt.Errorf("alerts.notifications channel %q: environment variable %s does not hold an http(s) URL", channel.Name, channel.URLEnv)
		}
		if strings.ContainsFunc(secrets.Token, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
			return NotificationSecrets{}, fmt.Errorf("alerts.notifications channel %q: environment variable %s holds characters that are not allowed in a token", channel.Name, channel.TokenEnv)
		}
	}
	return secrets, nil
}

func isHTTPURL(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}
