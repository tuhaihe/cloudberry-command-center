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

package httpui

import (
	"context"
	"net/http"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
)

type ownerContextKey struct{}

// requestOwner returns the user whose data the request is limited to, or ""
// when it is not limited. Every handler of a route with Policy.Own must use it.
func requestOwner(r *http.Request) string {
	owner, _ := r.Context().Value(ownerContextKey{}).(string)
	return owner
}

// requestErrorText is the text a client gets for err. A database or archive
// error can name objects and hosts, so a user limited to own data gets none.
func requestErrorText(r *http.Request, err error) string {
	if requestOwner(r) != "" {
		return "the request failed; ask an administrator to check the server log"
	}
	return "error: " + err.Error()
}

// guard enforces the access policy of the route registered with pattern.
func (s *Server) guard(pattern string, next http.HandlerFunc) http.HandlerFunc {
	policy, ok := authn.LookupPolicy(pattern)
	return func(w http.ResponseWriter, r *http.Request) {
		if !ok {
			s.logger.Errorf("route %q has no access policy and is denied", pattern)
			writeJSONError(w, http.StatusForbidden, "access denied")
			return
		}
		if r.Method != policy.Method {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if policy.Public || !s.authEnabled() {
			next(w, r)
			return
		}
		identity, ok := authIdentityFromContext(r.Context())
		if !ok || identity.Username == "" {
			writeJSONError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		switch policy.Access(identity.Role) {
		case authn.AccessFull:
			next(w, r)
		case authn.AccessOwn:
			next(w, r.WithContext(context.WithValue(r.Context(), ownerContextKey{}, identity.Username)))
		default:
			writeJSONError(w, http.StatusForbidden, deniedText(policy.MinRole))
		}
	}
}

func deniedText(minimum authn.Role) string {
	switch minimum {
	case authn.RoleAdmin:
		return "admin role required"
	case authn.RoleOperator:
		return "operator or admin role required"
	default:
		return "your role can only see its own sessions and queries"
	}
}
