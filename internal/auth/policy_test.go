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

package auth

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestPolicyAccess(t *testing.T) {
	own := Policy{Method: http.MethodPost, MinRole: RoleOperator, Own: []Role{RoleSelf}}
	assert.Equal(t, AccessOwn, own.Access(RoleSelf))
	assert.Equal(t, AccessDenied, own.Access(RoleBasic))
	assert.Equal(t, AccessFull, own.Access(RoleOperator))
	assert.Equal(t, AccessFull, own.Access(RoleAdmin))

	// Neither an empty policy nor an unknown role gives rights, whatever the
	// table says.
	assert.Equal(t, AccessDenied, Policy{}.Access(RoleAdmin))
	for _, role := range []Role{"", "root", "Admin"} {
		assert.Equal(t, AccessDenied, Policy{MinRole: RoleSelf, Own: []Role{role}}.Access(role), role)
		assert.Equal(t, AccessDenied, Policy{MinRole: role}.Access(RoleAdmin), role)
	}
	_, ok := LookupPolicy("/api/not-a-route")
	assert.False(t, ok)
}

// A role below basic has full access only to routes without data of others.
func TestSelfHasFullAccessOnlyToTheEventStream(t *testing.T) {
	for pattern, policy := range Policies() {
		assert.NotEmpty(t, policy.Method, pattern)
		if policy.Access(RoleSelf) == AccessFull {
			assert.Equal(t, "/api/events", pattern)
		}
	}
}

func TestSessionWithUnknownRoleIsRejected(t *testing.T) {
	manager := NewManager("test-secret", time.Hour)
	for _, role := range []Role{"", "root", "SELF"} {
		token, err := manager.Issue("alice", role)
		if err != nil {
			continue
		}
		_, err = manager.Verify(token)
		assert.Error(t, err, role)
	}
	token, err := manager.Issue("alice", RoleSelf)
	assert.NoError(t, err)
	identity, err := manager.Verify(token)
	assert.NoError(t, err)
	assert.Equal(t, RoleSelf, identity.Role)
}
