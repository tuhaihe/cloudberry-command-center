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
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// message is the content of one notification, and the webhook JSON body.
type message struct {
	Version   int            `json:"version"`
	ClusterID string         `json:"clusterId"`
	Events    []messageEvent `json:"events"`
}

type messageEvent struct {
	EventID string       `json:"eventId"`
	Type    string       `json:"type"`
	Repeat  bool         `json:"repeat,omitempty"`
	Alert   messageAlert `json:"alert"`
	URL     string       `json:"url,omitempty"`
}

type messageAlert struct {
	ID     string `json:"id"`
	RuleID string `json:"ruleId"`
	// RuleName is set for a rule created in the UI, whose id says little.
	RuleName   string     `json:"ruleName,omitempty"`
	Severity   string     `json:"severity"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail,omitempty"`
	Target     string     `json:"target"`
	QueryText  string     `json:"queryText,omitempty"`
	Value      float64    `json:"value"`
	Threshold  float64    `json:"threshold,omitempty"`
	Unit       string     `json:"unit,omitempty"`
	FiredAt    time.Time  `json:"firedAt"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	// CloseReason is set in closed events.
	CloseReason string `json:"closeReason,omitempty"`
}

// newMessage is the only place where alert data leaves for a notification. The
// SQL text is added only when the configuration asks for it.
func newMessage(clusterID string, cfg config.NotificationsConfig, events []outboxEvent) message {
	link := ""
	if cfg.UIBaseURL != "" {
		link = strings.TrimRight(cfg.UIBaseURL, "/") + "/alerts"
	}
	msg := message{Version: 1, ClusterID: clusterID, Events: make([]messageEvent, 0, len(events))}
	for _, event := range events {
		alert := event.Alert
		out := messageAlert{
			ID: alert.ID, RuleID: alert.RuleID, Severity: alert.Severity,
			Title: alert.Title, Detail: alert.Detail, Target: alert.Target,
			Value: alert.Value, Threshold: alert.Threshold, Unit: alert.Unit,
			FiredAt: alert.FiredAt, ResolvedAt: alert.ResolvedAt, CloseReason: alert.CloseReason,
		}
		if isCustomRule(alert.RuleID) {
			out.RuleName = alert.RuleName
		}
		if cfg.IncludeQueryText {
			out.QueryText = alert.QueryText
		}
		msg.Events = append(msg.Events, messageEvent{EventID: event.EventID, Type: event.Type, Repeat: event.Repeat, Alert: out, URL: link})
	}
	return msg
}

// DeliveryError describes a failed delivery. Its text is built from fixed
// phrases and status codes only, never from the target address, credentials or
// a server reply, so it can be logged, stored and shown.
type DeliveryError struct {
	text string
	// Permanent means that sending the same message again cannot succeed.
	Permanent bool
	// Delivered means that the message went out, but not to every recipient.
	// It is not sent again.
	Delivered bool
	// Uncertain means that the whole message was sent, but the answer of the
	// server is missing. Sending again can give the recipients a second copy.
	Uncertain bool
}

func (e *DeliveryError) Error() string { return e.text }

func deliveryOutcome(err error) (delivered, permanent bool) {
	if err == nil {
		return true, false
	}
	var failure *DeliveryError
	if errors.As(err, &failure) {
		return failure.Delivered, failure.Permanent
	}
	return false, false
}

// networkError turns err into a safe message. The original text is dropped on
// purpose: *url.Error and DNS errors contain the webhook address.
func networkError(stage string, err error) *DeliveryError {
	var (
		netErr      net.Error
		dnsErr      *net.DNSError
		certErr     *tls.CertificateVerificationError
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		invalidErr  x509.CertificateInvalidError
		recordErr   tls.RecordHeaderError
		alertErr    tls.AlertError
	)
	reason := "network error"
	switch {
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		reason = "timed out"
	case errors.As(err, &dnsErr):
		reason = "host name lookup failed"
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostErr), errors.As(err, &invalidErr):
		reason = "TLS certificate verification failed"
	case errors.As(err, &recordErr), errors.As(err, &alertErr):
		reason = "TLS handshake failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		reason = "connection refused"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		reason = "connection closed by the server"
	}
	return &DeliveryError{text: stage + ": " + reason}
}

// singleLine replaces control characters, so that names coming from the
// database cannot add header or body lines.
func singleLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, "\uFFFD"))
}
