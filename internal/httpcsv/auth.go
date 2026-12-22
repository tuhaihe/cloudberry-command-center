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

package httpcsv

import (
	"context"
	"net/http"
	"strings"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
)

// WithSessionAuth protects CSV routes with the same signed session token that
// the Web UI issues, backed by the same server-side session store. Clients can
// present it as the configured session cookie or as "Authorization: Bearer <token>".
func WithSessionAuth(next http.Handler, manager *authn.Manager, cookieName string) http.Handler {
	if cookieName == "" {
		cookieName = "cc_session"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ""
		if cookie, err := r.Cookie(cookieName); err == nil {
			token = cookie.Value
		}
		if token == "" {
			header := r.Header.Get("Authorization")
			const prefix = "Bearer "
			if len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix) {
				token = strings.TrimSpace(header[len(prefix):])
			}
		}
		if token == "" || manager == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="cloudberry-command-center"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		// CSV routes are read-only GETs, so the cached role is enough; a
		// logged-out or revoked session is still rejected at once.
		identity, err := manager.Authenticate(r.Context(), token, false)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="cloudberry-command-center", error="invalid_token"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityContextKey{}, identity)))
	})
}

type identityContextKey struct{}

// guard enforces the access policy of the route registered with pattern. Without
// WithSessionAuth there is no identity: authentication is off then, and every
// route that has a policy is open.
func (h *Handler) guard(pattern string, next http.HandlerFunc) http.HandlerFunc {
	policy, ok := authn.LookupPolicy(pattern)
	return func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			h.logger.Errorf("route %q has no access policy and is denied", pattern)
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		if r.Method != policy.Method {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// The CSV handlers cannot limit a request to one user, so only full
		// access counts.
		if identity, ok := r.Context().Value(identityContextKey{}).(*authn.Identity); ok &&
			policy.Access(identity.Role) != authn.AccessFull {
			http.Error(w, "your role cannot use the CSV service", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
