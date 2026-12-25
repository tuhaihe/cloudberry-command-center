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

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgx/v4"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// The assignment rules live in the database, in the extension
// query_assignment. Command Center keeps no copy.

var (
	ErrAssignmentInvalid     = errors.New("invalid assignment rule")
	ErrAssignmentConflict    = errors.New("someone else changed the assignment rules; check the list and save again")
	ErrAssignmentUnavailable = errors.New("the extension query_assignment is not ready")
	ErrRoleNotFound          = errors.New("the role does not exist")
)

const (
	maxAssignmentRules   = 200
	maxAssignmentNameLen = 63
	maxAssignmentTagsLen = 255

	assignmentTagsTTL = 5 * time.Second
	// assignmentMissingTTL is how long a cluster without the extension is not asked again.
	assignmentMissingTTL = time.Minute
)

// AssignmentStatus says whether the extension can be used.
type AssignmentStatus string

const (
	AssignmentReady        AssignmentStatus = "ready"
	AssignmentNotAvailable AssignmentStatus = "not_available" // no files on the coordinator
	AssignmentNotLoaded    AssignmentStatus = "not_loaded"    // not in shared_preload_libraries
	AssignmentNotCreated   AssignmentStatus = "not_created"   // no CREATE EXTENSION
)

// AssignmentRule chooses a resource group. An empty condition matches everything.
type AssignmentRule struct {
	Name        string `json:"name"`
	Group       string `json:"group"`
	Role        string `json:"role"`
	Database    string `json:"database"`
	Application string `json:"application"`
	Tags        string `json:"tags"`
	Enabled     bool   `json:"enabled"`
}

// AssignmentState is what the database has now.
type AssignmentState struct {
	Status   AssignmentStatus `json:"status"`
	Database string           `json:"database"`
	Version  string           `json:"version,omitempty"`
	// Rules are in the order they are tried in.
	Rules       []AssignmentRule `json:"rules"`
	Enabled     bool             `json:"enabled"`
	RuleVersion string           `json:"ruleVersion"`
	Groups      []string         `json:"groups"`
	Roles       []string         `json:"roles"`
	Databases   []string         `json:"databases"`
	Superuser   bool             `json:"-"`
}

// AssignmentCheck is the answer to "which group would this session get".
type AssignmentCheck struct {
	// Rule is empty when no rule matches.
	Rule string `json:"rule"`
	// Group is where the transaction would run.
	Group string `json:"group"`
	// RoleGroup is the normal group of the role.
	RoleGroup string `json:"roleGroup"`
	// Fallback is true when the group of the rule cannot be used.
	Fallback bool `json:"fallback"`
}

// SessionTags are the tags and the rule of the last transaction of a session.
type SessionTags struct {
	User string // the login role of the session
	Tags string
	Rule string
}

// AssignmentService reads and changes the rules in the database.
type AssignmentService struct {
	pg config.PGConfig

	mu        sync.Mutex
	tags      map[int64]SessionTags
	tagsUntil time.Time
}

func NewAssignmentService(pg config.PGConfig) *AssignmentService {
	return &AssignmentService{pg: pg}
}

func (s *AssignmentService) connect(ctx context.Context) (*pgx.Conn, error) {
	conn, err := authn.ConnectCoordinator(ctx, s.pg, func(c *pgx.ConnConfig) {
		if c.RuntimeParams == nil {
			c.RuntimeParams = make(map[string]string)
		}
		c.RuntimeParams["gp_resource_group_bypass"] = "on"
	})
	if err != nil {
		return nil, fmt.Errorf("connect to coordinator database: %w", err)
	}
	return conn, nil
}

func assignmentStatus(ctx context.Context, conn *pgx.Conn) (status AssignmentStatus, version string, err error) {
	var available, loaded bool
	err = conn.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM pg_available_extensions WHERE name = 'query_assignment'),
       'query_assignment' = ANY (string_to_array(replace(replace(current_setting('shared_preload_libraries'), ' ', ''), '"', ''), ',')),
       COALESCE((SELECT extversion FROM pg_extension WHERE extname = 'query_assignment'), '')`).
		Scan(&available, &loaded, &version)
	switch {
	case err != nil:
		return "", "", fmt.Errorf("look for the extension: %w", err)
	case !available:
		return AssignmentNotAvailable, version, nil
	case !loaded:
		return AssignmentNotLoaded, version, nil
	case version == "":
		return AssignmentNotCreated, version, nil
	}
	return AssignmentReady, version, nil
}

// State reads the rules and the names a rule can use.
func (s *AssignmentService) State(ctx context.Context) (*AssignmentState, error) {
	conn, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	return readAssignmentState(ctx, conn)
}

func readAssignmentState(ctx context.Context, conn *pgx.Conn) (*AssignmentState, error) {
	state := &AssignmentState{Rules: []AssignmentRule{}, Groups: []string{}, Roles: []string{}, Databases: []string{}}
	var err error
	if state.Status, state.Version, err = assignmentStatus(ctx, conn); err != nil {
		return nil, err
	}
	err = conn.QueryRow(ctx, `
SELECT current_database()::text,
       (SELECT rolsuper FROM pg_roles WHERE rolname = current_user),
       ARRAY(SELECT rsgname::text FROM pg_resgroup WHERE rsgname <> 'system_group' ORDER BY 1),
       ARRAY(SELECT rolname::text FROM pg_roles WHERE rolname !~ '^pg_' ORDER BY 1),
       ARRAY(SELECT datname::text FROM pg_database WHERE datallowconn AND datname !~ '^template' ORDER BY 1)`).
		Scan(&state.Database, &state.Superuser, &state.Groups, &state.Roles, &state.Databases)
	if err != nil {
		return nil, fmt.Errorf("read groups, roles and databases: %w", err)
	}
	if state.Status != AssignmentReady {
		return state, nil
	}
	var rules string
	err = conn.QueryRow(ctx, `SELECT rules::text, enabled, version FROM query_assignment.rules()`).
		Scan(&rules, &state.Enabled, &state.RuleVersion)
	if err != nil {
		return nil, fmt.Errorf("read assignment rules: %w", err)
	}
	if err = json.Unmarshal([]byte(rules), &state.Rules); err != nil {
		return nil, fmt.Errorf("decode assignment rules: %w", err)
	}
	return state, nil
}

// Save replaces all rules when version is still the current one, and returns
// a description of the change for the audit log.
func (s *AssignmentService) Save(ctx context.Context, rules []AssignmentRule, enabled bool, version string) (string, error) {
	rules, err := cleanAssignmentRules(rules)
	if err != nil {
		return "", err
	}
	conn, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	old, err := readAssignmentState(ctx, conn)
	if err != nil {
		return "", err
	}
	if old.Status != AssignmentReady {
		return "", ErrAssignmentUnavailable
	}
	if old.RuleVersion != version {
		return "", ErrAssignmentConflict
	}
	encoded, err := json.Marshal(rules)
	if err != nil {
		return "", err
	}
	_, err = conn.Exec(ctx, `SELECT query_assignment.set_rules($1::text::json, $2, $3)`, string(encoded), enabled, version)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40001" {
		return "", ErrAssignmentConflict
	}
	if err != nil {
		return "", fmt.Errorf("save assignment rules: %w", err)
	}
	return describeAssignmentChange(old.Rules, rules, old.Enabled, enabled), nil
}

// Check asks the database which rule matches, with the code that assigns queries.
func (s *AssignmentService) Check(ctx context.Context, role, database, application, tags string) (*AssignmentCheck, error) {
	conn, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	status, _, err := assignmentStatus(ctx, conn)
	if err != nil {
		return nil, err
	}
	if status != AssignmentReady {
		return nil, ErrAssignmentUnavailable
	}
	check := &AssignmentCheck{}
	err = conn.QueryRow(ctx, `
SELECT COALESCE(rule, ''), COALESCE(rule_group, ''), COALESCE(role_group, '')
FROM query_assignment.check_session($1, $2, $3, $4)`, role, database, application, tags).
		Scan(&check.Rule, &check.Group, &check.RoleGroup)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42704" {
		return nil, ErrRoleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("check assignment rules: %w", err)
	}
	if check.Group == "" {
		check.Fallback = check.Rule != ""
		check.Group = check.RoleGroup
	}
	return check, nil
}

// Tags returns the tags of all sessions by session ID, at most a few seconds
// old. It is empty when the extension is not ready.
func (s *AssignmentService) Tags(ctx context.Context) (map[int64]SessionTags, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.tagsUntil) {
		return s.tags, nil
	}
	// Also after an error, so that a broken connection does not slow down each page.
	s.tags, s.tagsUntil = nil, time.Now().Add(assignmentTagsTTL)
	conn, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	status, _, err := assignmentStatus(ctx, conn)
	if err != nil {
		return nil, err
	}
	if status != AssignmentReady {
		s.tagsUntil = time.Now().Add(assignmentMissingTTL)
		return nil, nil
	}
	rows, err := conn.Query(ctx, `
SELECT s.sess_id::bigint, COALESCE(a.usename, ''), COALESCE(s.tags, ''), COALESCE(s.rule, '')
FROM query_assignment.sessions() s JOIN pg_catalog.pg_stat_activity a USING (pid)
WHERE s.tags IS NOT NULL OR s.rule IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("read session tags: %w", err)
	}
	defer rows.Close()
	tags := make(map[int64]SessionTags)
	for rows.Next() {
		var sessID int64
		var entry SessionTags
		if err = rows.Scan(&sessID, &entry.User, &entry.Tags, &entry.Rule); err != nil {
			return nil, fmt.Errorf("read session tags: %w", err)
		}
		tags[sessID] = entry
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read session tags: %w", err)
	}
	s.tags = tags
	return tags, nil
}

// cleanAssignmentRules trims the fields and rejects rules that could not work.
func cleanAssignmentRules(rules []AssignmentRule) ([]AssignmentRule, error) {
	if len(rules) > maxAssignmentRules {
		return nil, fmt.Errorf("%w: at most %d rules are possible", ErrAssignmentInvalid, maxAssignmentRules)
	}
	names := make(map[string]bool, len(rules))
	cleaned := make([]AssignmentRule, len(rules))
	for i, rule := range rules {
		for _, field := range []struct {
			label string
			value *string
			limit int
		}{
			{"name", &rule.Name, maxAssignmentNameLen},
			{"resource group", &rule.Group, maxAssignmentNameLen},
			{"role", &rule.Role, maxAssignmentNameLen},
			{"database", &rule.Database, maxAssignmentNameLen},
			{"application name", &rule.Application, maxAssignmentNameLen},
			{"tags", &rule.Tags, maxAssignmentTagsLen},
		} {
			*field.value = strings.TrimSpace(*field.value)
			if len(*field.value) > field.limit {
				return nil, fmt.Errorf("%w: the %s of rule %d is longer than %d bytes", ErrAssignmentInvalid, field.label, i+1, field.limit)
			}
			if strings.ContainsFunc(*field.value, unicode.IsControl) {
				return nil, fmt.Errorf("%w: the %s of rule %d has a control character", ErrAssignmentInvalid, field.label, i+1)
			}
		}
		switch {
		case rule.Name == "":
			return nil, fmt.Errorf("%w: rule %d has no name", ErrAssignmentInvalid, i+1)
		case names[rule.Name]:
			return nil, fmt.Errorf("%w: there are two rules with the name %q", ErrAssignmentInvalid, rule.Name)
		case rule.Group == "":
			return nil, fmt.Errorf("%w: rule %q has no resource group", ErrAssignmentInvalid, rule.Name)
		}
		names[rule.Name] = true
		for _, tag := range strings.Split(rule.Tags, ";") {
			if tag = strings.TrimSpace(tag); tag == "" {
				continue
			}
			if name, value, ok := strings.Cut(tag, "="); !ok || name == "" || value == "" {
				return nil, fmt.Errorf("%w: tag %q of rule %q is not name=value", ErrAssignmentInvalid, tag, rule.Name)
			}
		}
		cleaned[i] = rule
	}
	return cleaned, nil
}

// describeAssignmentChange lists each changed rule with its old and new value.
func describeAssignmentChange(old, updated []AssignmentRule, wasEnabled, enabled bool) string {
	var changes []string
	if wasEnabled != enabled {
		changes = append(changes, fmt.Sprintf("all rules enabled: %t -> %t", wasEnabled, enabled))
	}
	text := func(rule AssignmentRule) string {
		encoded, _ := json.Marshal(rule)
		return string(encoded)
	}
	order := func(rules []AssignmentRule) string {
		names := make([]string, len(rules))
		for i, rule := range rules {
			names[i] = rule.Name
		}
		return fmt.Sprintf("%q", names)
	}
	before := make(map[string]AssignmentRule, len(old))
	for _, rule := range old {
		before[rule.Name] = rule
	}
	for _, rule := range updated {
		previous, existed := before[rule.Name]
		delete(before, rule.Name)
		switch {
		case !existed:
			changes = append(changes, "added "+text(rule))
		case previous != rule:
			changes = append(changes, "changed "+text(previous)+" -> "+text(rule))
		}
	}
	for _, rule := range old {
		if _, removed := before[rule.Name]; removed {
			changes = append(changes, "removed "+text(rule))
		}
	}
	if from, to := order(old), order(updated); from != to {
		changes = append(changes, "order "+from+" -> "+to)
	}
	if len(changes) == 0 {
		return "no change"
	}
	return strings.Join(changes, "; ")
}
