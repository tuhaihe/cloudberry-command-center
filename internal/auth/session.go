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
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type Role string

const (
	// RoleSelf sees and cancels only the user's own sessions and queries.
	RoleSelf     Role = "self"
	RoleBasic    Role = "basic"
	RoleOperator Role = "operator"
	RoleAdmin    Role = "admin"
)

// roleRank orders the roles. An unknown role has rank 0 and so no rights.
var roleRank = map[Role]int{RoleSelf: 1, RoleBasic: 2, RoleOperator: 3, RoleAdmin: 4}

// Valid reports whether r is a known role.
func (r Role) Valid() bool {
	return roleRank[r] > 0
}

func (r Role) atLeast(minimum Role) bool {
	return r.Valid() && minimum.Valid() && roleRank[r] >= roleRank[minimum]
}

type Identity struct {
	Username  string    `json:"username"`
	Role      Role      `json:"role"`
	ExpiresAt time.Time `json:"expiresAt"`
	SessionID string    `json:"-"`
}

var (
	// ErrSessionInvalid covers malformed, forged, expired, logged-out and
	// revoked session tokens.
	ErrSessionInvalid = errors.New("invalid session")
	// ErrSessionCheckUnavailable means a session had to be re-checked against
	// the database (a mutating request) and the database could not be reached.
	ErrSessionCheckUnavailable = errors.New("session could not be verified against the database")
)

const (
	// DefaultMaxSessions bounds the in-memory session store.
	DefaultMaxSessions = 10000
	// DefaultMaxSessionsPerUser bounds how many live sessions one user can
	// hold; the oldest is dropped when a new login goes over the limit.
	DefaultMaxSessionsPerUser = 32
	// validationRetryDelay is how long a session keeps its last known role
	// after a failed background re-check before the next attempt.
	validationRetryDelay = 30 * time.Second
)

// RoleValidator returns the current database role of a signed-in user. It
// returns ErrRoleRevoked when the user may no longer log in.
type RoleValidator func(ctx context.Context, username string) (RoleState, error)

type sessionPayload struct {
	Subject   string `json:"sub"`
	Role      Role   `json:"role"`
	SessionID string `json:"sid"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

type sessionEntry struct {
	username    string
	role        Role
	issuedAt    time.Time
	expiresAt   time.Time
	validatedAt time.Time
	retryAt     time.Time
	fingerprint string
	accept      func(RoleState) error
}

// Manager issues signed session tokens and keeps the matching server-side
// session records. A token is only accepted while its session record exists,
// so logout and role revocation take effect at once. Records live in memory:
// every session ends when the process restarts, whether or not a session
// secret is configured.
type Manager struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time

	mu                 sync.Mutex
	sessions           map[string]*sessionEntry
	maxSessions        int
	maxSessionsPerUser int
	validator          RoleValidator
	revalidateEvery    time.Duration
	validations        singleflight.Group
}

func NewManager(secret string, ttl time.Duration) *Manager {
	key := []byte(secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic(fmt.Sprintf("generate session secret: %v", err))
		}
	}
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	return &Manager{
		secret:             key,
		ttl:                ttl,
		now:                time.Now,
		sessions:           make(map[string]*sessionEntry),
		maxSessions:        DefaultMaxSessions,
		maxSessionsPerUser: DefaultMaxSessionsPerUser,
	}
}

// SetRoleValidator makes Authenticate re-check a session's database role at
// most every interval, and on every call that asks for a fresh check. A nil
// validator disables re-checks.
func (m *Manager) SetRoleValidator(validator RoleValidator, interval time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.validator = validator
	m.revalidateEvery = interval
}

func (m *Manager) Issue(username string, role Role) (string, error) {
	return m.issue(username, RoleState{Role: role}, nil)
}

// IssueChecked issues a session for a user whom someone else than the database
// has authenticated. The role is read from the database first, and accept
// decides now and at every re-check whether it may be used. Without a working
// database there is no session.
func (m *Manager) IssueChecked(ctx context.Context, username string, accept func(RoleState) error) (string, error) {
	m.mu.Lock()
	validator := m.validator
	m.mu.Unlock()
	if validator == nil {
		return "", fmt.Errorf("%w: no role check is configured", ErrSessionCheckUnavailable)
	}
	state, err := validator(ctx, username)
	if errors.Is(err, ErrRoleRevoked) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrSessionCheckUnavailable, err)
	}
	if err := accept(state); err != nil {
		return "", err
	}
	return m.issue(username, state, accept)
}

func (m *Manager) issue(username string, state RoleState, accept func(RoleState) error) (string, error) {
	sessionID, err := newSessionID()
	if err != nil {
		return "", err
	}
	now := m.now()
	expiresAt := now.Add(m.ttl)
	payload, err := json.Marshal(sessionPayload{
		Subject:   username,
		Role:      state.Role,
		SessionID: sessionID,
		IssuedAt:  now.Unix(),
		ExpiresAt: expiresAt.Unix(),
	})
	if err != nil {
		return "", err
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payload)
	signature := m.sign(encodedPayload)

	m.mu.Lock()
	m.makeRoomLocked(username, now)
	m.sessions[sessionID] = &sessionEntry{
		username:    username,
		role:        state.Role,
		issuedAt:    now,
		expiresAt:   time.Unix(expiresAt.Unix(), 0),
		validatedAt: now,
		fingerprint: state.CredentialFingerprint,
		accept:      accept,
	}
	m.mu.Unlock()
	return encodedPayload + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// Verify checks a token's signature and expiry and that its session has not
// been revoked. It never contacts the database; the returned role is the
// last known one.
func (m *Manager) Verify(token string) (*Identity, error) {
	payload, err := m.parse(token)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.sessions[payload.SessionID]
	if !ok || entry.username != payload.Subject {
		return nil, fmt.Errorf("%w: session not found", ErrSessionInvalid)
	}
	if !entry.expiresAt.After(m.now()) {
		delete(m.sessions, payload.SessionID)
		return nil, fmt.Errorf("%w: session expired", ErrSessionInvalid)
	}
	return &Identity{Username: entry.username, Role: entry.role, ExpiresAt: entry.expiresAt, SessionID: payload.SessionID}, nil
}

// Authenticate verifies a token like Verify and re-checks the user's database
// role when the last check is older than the configured interval, or always
// when fresh is true. A user who was dropped, lost LOGIN or changed password
// has the session revoked; a changed role mapping applies at once.
//
// If the database cannot be reached, a non-fresh call keeps the last known
// role, while a fresh call fails with ErrSessionCheckUnavailable.
func (m *Manager) Authenticate(ctx context.Context, token string, fresh bool) (*Identity, error) {
	identity, err := m.Verify(token)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	validator, interval := m.validator, m.revalidateEvery
	entry := m.sessions[identity.SessionID]
	due := false
	if validator != nil && entry != nil {
		now := m.now()
		due = fresh || (now.Sub(entry.validatedAt) >= interval && !now.Before(entry.retryAt))
	}
	m.mu.Unlock()
	if !due {
		return identity, nil
	}

	key := identity.SessionID
	if fresh {
		key = "fresh:" + key
	}
	result, err, _ := m.validations.Do(key, func() (interface{}, error) {
		return validator(ctx, identity.Username)
	})
	if err != nil {
		if errors.Is(err, ErrRoleRevoked) {
			m.Revoke(identity.SessionID)
			return nil, fmt.Errorf("%w: %w", ErrSessionInvalid, err)
		}
		m.mu.Lock()
		if current, ok := m.sessions[identity.SessionID]; ok {
			current.retryAt = m.now().Add(validationRetryDelay)
		}
		m.mu.Unlock()
		if fresh {
			return nil, fmt.Errorf("%w: %w", ErrSessionCheckUnavailable, err)
		}
		return identity, nil
	}
	state := result.(RoleState)

	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.sessions[identity.SessionID]
	if !ok {
		return nil, fmt.Errorf("%w: session not found", ErrSessionInvalid)
	}
	if entry.accept != nil {
		if err := entry.accept(state); err != nil {
			delete(m.sessions, identity.SessionID)
			return nil, fmt.Errorf("%w: %w", ErrSessionInvalid, err)
		}
	}
	if state.CredentialFingerprint != "" {
		if entry.fingerprint != "" && entry.fingerprint != state.CredentialFingerprint {
			delete(m.sessions, identity.SessionID)
			return nil, fmt.Errorf("%w: password changed", ErrSessionInvalid)
		}
		entry.fingerprint = state.CredentialFingerprint
	}
	entry.role = state.Role
	entry.validatedAt = m.now()
	entry.retryAt = time.Time{}
	identity.Role = state.Role
	return identity, nil
}

// Revoke ends one session. It is safe to call for an unknown session ID.
func (m *Manager) Revoke(sessionID string) {
	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()
}

// RevokeToken ends the session a token belongs to. Expired or invalid tokens
// are ignored.
func (m *Manager) RevokeToken(token string) {
	if payload, err := m.parse(token); err == nil {
		m.Revoke(payload.SessionID)
	}
}

// SessionCount returns the number of live session records.
func (m *Manager) SessionCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

func (m *Manager) parse(token string) (*sessionPayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, fmt.Errorf("%w: malformed token", ErrSessionInvalid)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(signature, m.sign(parts[0])) {
		return nil, fmt.Errorf("%w: bad signature", ErrSessionInvalid)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: bad payload", ErrSessionInvalid)
	}
	var payload sessionPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil || payload.Subject == "" || payload.SessionID == "" {
		return nil, fmt.Errorf("%w: bad payload", ErrSessionInvalid)
	}
	if !payload.Role.Valid() {
		return nil, fmt.Errorf("%w: bad role", ErrSessionInvalid)
	}
	if !time.Unix(payload.ExpiresAt, 0).After(m.now()) {
		return nil, fmt.Errorf("%w: session expired", ErrSessionInvalid)
	}
	return &payload, nil
}

// makeRoomLocked drops expired sessions when the store is full, then the
// oldest sessions of the same user and finally the oldest session overall so
// that a new login always fits. The caller holds m.mu.
func (m *Manager) makeRoomLocked(username string, now time.Time) {
	userCount := 0
	for _, entry := range m.sessions {
		if entry.username == username {
			userCount++
		}
	}
	for userCount >= m.maxSessionsPerUser && m.maxSessionsPerUser > 0 {
		if !m.evictOldestLocked(func(entry *sessionEntry) bool { return entry.username == username }) {
			break
		}
		userCount--
	}
	if len(m.sessions) < m.maxSessions {
		return
	}
	for id, entry := range m.sessions {
		if !entry.expiresAt.After(now) {
			delete(m.sessions, id)
		}
	}
	for len(m.sessions) >= m.maxSessions && m.maxSessions > 0 {
		if !m.evictOldestLocked(func(*sessionEntry) bool { return true }) {
			break
		}
	}
}

func (m *Manager) evictOldestLocked(match func(*sessionEntry) bool) bool {
	oldestID := ""
	var oldest time.Time
	for id, entry := range m.sessions {
		if !match(entry) {
			continue
		}
		if oldestID == "" || entry.issuedAt.Before(oldest) {
			oldestID, oldest = id, entry.issuedAt
		}
	}
	if oldestID == "" {
		return false
	}
	delete(m.sessions, oldestID)
	return true
}

func newSessionID() (string, error) {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (m *Manager) sign(encodedPayload string) []byte {
	mac := hmac.New(sha256.New, m.secret)
	_, _ = mac.Write([]byte(encodedPayload))
	return mac.Sum(nil)
}
