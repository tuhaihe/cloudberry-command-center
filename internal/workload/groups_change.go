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
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgx/v4"
)

// GroupAction is a kind of change to resource groups.
type GroupAction string

const (
	GroupCreate     GroupAction = "create"
	GroupAlter      GroupAction = "alter"
	GroupDrop       GroupAction = "drop"
	GroupAssignRole GroupAction = "assign-role"
)

// GroupChange is a requested change. No text of the request gets into the SQL
// except the two quoted names and the names of known tablespaces.
type GroupChange struct {
	Action GroupAction `json:"action"`
	Group  string      `json:"group"`
	// Settings has the wanted values by the name in the DDL, for create and alter.
	// They are pointers so that null is refused and not read as 0.
	Settings map[string]*int64 `json:"settings"`
	// IOLimits replaces the I/O limits, for create and alter. An empty list
	// removes them, nil leaves them unchanged.
	IOLimits *[]IOLimit `json:"ioLimits"`
	// Fingerprint is that of the group when the user read it, for alter and drop.
	Fingerprint string `json:"fingerprint"`
	// Role moves from CurrentGroup, the group the user saw, to Group.
	Role         string `json:"role"`
	CurrentGroup string `json:"currentGroup"`
	// ConfirmedWarnings are the warnings that the user saw and accepted. They
	// must be those of the plan when it is applied.
	ConfirmedWarnings []string `json:"confirmedWarnings"`
}

var (
	ErrGroupChangeInvalid  = errors.New("invalid change")
	ErrGroupChangeConflict = errors.New("the configuration has changed")
	ErrGroupNotFound       = errors.New("not found")
)

func invalidChange(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrGroupChangeInvalid, fmt.Sprintf(format, args...))
}

func changedSinceRead(format string, args ...any) error {
	return fmt.Errorf("%w: %s; reload and check again", ErrGroupChangeConflict, fmt.Sprintf(format, args...))
}

// SettingChange is one difference that a plan makes.
type SettingChange struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to"`
}

// GroupPlan is what a change will do.
type GroupPlan struct {
	Statements []string        `json:"statements"`
	Changes    []SettingChange `json:"changes"`
	Warnings   []string        `json:"warnings"`
}

const cpuMaxPercent = "cpu_max_percent"

// groupSettings lists the editable settings in the order they are applied.
// Unlimited settings also accept -1.
var groupSettings = []struct {
	name      string
	min, max  int64
	unlimited bool
	value     func(*ResourceGroup) int64
}{
	{name: "concurrency", max: math.MaxInt32, value: func(g *ResourceGroup) int64 { return g.Concurrency }},
	{name: cpuMaxPercent, min: 1, max: 100, unlimited: true, value: func(g *ResourceGroup) int64 { return g.CPUMaxPercent }},
	{name: "cpu_weight", min: 1, max: 500, value: func(g *ResourceGroup) int64 { return g.CPUWeight }},
	{name: "memory_quota", max: math.MaxInt32, unlimited: true, value: func(g *ResourceGroup) int64 { return g.MemoryQuotaMB }},
	{name: "min_cost", max: math.MaxInt32, value: func(g *ResourceGroup) int64 { return g.MinCost }},
}

// planChange checks change against state and returns the statements for it.
func planChange(state *GroupState, change GroupChange) (*GroupPlan, error) {
	if err := checkName("group", change.Group); err != nil {
		return nil, err
	}
	plan := &GroupPlan{Statements: []string{}, Changes: []SettingChange{}, Warnings: []string{}}
	group := state.group(change.Group)
	name := pgx.Identifier{change.Group}.Sanitize()

	if change.Action == GroupCreate {
		if group != nil {
			return nil, invalidChange("resource group %q already exists", change.Group)
		}
		if _, ok := change.Settings[cpuMaxPercent]; !ok {
			return nil, invalidChange("%s is required", cpuMaxPercent)
		}
		if err := plan.addSettings(state, change, nil); err != nil {
			return nil, err
		}
		options := make([]string, len(plan.Changes))
		for i, c := range plan.Changes {
			options[i] = c.Name + "=" + c.To
		}
		plan.Statements = append(plan.Statements, "CREATE RESOURCE GROUP "+name+" WITH ("+strings.Join(options, ", ")+")")
		return plan, nil
	}

	if group == nil {
		return nil, fmt.Errorf("resource group %q %w", change.Group, ErrGroupNotFound)
	}
	if group.Name == systemGroup {
		return nil, invalidChange("%s is reserved for the database", systemGroup)
	}
	switch change.Action {
	case GroupAlter, GroupDrop:
		if change.Fingerprint == "" {
			return nil, invalidChange("fingerprint is required")
		}
		if change.Fingerprint != group.Fingerprint {
			return nil, changedSinceRead("resource group %q was changed by someone else", group.Name)
		}
		if change.Action == GroupDrop {
			return plan, plan.drop(group, name)
		}
		if err := plan.addSettings(state, change, group); err != nil {
			return nil, err
		}
		if len(plan.Changes) == 0 {
			return nil, invalidChange("nothing to change")
		}
		for _, c := range plan.Changes {
			plan.Statements = append(plan.Statements, "ALTER RESOURCE GROUP "+name+" SET "+c.Name+" "+c.To)
		}
		return plan, nil
	case GroupAssignRole:
		return plan, plan.assignRole(state, change, name)
	default:
		return nil, invalidChange("unknown action %q", change.Action)
	}
}

// checkName rejects names that the server would silently change.
func checkName(what, name string) error {
	switch {
	case name == "":
		return invalidChange("%s is required", what)
	case len(name) > 63:
		return invalidChange("%s must not be longer than 63 bytes", what)
	case strings.ContainsRune(name, 0):
		return invalidChange("%s must not contain a zero byte", what)
	case what == "group" && name == "none":
		return invalidChange(`the name "none" is reserved`)
	}
	return nil
}

// addSettings adds the settings that differ from group, which is nil for a new one.
func (p *GroupPlan) addSettings(state *GroupState, change GroupChange, group *ResourceGroup) error {
	known := 0
	for _, setting := range groupSettings {
		value, ok := change.Settings[setting.name]
		if !ok {
			continue
		}
		known++
		if value == nil {
			return invalidChange("%s must be a number", setting.name)
		}
		to := *value
		limit := setting.max
		if setting.name == "concurrency" {
			limit = state.MaxConnections
		}
		if (to < setting.min || to > limit) && (!setting.unlimited || to != -1) {
			allowed := fmt.Sprintf("between %d and %d", setting.min, limit)
			if setting.unlimited {
				allowed += ", or -1 for no limit"
			}
			return invalidChange("%s must be %s", setting.name, allowed)
		}
		item := SettingChange{Name: setting.name, To: strconv.FormatInt(to, 10)}
		if group != nil {
			from := setting.value(group)
			if from == to {
				continue
			}
			item.From = strconv.FormatInt(from, 10)
		}
		p.Changes = append(p.Changes, item)

		switch setting.name {
		case "concurrency":
			if to > 0 {
				break
			}
			if change.Group == adminGroup {
				return invalidChange("concurrency of %s must be at least 1", adminGroup)
			}
			p.Warnings = append(p.Warnings, "With concurrency 0, every new query of this group waits until the value is raised.")
		case cpuMaxPercent:
			if group != nil && group.usesCPUSet() {
				return invalidChange("%s cannot be set: the group uses cpuset %s, and the change would remove it", cpuMaxPercent, group.CPUSet)
			}
			p.warnCPUSum(state, change.Group, to, group)
		}
	}
	if known != len(change.Settings) {
		return invalidChange("settings can only have concurrency, cpu_max_percent, cpu_weight, memory_quota and min_cost")
	}
	return p.addIOLimit(state, change, group)
}

// warnCPUSum warns when a higher limit makes the sum exceed 100. The server
// accepts that; the groups can then not all reach their limit at once.
func (p *GroupPlan) warnCPUSum(state *GroupState, name string, to int64, group *ResourceGroup) {
	if to < 0 || (group != nil && group.CPUMaxPercent >= to) {
		return
	}
	sum := to
	for _, other := range state.Groups {
		if other.Name != name && other.CPUMaxPercent > 0 {
			sum += other.CPUMaxPercent
		}
	}
	if sum > 100 {
		p.Warnings = append(p.Warnings, fmt.Sprintf(
			"The cpu_max_percent of all groups adds up to %d%%. The groups cannot all reach their limit at the same time.", sum))
	}
}

func (p *GroupPlan) drop(group *ResourceGroup, name string) error {
	switch {
	case group.BuiltIn:
		return invalidChange("the built-in group %s cannot be dropped", group.Name)
	case len(group.Roles) > 0:
		return invalidChange("%d role(s) use this group; assign them to another group first", len(group.Roles))
	case group.activeQueries > 0:
		return invalidChange("%d session(s) run or wait in this group; wait for them or cancel them first", group.activeQueries)
	}
	p.Statements = append(p.Statements, "DROP RESOURCE GROUP "+name)
	return nil
}

func (p *GroupPlan) assignRole(state *GroupState, change GroupChange, name string) error {
	if err := checkName("role", change.Role); err != nil {
		return err
	}
	role, current := state.groupOfRole(change.Role)
	switch {
	case role == nil:
		return fmt.Errorf("role %q %w", change.Role, ErrGroupNotFound)
	case role.Superuser:
		return invalidChange("the group of a superuser cannot be changed here")
	case change.Group == adminGroup:
		return invalidChange("only superusers can use %s", adminGroup)
	case change.CurrentGroup == "":
		return invalidChange("currentGroup is required")
	case change.CurrentGroup != current.Name:
		return changedSinceRead("role %q is now in group %q", role.Name, current.Name)
	case current.Name == change.Group:
		return invalidChange("role %q is already in this group", role.Name)
	}
	p.Changes = append(p.Changes, SettingChange{Name: "resource group", From: current.Name, To: change.Group})
	p.Statements = append(p.Statements, "ALTER ROLE "+pgx.Identifier{role.Name}.Sanitize()+" RESOURCE GROUP "+name)
	return nil
}

// Preview checks change and returns what Apply would do.
func (s *GroupService) Preview(ctx context.Context, change GroupChange) (*GroupPlan, error) {
	state, err := s.State(ctx)
	if err != nil {
		return nil, err
	}
	return planChange(state, change)
}

// Results of one statement and of a whole change.
const (
	StatementApplied = "applied"
	StatementFailed  = "failed"
	// StatementUnknown means that the connection broke, so that the statement
	// may or may not have taken effect.
	StatementUnknown = "unknown"
	StatementNotRun  = "not_run"

	OutcomePartial = "partial"
)

// StatementResult is what happened to one statement.
type StatementResult struct {
	SQL      string   `json:"sql"`
	Status   string   `json:"status"`
	Error    string   `json:"error,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// GroupResult is the result of a change. The statements cannot share a
// transaction, so some can be applied while a later one failed.
type GroupResult struct {
	// Outcome is applied, partial, failed or unknown.
	Outcome string            `json:"outcome"`
	Results []StatementResult `json:"results"`
	// Group is the group as read after the change, nil when it does not exist.
	Group *ResourceGroup `json:"group"`
	// ReadError is set when the group could not be read after the change.
	ReadError string `json:"readError,omitempty"`
}

// Apply runs the statements of change one after the other and stops at the
// first that is not applied. Nothing is rolled back.
func (s *GroupService) Apply(ctx context.Context, change GroupChange) (*GroupResult, error) {
	// A closed browser must not stop the change half way.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), groupApplyTimeout)
	defer cancel()
	s.applying.Lock()
	defer s.applying.Unlock()

	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer db.close()
	state, err := db.state(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := planChange(state, change)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(plan.Warnings, change.ConfirmedWarnings) {
		return nil, changedSinceRead("these warnings must be confirmed: %s", strings.Join(plan.Warnings, " "))
	}

	result := &GroupResult{Outcome: StatementApplied}
	for i, sql := range plan.Statements {
		item := StatementResult{SQL: sql, Status: StatementNotRun}
		if result.Outcome == StatementApplied {
			var execErr error
			item.Warnings, execErr = db.exec(ctx, sql)
			item.Status = statementStatus(execErr)
			if execErr != nil {
				item.Error = execErr.Error()
				result.Outcome = item.Status
				if item.Status == StatementFailed && i > 0 {
					result.Outcome = OutcomePartial
				}
			}
		}
		result.Results = append(result.Results, item)
	}

	after, err := s.State(ctx)
	if err != nil {
		result.ReadError = err.Error()
		return result, nil
	}
	result.Group = after.group(change.Group)
	return result, nil
}

// statementStatus is failed only when the server said so. Without an answer, or
// when the server closed the connection, the statement may have been committed.
func statementStatus(err error) string {
	if err == nil {
		return StatementApplied
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && !strings.HasPrefix(pgErr.Code, "08") && !strings.HasPrefix(pgErr.Code, "57P") {
		return StatementFailed
	}
	return StatementUnknown
}
