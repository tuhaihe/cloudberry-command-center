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
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
)

// ErrRecipient means that the configuration of the channel does not allow a
// recipient of a report.
var ErrRecipient = errors.New("a recipient is not allowed by the channel")

// ReportChannel is an email channel with the addresses that reports may go to.
type ReportChannel struct {
	Name       string   `json:"name"`
	Recipients []string `json:"recipients"`
}

// ReportMail is a report as an HTML summary with a CSV file.
type ReportMail struct {
	Recipients []string
	Subject    string
	// ID is the same for each attempt to send the same report.
	ID       string
	Text     string
	HTML     string
	FileName string
	CSV      []byte
}

// ReportChannels returns the email channels in the order of the configuration.
func (s *Service) ReportChannels() []ReportChannel {
	s.mu.Lock()
	defer s.mu.Unlock()
	channels := make([]ReportChannel, 0, len(s.channels))
	for _, c := range s.channels {
		sender, ok := c.sender.(*emailSender)
		if !ok {
			continue
		}
		channel := ReportChannel{Name: c.cfg.Name, Recipients: make([]string, 0, len(sender.reportTo))}
		for _, address := range sender.reportTo {
			channel.Recipients = append(channel.Recipients, address.Address)
		}
		channels = append(channels, channel)
	}
	return channels
}

// SendReport makes one attempt to send a report. Apart from ErrChannelNotFound
// and ErrRecipient, errors are *DeliveryError.
func (s *Service) SendReport(ctx context.Context, channelName string, report ReportMail) error {
	s.mu.Lock()
	c := s.channelLocked(channelName)
	s.mu.Unlock()
	if c == nil {
		return ErrChannelNotFound
	}
	sender, ok := c.sender.(*emailSender)
	if !ok {
		return ErrChannelNotFound
	}
	to, err := sender.reportRecipients(report.Recipients)
	if err != nil {
		return err
	}
	content, err := sender.renderReport(report, to, time.Now())
	if err != nil {
		return &DeliveryError{text: "email: could not encode the message", Permanent: true}
	}
	sendCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	err = sender.deliver(sendCtx, to, content)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordResultLocked(c, err)
	s.touched = true
	return err
}

func (e *emailSender) reportRecipients(wanted []string) ([]*mail.Address, error) {
	to := make([]*mail.Address, 0, len(wanted))
	for _, address := range wanted {
		found := false
		for _, allowed := range e.reportTo {
			if strings.EqualFold(allowed.Address, address) {
				to, found = append(to, allowed), true
				break
			}
		}
		if !found {
			return nil, ErrRecipient
		}
	}
	if len(to) == 0 {
		return nil, ErrRecipient
	}
	return to, nil
}

func (e *emailSender) renderReport(report ReportMail, to []*mail.Address, now time.Time) ([]byte, error) {
	recipients := make([]string, 0, len(to))
	for _, address := range to {
		recipients = append(recipients, address.String())
	}
	var out bytes.Buffer
	mixed := multipart.NewWriter(&out)
	for _, header := range [][2]string{
		{"From", e.from.String()},
		{"To", strings.Join(recipients, ",\r\n ")},
		{"Subject", encodeSubject(shortSubject(report.Subject))},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + report.ID + "@cloudberry-command-center>"},
		{"Auto-Submitted", "auto-generated"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "multipart/mixed; boundary=" + mixed.Boundary()},
	} {
		out.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	out.WriteString("\r\n")

	var body bytes.Buffer
	alternative := multipart.NewWriter(&body)
	for _, text := range [][2]string{{"text/plain", report.Text}, {"text/html", report.HTML}} {
		part, err := alternative.CreatePart(textproto.MIMEHeader{
			"Content-Type": {text[0] + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		writer := quotedprintable.NewWriter(part)
		if _, err = writer.Write([]byte(text[1])); err != nil {
			return nil, err
		}
		if err = writer.Close(); err != nil {
			return nil, err
		}
	}
	if err := alternative.Close(); err != nil {
		return nil, err
	}
	part, err := mixed.CreatePart(textproto.MIMEHeader{"Content-Type": {"multipart/alternative; boundary=" + alternative.Boundary()}})
	if err != nil {
		return nil, err
	}
	if _, err = part.Write(body.Bytes()); err != nil {
		return nil, err
	}
	if part, err = mixed.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/csv; charset=utf-8"},
		"Content-Transfer-Encoding": {"base64"},
		"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": report.FileName})},
	}); err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(report.CSV)
	for len(encoded) > 0 {
		line := encoded[:min(76, len(encoded))]
		encoded = encoded[len(line):]
		if _, err = fmt.Fprintf(part, "%s\r\n", line); err != nil {
			return nil, err
		}
	}
	if err = mixed.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
