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
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionRoundTripAndExpiry(t *testing.T) {
	now := time.Unix(1700000000, 0)
	manager := NewManager("test-secret", time.Hour)
	manager.now = func() time.Time { return now }
	token, err := manager.Issue("alice", RoleOperator)
	require.NoError(t, err)
	identity, err := manager.Verify(token)
	require.NoError(t, err)
	assert.Equal(t, "alice", identity.Username)
	assert.Equal(t, RoleOperator, identity.Role)
	assert.Equal(t, now.Add(time.Hour), identity.ExpiresAt)

	_, err = manager.Verify(token + "x")
	assert.Error(t, err)
	other := NewManager("another-secret", time.Hour)
	other.now = manager.now
	_, err = other.Verify(token)
	assert.Error(t, err)

	manager.now = func() time.Time { return now.Add(2 * time.Hour) }
	_, err = manager.Verify(token)
	assert.Error(t, err)
}

func TestLogoutRevokesCopiedToken(t *testing.T) {
	manager := NewManager("test-secret", time.Hour)
	token, err := manager.Issue("alice", RoleAdmin)
	require.NoError(t, err)
	copied := token
	manager.RevokeToken(token)
	_, err = manager.Verify(copied)
	assert.ErrorIs(t, err, ErrSessionInvalid)
}

func TestTokenFromAnotherProcessIsRejected(t *testing.T) {
	// Same secret, separate store: sessions do not survive a restart even
	// when a session secret is configured.
	first := NewManager("shared-secret", time.Hour)
	token, err := first.Issue("alice", RoleBasic)
	require.NoError(t, err)
	restarted := NewManager("shared-secret", time.Hour)
	_, err = restarted.Verify(token)
	assert.ErrorIs(t, err, ErrSessionInvalid)
}

func TestSessionStoreIsBounded(t *testing.T) {
	now := time.Unix(1700000000, 0)
	manager := NewManager("test-secret", time.Hour)
	manager.maxSessions = 3
	manager.maxSessionsPerUser = 2
	manager.now = func() time.Time { return now }

	tick := func() { now = now.Add(time.Second) }
	a1, err := manager.Issue("alice", RoleBasic)
	require.NoError(t, err)
	tick()
	a2, err := manager.Issue("alice", RoleBasic)
	require.NoError(t, err)
	tick()
	a3, err := manager.Issue("alice", RoleBasic)
	require.NoError(t, err)
	_, err = manager.Verify(a1)
	assert.Error(t, err, "oldest session of the same user should be dropped")
	_, err = manager.Verify(a2)
	assert.NoError(t, err)
	_, err = manager.Verify(a3)
	assert.NoError(t, err)

	tick()
	b1, err := manager.Issue("bob", RoleBasic)
	require.NoError(t, err)
	tick()
	_, err = manager.Issue("carol", RoleBasic)
	require.NoError(t, err)
	assert.Equal(t, 3, manager.SessionCount())
	_, err = manager.Verify(a2)
	assert.Error(t, err, "oldest session overall should be dropped when the store is full")
	_, err = manager.Verify(b1)
	assert.NoError(t, err)
}

func TestAuthenticateRevalidatesRole(t *testing.T) {
	now := time.Unix(1700000000, 0)
	manager := NewManager("test-secret", 12*time.Hour)
	manager.now = func() time.Time { return now }
	state := RoleState{Role: RoleAdmin}
	var stateErr error
	calls := 0
	manager.SetRoleValidator(func(ctx context.Context, username string) (RoleState, error) {
		calls++
		return state, stateErr
	}, 5*time.Minute)

	token, err := manager.Issue("alice", RoleAdmin)
	require.NoError(t, err)

	// Within the interval the cached role is used without a database call.
	identity, err := manager.Authenticate(context.Background(), token, false)
	require.NoError(t, err)
	assert.Equal(t, RoleAdmin, identity.Role)
	assert.Equal(t, 0, calls)

	// A downgrade is picked up once the interval has passed.
	state = RoleState{Role: RoleBasic}
	now = now.Add(6 * time.Minute)
	identity, err = manager.Authenticate(context.Background(), token, false)
	require.NoError(t, err)
	assert.Equal(t, RoleBasic, identity.Role)
	assert.Equal(t, 1, calls)

	// Fresh checks always hit the database.
	state = RoleState{Role: RoleOperator}
	identity, err = manager.Authenticate(context.Background(), token, true)
	require.NoError(t, err)
	assert.Equal(t, RoleOperator, identity.Role)
	assert.Equal(t, 2, calls)

	// NOLOGIN / dropped role revokes the session for good.
	stateErr = ErrRoleRevoked
	_, err = manager.Authenticate(context.Background(), token, true)
	assert.ErrorIs(t, err, ErrSessionInvalid)
	stateErr = nil
	_, err = manager.Verify(token)
	assert.ErrorIs(t, err, ErrSessionInvalid)
}

func TestAuthenticateDatabaseOutage(t *testing.T) {
	now := time.Unix(1700000000, 0)
	manager := NewManager("test-secret", 12*time.Hour)
	manager.now = func() time.Time { return now }
	calls := 0
	manager.SetRoleValidator(func(ctx context.Context, username string) (RoleState, error) {
		calls++
		return RoleState{}, errors.New("connection refused")
	}, time.Minute)
	token, err := manager.Issue("alice", RoleOperator)
	require.NoError(t, err)
	now = now.Add(2 * time.Minute)

	// Reads keep the last known role while the database is down.
	identity, err := manager.Authenticate(context.Background(), token, false)
	require.NoError(t, err)
	assert.Equal(t, RoleOperator, identity.Role)
	assert.Equal(t, 1, calls)
	// The next background attempt waits for the retry delay.
	_, err = manager.Authenticate(context.Background(), token, false)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)

	// Mutating requests need a successful check.
	_, err = manager.Authenticate(context.Background(), token, true)
	assert.ErrorIs(t, err, ErrSessionCheckUnavailable)
}

func TestAuthenticateRevokesOnPasswordChange(t *testing.T) {
	manager := NewManager("test-secret", time.Hour)
	fingerprint := "aaa"
	manager.SetRoleValidator(func(ctx context.Context, username string) (RoleState, error) {
		return RoleState{Role: RoleBasic, CredentialFingerprint: fingerprint}, nil
	}, time.Minute)
	token, err := manager.Issue("alice", RoleBasic)
	require.NoError(t, err)
	_, err = manager.Authenticate(context.Background(), token, true)
	require.NoError(t, err)
	fingerprint = "bbb"
	_, err = manager.Authenticate(context.Background(), token, true)
	assert.ErrorIs(t, err, ErrSessionInvalid)
	_, err = manager.Verify(token)
	assert.Error(t, err)
}

func TestIssueCheckedNeedsAWorkingDatabase(t *testing.T) {
	accept := func(RoleState) error { return nil }
	manager := NewManager("secret", time.Hour)
	_, err := manager.IssueChecked(context.Background(), "alice", accept)
	assert.ErrorIs(t, err, ErrSessionCheckUnavailable)

	manager.SetRoleValidator(func(context.Context, string) (RoleState, error) {
		return RoleState{}, errors.New("connection refused")
	}, time.Hour)
	_, err = manager.IssueChecked(context.Background(), "alice", accept)
	assert.ErrorIs(t, err, ErrSessionCheckUnavailable)
	assert.Zero(t, manager.SessionCount())
}
