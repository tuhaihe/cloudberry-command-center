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
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// maxSubjectRunes keeps the encoded Subject below the 998 byte line limit.
const maxSubjectRunes = 120

type emailSender struct {
	addr     string
	host     string
	tlsMode  string
	username string
	password string
	from     *mail.Address
	to       []*mail.Address
	// reportTo has every address that a report may go to.
	reportTo []*mail.Address
	// rootCAs is nil (system roots) outside tests.
	rootCAs *x509.CertPool
}

func newEmailSender(cfg config.NotificationChannelConfig, secrets config.NotificationSecrets) (*emailSender, error) {
	host, _, err := net.SplitHostPort(cfg.SMTPAddr)
	if err != nil {
		return nil, errors.New("smtp_addr must be host:port")
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, errors.New("from is not a valid email address")
	}
	parse := func(field string, addresses []string) ([]*mail.Address, error) {
		parsed := make([]*mail.Address, 0, len(addresses))
		for i, raw := range addresses {
			address, parseErr := mail.ParseAddress(raw)
			if parseErr != nil {
				return nil, fmt.Errorf("%s[%d] is not a valid email address", field, i)
			}
			parsed = append(parsed, address)
		}
		return parsed, nil
	}
	to, err := parse("to", cfg.To)
	if err != nil {
		return nil, err
	}
	reportTo, err := parse("report_to", cfg.ReportTo)
	if err != nil {
		return nil, err
	}
	reportTo = append(slices.Clone(to), reportTo...)
	if len(to) == 0 {
		// A channel without alerts. Test messages still need a recipient.
		to = reportTo
	}
	return &emailSender{
		addr: cfg.SMTPAddr, host: host, tlsMode: cfg.TLS,
		username: secrets.Username, password: secrets.Password, from: from, to: to, reportTo: reportTo,
	}, nil
}

func (e *emailSender) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: e.host, MinVersion: tls.VersionTLS12, RootCAs: e.rootCAs}
}

func (e *emailSender) send(ctx context.Context, msg message) error {
	content, err := e.render(msg, time.Now())
	if err != nil {
		return &DeliveryError{text: "email: could not encode the message", Permanent: true}
	}
	return e.deliver(ctx, e.to, content)
}

func (e *emailSender) deliver(ctx context.Context, to []*mail.Address, content []byte) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", e.addr)
	if err != nil {
		return networkError("smtp connect", err)
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	// Closing the connection unblocks the SMTP dialogue on shutdown.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	err = e.dialogue(conn, to, content)
	if err != nil && ctx.Err() != nil {
		var failure *DeliveryError
		known := errors.As(err, &failure)
		if known && failure.Delivered {
			return err // the time ran out after the server took the message
		}
		stopped := networkError("smtp", ctx.Err())
		stopped.Uncertain = known && failure.Uncertain
		return stopped
	}
	return err
}

func (e *emailSender) dialogue(conn net.Conn, to []*mail.Address, content []byte) error {
	if e.tlsMode == config.SMTPTLS {
		tlsConn := tls.Client(conn, e.tlsConfig())
		if err := tlsConn.Handshake(); err != nil {
			return networkError("smtp TLS", err)
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, e.host)
	if err != nil {
		return smtpError("smtp greeting", err, false)
	}
	name, err := os.Hostname()
	if err != nil || name == "" || strings.ContainsAny(name, " \r\n") {
		name = "localhost"
	}
	if err = client.Hello(name); err != nil {
		return smtpError("smtp EHLO", err, false)
	}
	if e.tlsMode == config.SMTPStartTLS {
		// Never continue in plaintext: a missing STARTTLS may be an attack.
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return &DeliveryError{text: "smtp STARTTLS: not offered by the server"}
		}
		if err = client.StartTLS(e.tlsConfig()); err != nil {
			return smtpError("smtp STARTTLS", err, false)
		}
	}
	if e.username != "" {
		if _, encrypted := client.TLSConnectionState(); !encrypted {
			return &DeliveryError{text: "smtp AUTH: refused on an unencrypted connection"}
		}
		if err = client.Auth(e.auth(client)); err != nil {
			return smtpError("smtp AUTH", err, false)
		}
	}
	if err = client.Mail(e.from.Address); err != nil {
		return smtpError("smtp MAIL FROM", err, true)
	}
	accepted := 0
	var refused *DeliveryError
	for _, recipient := range to {
		err = client.Rcpt(recipient.Address)
		if err == nil {
			accepted++
			continue
		}
		var reply *textproto.Error
		if !errors.As(err, &reply) {
			return smtpError("smtp RCPT TO", err, true)
		}
		// Keep a temporary refusal: it makes the attempt worth repeating.
		if failure := smtpError("smtp RCPT TO", err, true); refused == nil || !failure.Permanent {
			refused = failure
		}
	}
	// One bad address must not silence the others.
	if accepted == 0 {
		return refused
	}
	writer, err := client.Data()
	if err != nil {
		return smtpError("smtp DATA", err, true)
	}
	if _, err = writer.Write(content); err != nil {
		return smtpError("smtp DATA", err, true)
	}
	if err = writer.Close(); err != nil {
		failure := smtpError("smtp DATA", err, true)
		var reply *textproto.Error
		failure.Uncertain = !errors.As(err, &reply)
		return failure
	}
	// The server has accepted the message; a failing QUIT changes nothing.
	_ = client.Quit()
	if refused != nil {
		return &DeliveryError{
			text:      fmt.Sprintf("%v for %d of %d recipients", refused, len(to)-accepted, len(to)),
			Delivered: true,
		}
	}
	return nil
}

// smtpError keeps the reply code but not the reply text, which may repeat the
// user name. With replyDecides a 5xx reply is permanent.
func smtpError(stage string, err error, replyDecides bool) *DeliveryError {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return &DeliveryError{text: fmt.Sprintf("%s: server replied %d", stage, reply.Code), Permanent: replyDecides && reply.Code >= 500}
	}
	return networkError(stage, err)
}

func (e *emailSender) auth(client *smtp.Client) smtp.Auth {
	_, offered := client.Extension("AUTH")
	mechanisms := strings.Fields(strings.ToUpper(offered))
	hasPlain, hasLogin := false, false
	for _, mechanism := range mechanisms {
		hasPlain = hasPlain || mechanism == "PLAIN"
		hasLogin = hasLogin || mechanism == "LOGIN"
	}
	if hasLogin && !hasPlain {
		return &loginAuth{username: e.username, password: e.password}
	}
	return smtp.PlainAuth("", e.username, e.password, e.host)
}

// loginAuth implements AUTH LOGIN, the only password mechanism some servers
// offer. The caller has checked that the connection is encrypted.
type loginAuth struct {
	username, password string
	step               int
}

func (a *loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.username), nil
	case 2:
		return []byte(a.password), nil
	default:
		return nil, errors.New("unexpected AUTH LOGIN challenge")
	}
}

func (e *emailSender) render(msg message, now time.Time) ([]byte, error) {
	recipients := make([]string, 0, len(e.to))
	for _, address := range e.to {
		recipients = append(recipients, address.String())
	}
	identity := sha256.New()
	for _, event := range msg.Events {
		_, _ = fmt.Fprintln(identity, event.EventID)
	}

	var out bytes.Buffer
	for _, header := range [][2]string{
		{"From", e.from.String()},
		{"To", strings.Join(recipients, ",\r\n ")},
		{"Subject", encodeSubject(emailSubject(msg))},
		{"Date", now.Format(time.RFC1123Z)},
		// The same events give the same id, so mail systems can spot a retry.
		{"Message-ID", fmt.Sprintf("<%x@cloudberry-command-center>", identity.Sum(nil)[:16])},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
	} {
		out.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	out.WriteString("\r\n")
	body := quotedprintable.NewWriter(&out)
	if _, err := body.Write([]byte(emailBody(msg))); err != nil {
		return nil, err
	}
	if err := body.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// encodeSubject encodes non-ASCII text (RFC 2047), one encoded word per line.
func encodeSubject(subject string) string {
	return strings.ReplaceAll(mime.BEncoding.Encode("utf-8", subject), "?= =?", "?=\r\n =?")
}

func eventLabel(event messageEvent) string {
	label := strings.ToUpper(event.Type)
	if event.Repeat {
		label = "REMINDER"
	}
	return label
}

func emailSubject(msg message) string {
	subject := ""
	if len(msg.Events) == 1 {
		event := msg.Events[0]
		subject = fmt.Sprintf("[%s] %s %s: %s", msg.ClusterID, eventLabel(event), event.Alert.Severity, event.Alert.Title)
	} else {
		critical := 0
		for _, event := range msg.Events {
			if event.Alert.Severity == "critical" && !endsAlert(event.Type) {
				critical++
			}
		}
		subject = fmt.Sprintf("[%s] %d alert events, %d critical", msg.ClusterID, len(msg.Events), critical)
	}
	return shortSubject(subject)
}

func shortSubject(subject string) string {
	runes := []rune(singleLine(subject))
	if len(runes) > maxSubjectRunes {
		return string(runes[:maxSubjectRunes-1]) + "…"
	}
	return string(runes)
}

func emailBody(msg message) string {
	var body strings.Builder
	line := func(name, value string) {
		if value != "" {
			body.WriteString(name + ": " + singleLine(value) + "\n")
		}
	}
	line("Cluster", msg.ClusterID)
	for _, event := range msg.Events {
		alert := event.Alert
		body.WriteString("\n")
		line(eventLabel(event)+" "+alert.Severity, alert.Title)
		if alert.RuleName != "" {
			line("Rule", fmt.Sprintf("%s (%s)", alert.RuleName, alert.RuleID))
		} else {
			line("Rule", alert.RuleID)
		}
		line("Target", alert.Target)
		line("Detail", alert.Detail)
		line("Query", alert.QueryText)
		if alert.Threshold > 0 {
			line("Value", fmt.Sprintf("%.4g (threshold %.4g) %s", alert.Value, alert.Threshold, alert.Unit))
		}
		line("Fired at", alert.FiredAt.Format(time.RFC3339))
		if alert.CloseReason != "" {
			line("Closed at", fmt.Sprintf("%s (%s; the condition may still hold)", alert.ResolvedAt.Format(time.RFC3339), alert.CloseReason))
		} else if alert.ResolvedAt != nil {
			line("Resolved at", alert.ResolvedAt.Format(time.RFC3339))
		}
		line("Event", event.EventID)
		line("Open", event.URL)
	}
	return body.String()
}
