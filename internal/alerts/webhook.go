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
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// maxWebhookResponse bounds how much of a response body is read. The content
// is not used; reading it lets the connection be reused.
const maxWebhookResponse = 64 << 10

type webhookSender struct {
	url    string
	token  string
	client *http.Client
}

func newWebhookSender(secrets config.NotificationSecrets) *webhookSender {
	return &webhookSender{
		url:   secrets.URL,
		token: secrets.Token,
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:                  http.ProxyFromEnvironment,
				TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
				ForceAttemptHTTP2:      true,
				MaxIdleConns:           2,
				IdleConnTimeout:        30 * time.Second,
				MaxResponseHeaderBytes: maxWebhookResponse,
			},
			// Following a redirect would hand the token and the alert to
			// another address.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (w *webhookSender) plaintext() bool {
	return !strings.HasPrefix(strings.ToLower(w.url), "https:")
}

func (w *webhookSender) send(ctx context.Context, msg message) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return &DeliveryError{text: "webhook: could not encode the message", Permanent: true}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(body))
	if err != nil {
		return &DeliveryError{text: "webhook: invalid URL", Permanent: true}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "cloudberry-command-center")
	if w.token != "" {
		request.Header.Set("Authorization", "Bearer "+w.token)
	}
	response, err := w.client.Do(request)
	if err != nil {
		return networkError("webhook", err)
	}
	defer func() { _ = response.Body.Close() }()
	// The status decides the outcome; a broken body does not matter.
	_, _ = io.CopyN(io.Discard, response.Body, maxWebhookResponse)
	return webhookStatusError(response.StatusCode)
}

// webhookStatusError classifies a response. 4xx means the receiver refused the
// message, except for 408 and 429 which ask to try again later.
func webhookStatusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status >= 300 && status < 400:
		return &DeliveryError{text: fmt.Sprintf("webhook: HTTP %d (redirects are not followed)", status)}
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests:
		return &DeliveryError{text: fmt.Sprintf("webhook: HTTP %d", status)}
	default:
		return &DeliveryError{text: fmt.Sprintf("webhook: HTTP %d", status), Permanent: status >= 400 && status < 500}
	}
}
