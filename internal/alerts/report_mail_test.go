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

package alerts

import (
	"bufio"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func reportService(t *testing.T, channels ...config.NotificationChannelConfig) *Service {
	t.Helper()
	cfg := config.DefaultAlertsConfig()
	cfg.Notifications.Channels = channels
	require.NoError(t, cfg.Validate())
	service := NewService(cfg, zap.NewNop().Sugar())
	require.NoError(t, service.ConfigureNotifications("prod", func(string) (string, bool) { return "http://127.0.0.1:1", true }))
	return service
}

func sampleReport(recipients ...string) ReportMail {
	return ReportMail{
		Recipients: recipients, Subject: "Usage\r\nBcc: stranger@example.org", ID: "abc",
		Text: "plain", HTML: "<p>größer</p>", FileName: "usage.csv", CSV: []byte(strings.Repeat("a,b\n", 100)),
	}
}

func TestSendReport(t *testing.T) {
	server := startFakeSMTP(t, fakeSMTPOptions{})
	channel := emailChannel(server.addr, config.SMTPNone)
	channel.ReportTo = []string{"Finance <finance@example.com>"}
	service := reportService(t, channel, config.NotificationChannelConfig{Name: "hook", Type: config.NotificationWebhook, URLEnv: "HOOK"})
	assert.Equal(t, []ReportChannel{{Name: "mail", Recipients: []string{"dba@example.com", "finance@example.com"}}}, service.ReportChannels())

	ctx := context.Background()
	assert.ErrorIs(t, service.SendReport(ctx, "hook", sampleReport("dba@example.com")), ErrChannelNotFound)
	assert.ErrorIs(t, service.SendReport(ctx, "mail", sampleReport()), ErrRecipient)
	assert.ErrorIs(t, service.SendReport(ctx, "mail", sampleReport("dba@example.com", "stranger@example.org")), ErrRecipient)
	commands, _ := server.transcript()
	assert.Empty(t, commands)

	require.NoError(t, service.SendReport(ctx, "mail", sampleReport("Finance@example.com")))
	commands, mails := server.transcript()
	assert.Contains(t, commands, "RCPT TO:<finance@example.com>")
	assert.NotContains(t, commands, "dba@example.com")
	require.Len(t, mails, 1)
	message, err := mail.ReadMessage(strings.NewReader(mails[0]))
	require.NoError(t, err)
	assert.Empty(t, message.Header.Get("Bcc"))
	assert.Equal(t, "<abc@cloudberry-command-center>", message.Header.Get("Message-ID"))

	var parts []string
	var walk func(header, body string)
	walk = func(header, body string) {
		kind, params, parseErr := mime.ParseMediaType(header)
		require.NoError(t, parseErr)
		if !strings.HasPrefix(kind, "multipart/") {
			parts = append(parts, kind+": "+body)
			return
		}
		reader := multipart.NewReader(strings.NewReader(body), params["boundary"])
		for {
			part, partErr := reader.NextPart()
			if partErr == io.EOF {
				return
			}
			require.NoError(t, partErr)
			data, readErr := io.ReadAll(part)
			require.NoError(t, readErr)
			walk(part.Header.Get("Content-Type"), string(data))
		}
	}
	body, err := io.ReadAll(message.Body)
	require.NoError(t, err)
	walk(message.Header.Get("Content-Type"), string(body))
	require.Len(t, parts, 3)
	assert.Equal(t, "text/plain: plain", parts[0])
	assert.Equal(t, "text/html: <p>größer</p>", parts[1])
	assert.True(t, strings.HasPrefix(parts[2], "text/csv: YSxiCmEsYgph"), parts[2])
}

func TestChannelOnlyForReportsGetsNoAlerts(t *testing.T) {
	channel := emailChannel("127.0.0.1:1", config.SMTPNone)
	channel.To, channel.ReportTo = nil, []string{"finance@example.com"}
	service := reportService(t, channel)
	assert.Equal(t, []string{"finance@example.com"}, service.ReportChannels()[0].Recipients)
	assert.False(t, service.channels[0].matches(&Alert{Severity: "critical"}))
	assert.False(t, service.HasAlertChannels())
	assert.False(t, service.channelStatusesLocked()[0].TakesAlerts)

	// The channel had alert recipients before the last restart.
	service.active["x"] = &Alert{ID: "alert-1"}
	service.notify.Outbox = map[string][]outboxEvent{"mail": {{EventID: "1"}}}
	service.notify.Notified = map[string]map[string]channelRecord{"alert-1": {"mail": {}}}
	service.pruneNotifyStateLocked()
	assert.Empty(t, service.notify.Outbox)
	assert.Empty(t, service.notify.Notified)
}

// A server that takes the whole mail and then goes away may have queued it.
func TestLostAnswerIsUncertain(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		_, _ = io.WriteString(conn, "220 fake\r\n")
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil || line == ".\r\n" {
				return
			}
			if line == "DATA\r\n" {
				_, _ = io.WriteString(conn, "354 go\r\n")
			} else if verb, _, _ := strings.Cut(line, " "); verb == "EHLO" || verb == "MAIL" || verb == "RCPT" {
				_, _ = io.WriteString(conn, "250 ok\r\n")
			}
		}
	}()
	service := reportService(t, emailChannel(listener.Addr().String(), config.SMTPNone))
	err = service.SendReport(context.Background(), "mail", sampleReport("dba@example.com"))
	var failure *DeliveryError
	require.ErrorAs(t, err, &failure)
	assert.True(t, failure.Uncertain)
}

// The mail has reached one recipient, although the server hangs afterwards.
func TestPartialDeliveryIsKeptAfterTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		_, _ = io.WriteString(conn, "220 fake\r\n")
		for {
			line, readErr := reader.ReadString('\n')
			verb, _, _ := strings.Cut(strings.TrimSpace(line), " ")
			switch {
			case readErr != nil:
				return
			case strings.Contains(line, "RCPT TO:<finance@"):
				_, _ = io.WriteString(conn, "550 no\r\n")
			case verb == "DATA":
				_, _ = io.WriteString(conn, "354 go\r\n")
			case verb == "EHLO", verb == "MAIL", verb == "RCPT", verb == ".":
				_, _ = io.WriteString(conn, "250 ok\r\n")
			}
		}
	}()
	channel := emailChannel(listener.Addr().String(), config.SMTPNone)
	channel.ReportTo, channel.Timeout = []string{"finance@example.com"}, 300*time.Millisecond
	service := reportService(t, channel)
	err = service.SendReport(context.Background(), "mail", sampleReport("dba@example.com", "finance@example.com"))
	var failure *DeliveryError
	require.ErrorAs(t, err, &failure)
	assert.True(t, failure.Delivered, failure.Error())
}
