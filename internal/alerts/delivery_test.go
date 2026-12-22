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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func sampleMessage() message {
	return newMessage("prod", config.NotificationsConfig{}, []outboxEvent{{
		EventID: "alert-000001-x:fired:1", Type: eventFired,
		Alert: Alert{ID: "alert-000001", RuleID: "segment_down", Severity: "critical", Title: "Segment 1 (p) is down", Target: "content=1", FiredAt: time.Unix(1700000000, 0)},
	}})
}

func TestWebhookRequest(t *testing.T) {
	var header http.Header
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header
		assert.Equal(t, http.MethodPost, r.Method)
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	require.NoError(t, newWebhookSender(config.NotificationSecrets{URL: server.URL, Token: "tok"}).send(context.Background(), sampleMessage()))
	assert.Equal(t, "Bearer tok", header.Get("Authorization"))
	assert.Equal(t, "application/json", header.Get("Content-Type"))
	assert.Equal(t, float64(1), body["version"])
	assert.Equal(t, "prod", body["clusterId"])
	event := body["events"].([]any)[0].(map[string]any)
	assert.Equal(t, "fired", event["type"])
	assert.NotContains(t, event, "repeat")
	assert.NotContains(t, event, "url")
	assert.Equal(t, "segment_down", event["alert"].(map[string]any)["ruleId"])
}

func TestWebhookStatusClassification(t *testing.T) {
	for status, want := range map[int]struct{ ok, permanent bool }{
		200: {ok: true}, 204: {ok: true},
		301: {}, 307: {}, 408: {}, 429: {}, 500: {}, 503: {},
		400: {permanent: true}, 401: {permanent: true}, 404: {permanent: true}, 413: {permanent: true},
	} {
		err := webhookStatusError(status)
		if want.ok {
			assert.NoError(t, err, status)
			continue
		}
		var failure *DeliveryError
		require.ErrorAs(t, err, &failure, status)
		assert.Equal(t, want.permanent, failure.Permanent, status)
	}
}

func TestWebhookDoesNotFollowRedirects(t *testing.T) {
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer target.Close()
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		server := httptest.NewServer(http.RedirectHandler(target.URL, status))
		err := newWebhookSender(config.NotificationSecrets{URL: server.URL, Token: "tok"}).send(context.Background(), sampleMessage())
		server.Close()
		require.Error(t, err)
		assert.NotContains(t, err.Error(), target.URL)
	}
	assert.False(t, followed)
}

func TestWebhookResponseBodyIsBounded(t *testing.T) {
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		defer close(stopped)
		chunk := bytes.Repeat([]byte("x"), 32<<10)
		for {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, newWebhookSender(config.NotificationSecrets{URL: server.URL}).send(ctx, sampleMessage()))
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("an endless response was not cut off")
	}
}

func TestWebhookVerifiesTLS(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Config.ErrorLog = zap.NewStdLog(zap.NewNop())
	server.StartTLS()
	defer server.Close()
	err := newWebhookSender(config.NotificationSecrets{URL: server.URL}).send(context.Background(), sampleMessage())
	assert.EqualError(t, err, "webhook: TLS certificate verification failed")
}

func TestNetworkErrorsHideTheAddress(t *testing.T) {
	const secretURL = "https://hooks.example.com/services/T0/SECRET"
	for want, cause := range map[string]error{
		"webhook: host name lookup failed": &net.DNSError{Err: "no such host", Name: "hooks.example.com"},
		"webhook: timed out":               context.DeadlineExceeded,
		"webhook: network error":           errors.New("something about SECRET"),
	} {
		assert.EqualError(t, networkError("webhook", &url.Error{Op: "Post", URL: secretURL, Err: cause}), want)
	}
}

func TestSecretsStayOutOfLogsStatusAndState(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	refusedAddr := closed.Addr().String()
	require.NoError(t, closed.Close())
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad token "+r.Header.Get("Authorization"), http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	smtpServer := startFakeSMTP(t, fakeSMTPOptions{starttls: true, auth: "PLAIN", authReply: "535 no such user SECRET-user"})

	withToken := webhookChannel("rejected")
	withToken.TokenEnv = "TOKEN"
	mailChannel := emailChannel(smtpServer.addr, config.SMTPStartTLS)
	mailChannel.UsernameEnv, mailChannel.PasswordEnv = "USER", "PASS"
	cfg := notifyConfig(t, webhookChannel("refused"), withToken, mailChannel)

	core, logs := observer.New(zapcore.DebugLevel)
	service := NewService(cfg, zap.New(core).Sugar())
	require.NoError(t, service.ConfigureNotifications("prod", env(map[string]string{
		"URL_refused":  "http://SECRET-userinfo:SECRET-pw@" + refusedAddr + "/SECRET-path?key=SECRET-key",
		"URL_rejected": unauthorized.URL + "/SECRET-path", "TOKEN": "SECRET-token",
		"USER": "SECRET-user", "PASS": "SECRET-pass",
	})))
	service.channels[2].sender.(*emailSender).rootCAs = smtpServer.pool

	require.NoError(t, service.Evaluate(snapshotOf(time.Now(), clusterState{segmentsDown: []int32{1}})))
	var exposed []string
	for _, c := range service.channels {
		service.deliverDue(context.Background(), c)
		testErr := service.TestNotification(context.Background(), c.cfg.Name)
		require.Error(t, testErr)
		exposed = append(exposed, testErr.Error())
	}
	view := service.Snapshot()
	assert.Equal(t, "webhook: connection refused", view.Notifications[0].LastError)
	assert.Equal(t, "webhook: HTTP 401", view.Notifications[1].LastError)
	assert.Equal(t, "smtp AUTH: server replied 535", view.Notifications[2].LastError)

	viewJSON, err := json.Marshal(view)
	require.NoError(t, err)
	service.mu.Lock()
	require.NoError(t, service.saveLocked())
	service.mu.Unlock()
	state, err := os.ReadFile(cfg.StateFile)
	require.NoError(t, err)
	exposed = append(exposed, string(viewJSON), string(state))
	require.NotZero(t, logs.Len())
	for _, entry := range logs.All() {
		exposed = append(exposed, entry.Message)
	}
	for _, text := range exposed {
		assert.NotContains(t, text, "SECRET")
		assert.NotContains(t, text, refusedAddr)
		assert.NotContains(t, text, base64.StdEncoding.EncodeToString([]byte("SECRET-pass")))
	}
}

func TestTestNotification(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	require.ErrorIs(t, h.TestNotification(context.Background(), "missing"), ErrChannelNotFound)
	require.NoError(t, h.TestNotification(context.Background(), "a"))
	assert.Equal(t, [][]string{{"test test"}}, h.fakes["a"].take())
	assert.NotNil(t, h.Snapshot().Notifications[0].LastSuccessAt)

	// A successful test ends the backoff of waiting events.
	h.fakes["a"].setError(&DeliveryError{text: "down"})
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	require.Equal(t, 10*time.Second, h.deliver())
	h.fakes["a"].setError(nil)
	require.NoError(t, h.TestNotification(context.Background(), "a"))
	h.fakes["a"].take()
	h.deliver()
	assert.Equal(t, [][]string{{"fired segment_down"}}, h.fakes["a"].take())
}

type fakeSMTPOptions struct {
	hang        bool // accept the connection and stay silent
	implicitTLS bool
	starttls    bool
	auth        string            // offered mechanisms
	authReply   string            // default 235
	rcptReply   map[string]string // by address, default 250
}

type fakeSMTP struct {
	options   fakeSMTPOptions
	addr      string
	pool      *x509.CertPool
	tls       *tls.Config
	connected chan struct{}

	mu       sync.Mutex
	commands []string
	mails    []string
}

func startFakeSMTP(t *testing.T, options fakeSMTPOptions) *fakeSMTP {
	t.Helper()
	// Borrow the test certificate for 127.0.0.1 from httptest.
	certSource := httptest.NewTLSServer(http.NotFoundHandler())
	pool := x509.NewCertPool()
	pool.AddCert(certSource.Certificate())
	tlsConfig := &tls.Config{Certificates: certSource.TLS.Certificates}
	certSource.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &fakeSMTP{options: options, addr: listener.Addr().String(), pool: pool, tls: tlsConfig, connected: make(chan struct{}, 10)}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			server.connected <- struct{}{}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				server.serve(conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		wg.Wait()
	})
	return server
}

func (s *fakeSMTP) serve(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if s.options.hang {
		_, _ = io.Copy(io.Discard, conn) // until the client gives up
		return
	}
	encrypted := s.options.implicitTLS
	if encrypted {
		conn = tls.Server(conn, s.tls)
	}
	reader := bufio.NewReader(conn)
	reply := func(text string) { _, _ = io.WriteString(conn, text+"\r\n") }
	reply("220 fake ESMTP")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()
		verb, _, _ := strings.Cut(strings.ToUpper(line), " ")
		switch verb {
		case "EHLO":
			reply("250-fake")
			if s.options.starttls && !encrypted {
				reply("250-STARTTLS")
			}
			if s.options.auth != "" {
				reply("250-AUTH " + s.options.auth)
			}
			reply("250 8BITMIME")
		case "STARTTLS":
			reply("220 go")
			conn = tls.Server(conn, s.tls)
			reader = bufio.NewReader(conn)
			encrypted = true
		case "AUTH":
			if strings.HasPrefix(line, "AUTH LOGIN") {
				for _, prompt := range []string{"Username:", "Password:"} {
					reply("334 " + base64.StdEncoding.EncodeToString([]byte(prompt)))
					answer, _ := reader.ReadString('\n')
					s.mu.Lock()
					s.commands = append(s.commands, strings.TrimSpace(answer))
					s.mu.Unlock()
				}
			}
			if s.options.authReply != "" {
				reply(s.options.authReply)
			} else {
				reply("235 ok")
			}
		case "RCPT":
			address := strings.TrimSuffix(line[strings.Index(line, "<")+1:], ">")
			if custom := s.options.rcptReply[address]; custom != "" {
				reply(custom)
			} else {
				reply("250 ok")
			}
		case "DATA":
			reply("354 go")
			var data strings.Builder
			for {
				part, dataErr := reader.ReadString('\n')
				if dataErr != nil {
					return
				}
				if part == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(part, "."))
			}
			s.mu.Lock()
			s.mails = append(s.mails, data.String())
			s.mu.Unlock()
			reply("250 queued")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}

func (s *fakeSMTP) transcript() (string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.commands, "\n"), append([]string(nil), s.mails...)
}

func emailChannel(addr, tlsMode string) config.NotificationChannelConfig {
	return config.NotificationChannelConfig{
		Name: "mail", Type: config.NotificationEmail, MinSeverity: "warning", Timeout: 10 * time.Second,
		SMTPAddr: addr, TLS: tlsMode, From: "Command Center <cc@example.com>", To: []string{"dba@example.com"},
	}
}

func sendMail(t *testing.T, server *fakeSMTP, channel config.NotificationChannelConfig, secrets config.NotificationSecrets, msg message) error {
	t.Helper()
	target, err := newEmailSender(channel, secrets)
	require.NoError(t, err)
	target.rootCAs = server.pool
	ctx, cancel := context.WithTimeout(context.Background(), channel.Timeout)
	defer cancel()
	return target.send(ctx, msg)
}

func TestEmailTransportSecurity(t *testing.T) {
	secrets := config.NotificationSecrets{Username: "user", Password: "pass"}
	plain := base64.StdEncoding.EncodeToString([]byte("\x00user\x00pass"))

	server := startFakeSMTP(t, fakeSMTPOptions{starttls: true, auth: "PLAIN LOGIN"})
	require.NoError(t, sendMail(t, server, emailChannel(server.addr, config.SMTPStartTLS), secrets, sampleMessage()))
	commands, mails := server.transcript()
	assert.Less(t, strings.Index(commands, "STARTTLS"), strings.Index(commands, "AUTH PLAIN "+plain))
	assert.Contains(t, commands, "MAIL FROM:<cc@example.com>")
	assert.Len(t, mails, 1)

	server = startFakeSMTP(t, fakeSMTPOptions{implicitTLS: true, auth: "LOGIN"})
	require.NoError(t, sendMail(t, server, emailChannel(server.addr, config.SMTPTLS), secrets, sampleMessage()))
	commands, mails = server.transcript()
	assert.Contains(t, commands, base64.StdEncoding.EncodeToString([]byte("pass")))
	assert.Len(t, mails, 1)

	// STARTTLS stripped: fail before any credential or content is sent.
	server = startFakeSMTP(t, fakeSMTPOptions{auth: "PLAIN"})
	err := sendMail(t, server, emailChannel(server.addr, config.SMTPStartTLS), secrets, sampleMessage())
	assert.EqualError(t, err, "smtp STARTTLS: not offered by the server")
	commands, mails = server.transcript()
	assert.NotContains(t, commands, "AUTH")
	assert.NotContains(t, commands, "MAIL")
	assert.Empty(t, mails)

	// An untrusted certificate is refused.
	server = startFakeSMTP(t, fakeSMTPOptions{starttls: true})
	server.pool = x509.NewCertPool()
	err = sendMail(t, server, emailChannel(server.addr, config.SMTPStartTLS), config.NotificationSecrets{}, sampleMessage())
	assert.EqualError(t, err, "smtp STARTTLS: TLS certificate verification failed")

	server = startFakeSMTP(t, fakeSMTPOptions{})
	require.NoError(t, sendMail(t, server, emailChannel(server.addr, config.SMTPNone), config.NotificationSecrets{}, sampleMessage()))
}

func TestEmailReplyClassification(t *testing.T) {
	channel := func(addr string) config.NotificationChannelConfig {
		c := emailChannel(addr, config.SMTPNone)
		c.To = []string{"a@example.com", "b@example.com"}
		return c
	}
	for _, test := range []struct {
		name                 string
		replies              map[string]string
		delivered, permanent bool
	}{
		{"all rejected", map[string]string{"a@example.com": "550 no", "b@example.com": "550 no"}, false, true},
		{"one temporary", map[string]string{"a@example.com": "450 later", "b@example.com": "550 no"}, false, false},
		{"one accepted", map[string]string{"a@example.com": "550 no"}, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := startFakeSMTP(t, fakeSMTPOptions{rcptReply: test.replies})
			err := sendMail(t, server, channel(server.addr), config.NotificationSecrets{}, sampleMessage())
			require.Error(t, err)
			delivered, permanent := deliveryOutcome(err)
			assert.Equal(t, test.delivered, delivered)
			assert.Equal(t, test.permanent, permanent)
			_, mails := server.transcript()
			assert.Equal(t, test.delivered, len(mails) == 1)
		})
	}
}

func TestEmailTimeout(t *testing.T) {
	server := startFakeSMTP(t, fakeSMTPOptions{hang: true})
	channel := emailChannel(server.addr, config.SMTPNone)
	channel.Timeout = 50 * time.Millisecond
	err := sendMail(t, server, channel, config.NotificationSecrets{}, sampleMessage())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

func TestEmailHeadersAndBody(t *testing.T) {
	target, err := newEmailSender(emailChannel("smtp.example.com:25", config.SMTPNone), config.NotificationSecrets{})
	require.NoError(t, err)
	msg := sampleMessage()
	msg.Events[0].Alert.Title = "数据库 x\r\nBcc: evil@example.com\r\n\r\nbody " + strings.Repeat("𠀀", 300)
	msg.Events[0].Alert.Target = "database=a\nEvent: forged"
	content, err := target.render(msg, time.Unix(1700000000, 0))
	require.NoError(t, err)
	for _, line := range strings.Split(string(content), "\r\n") {
		assert.LessOrEqual(t, len(line), 200)
		assert.NotContains(t, line, "\n")
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(content))
	require.NoError(t, err)
	assert.Empty(t, parsed.Header.Get("Bcc"))
	assert.Equal(t, `"Command Center" <cc@example.com>`, parsed.Header.Get("From"))
	subject, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(subject, "[prod] FIRED critical: 数据库 x  Bcc: evil@example.com"), subject)
	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	require.NoError(t, err)
	assert.Contains(t, string(body), "Target: database=a Event: forged\r\n")
	assert.NotContains(t, string(body), "\nEvent: forged")

	again, err := target.render(msg, time.Unix(1700000600, 0))
	require.NoError(t, err)
	repeated, err := mail.ReadMessage(bytes.NewReader(again))
	require.NoError(t, err)
	assert.Equal(t, parsed.Header.Get("Message-ID"), repeated.Header.Get("Message-ID"))
}
