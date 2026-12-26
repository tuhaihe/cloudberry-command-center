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

package resize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/cloudberry-command-center/internal/operations"
)

// setupSteps are the parts of the setup in words, in their order.
var setupSteps = []struct{ step, text string }{
	{"UNINITIALIZED", "Starting"},
	{"EXPANSION_PREPARE_STARTED", "Preparing"},
	{"BUILD_SEGMENT_TEMPLATE_STARTED", "Copying the coordinator as a template"},
	{"BUILD_SEGMENT_TEMPLATE_DONE", "Copying the coordinator as a template"},
	{"BUILD_SEGMENTS_STARTED", "Creating the segments on their hosts"},
	{"BUILD_SEGMENTS_DONE", "Starting the new segments"},
	{"UPDATE_CATALOG_STARTED", "Adding the segments to the catalog"},
	{"UPDATE_CATALOG_DONE", "Listing the tables"},
	{"SETUP_EXPANSION_SCHEMA_STARTED", "Listing the tables"},
	{"SETUP_EXPANSION_SCHEMA_DONE", "Listing the tables"},
	{"PREPARE_EXPANSION_SCHEMA_STARTED", "Listing the tables"},
	{"PREPARE_EXPANSION_SCHEMA_DONE", "Bringing the mirrors up"},
	{"EXPANSION_PREPARE_DONE", "Bringing the mirrors up"},
}

// progress shows how far a running operation is.
func (s *Service) progress(ctx context.Context, op operations.Operation, _ []string) []operations.Item {
	if op.Kind == Rollback || op.Kind == ResetShrink {
		return nil
	}
	db, err := s.connect(ctx)
	if err != nil {
		return nil
	}
	defer db.Close()
	state, err := db.State(ctx)
	if err != nil {
		return nil
	}
	return state.items(op.Kind)
}

func (s State) items(kind string) []operations.Item {
	if kind == Expand || kind == ContinueSetup {
		if s.Phase == PhaseReady {
			done := 100.0
			return []operations.Item{{Name: "New segments", State: "Done", Percent: &done}}
		}
		i := slices.IndexFunc(setupSteps, func(one struct{ step, text string }) bool { return one.step == s.Step })
		if i < 0 {
			return nil
		}
		percent := 100 * float64(i) / float64(len(setupSteps))
		return []operations.Item{{Name: "New segments", State: setupSteps[i].text, Percent: &percent}}
	}
	p := s.Progress
	if p == nil || p.Tables == 0 {
		return nil
	}
	tables, bytes := 100*float64(p.TablesDone)/float64(p.Tables), p.percent()
	moving, detail := "", ""
	if p.Running > 0 {
		moving = fmt.Sprintf("%d moving now", p.Running)
	}
	if p.RemainingSeconds != nil {
		left := time.Duration(*p.RemainingSeconds) * time.Second
		detail = fmt.Sprintf("Estimate: %s left", left.Round(time.Second))
		if left > time.Hour {
			detail = fmt.Sprintf("Estimate: %.1f hours left", left.Hours())
		}
	}
	return []operations.Item{
		{Name: "Tables", State: fmt.Sprintf("%d of %d", p.TablesDone, p.Tables), Percent: &tables, Detail: moving},
		{Name: "Data", State: fmt.Sprintf("%s of %s", size(p.BytesDone), size(p.Bytes)), Percent: &bytes, Detail: detail},
	}
}

const seeOutput = "See the output below for the reason."

// check looks at the cluster after an operation. The exit code of the utilities
// is 0 in many cases in which they did not do everything.
func (s *Service) check(ctx context.Context, op operations.Operation) (operations.Result, error) {
	var p params
	if err := json.Unmarshal(op.Params, &p); err != nil {
		return operations.Result{}, err
	}
	db, err := s.connect(ctx)
	if err != nil {
		return operations.Result{}, err
	}
	defer db.Close()
	c, err := db.Cluster(ctx)
	if err != nil {
		return operations.Result{}, err
	}
	state, err := db.State(ctx)
	if err != nil {
		return operations.Result{}, err
	}
	stopped := op.State == operations.StateCanceled || op.State == operations.StateSucceeded && endedAfter(op, p.Until)
	switch op.Kind {
	case Expand, ContinueSetup:
		return afterSetup(c, state, p), nil
	case Rollback:
		return afterRollback(state), nil
	case Redistribute:
		return afterMove(state, stopped), nil
	case Shrink, ContinueOn:
		result := afterShrink(c, state, p, stopped)
		if len(primaries(c.Segments)) == p.Target {
			result = stillRunning(result, s.answering(ctx, p.Segments), op.State == operations.StateSucceeded)
		}
		return result, nil
	case ResetShrink:
		if state.Utility == "gpshrink" {
			return operations.Result{Message: "The records of gpshrink are still there. " + seeOutput}, nil
		}
		return operations.Result{OK: true, Message: "The records are removed."}, nil
	}
	return operations.Result{}, fmt.Errorf("unknown operation %q", op.Kind)
}

// endedAfter says if the last step was still running at the end time.
func endedAfter(op operations.Operation, until time.Time) bool {
	if until.IsZero() || len(op.Steps) == 0 {
		return false
	}
	finished := op.Steps[len(op.Steps)-1].Finished
	return finished != nil && !finished.Before(until)
}

func afterSetup(c *cluster, state State, p params) operations.Result {
	switch state.Phase {
	case PhaseNone:
		return operations.Result{Message: "gpexpand ended before it changed anything. " + seeOutput}
	case PhaseSetupFailed:
		return operations.Result{Message: "The setup failed. The cluster runs with its old segments. " + seeOutput,
			NextSteps: []string{"Roll back, correct the problem, and expand again."}}
	case PhaseSetupHalf:
		return operations.Result{Message: "The new segments are part of the cluster, but the rest of the setup failed. " + seeOutput,
			NextSteps: []string{"Go on with the setup. It cannot be rolled back any more."}}
	case PhaseUnknown:
		return operations.Result{Message: state.Problem, NextSteps: []string{"Look at the output and at the schema gpexpand."}}
	}
	result := operations.Result{OK: true, Message: "The new segments run.",
		NextSteps: []string{"Move the tables to the new segments. New rows of old tables still go to the old segments."}}
	mirrorsDown := false
	for _, segment := range p.Segments {
		i := slices.IndexFunc(c.Segments, func(s Segment) bool {
			return s.Content == segment.Content && s.PreferredRole == segment.PreferredRole
		})
		switch {
		case i < 0:
			return operations.Result{Message: fmt.Sprintf("The segment with content %d is not in the catalog.", segment.Content)}
		case c.Segments[i].Status != "u" && segment.PreferredRole == "p":
			return operations.Result{Message: fmt.Sprintf("The new segment with content %d on %s is down.", segment.Content, segment.Hostname),
				NextSteps: []string{"Look at its log and recover it before you move tables."}}
		case c.Segments[i].Status != "u":
			mirrorsDown = true
		}
	}
	if mirrorsDown {
		result.Message = "The new segments run, but not all of their mirrors do."
		result.NextSteps = append([]string{"Recover the mirrors before you move tables."}, result.NextSteps...)
	}
	return result
}

func afterRollback(state State) operations.Result {
	if state.Phase != PhaseNone {
		return operations.Result{Message: "The rollback is not complete. " + seeOutput}
	}
	return operations.Result{OK: true, Message: "The cluster is as it was before.",
		NextSteps: []string{"Before you expand again, wait a minute: servers that were started in the deleted directories stop by themselves."}}
}

func afterMove(state State, stopped bool) operations.Result {
	p := state.Progress
	if p == nil {
		return operations.Result{Message: "The progress of gpexpand is not known. " + state.Problem}
	}
	left := p.Tables - p.TablesDone
	switch {
	case state.Phase == PhaseComplete:
		return operations.Result{OK: true, Message: "All tables are on all segments.",
			NextSteps: []string{"Look at the checks below, then finish the expansion to remove its records.", "Make a new full backup."}}
	case stopped:
		return operations.Result{OK: true, Message: fmt.Sprintf("Stopped as asked. %d of %d tables are left.", left, p.Tables),
			NextSteps: []string{"Go on when it suits. All tables can be used meanwhile."}}
	}
	return operations.Result{Message: fmt.Sprintf("%d of %d tables were not moved. %s", left, p.Tables, seeOutput),
		NextSteps: []string{"Correct the problem and go on. Tables that moved already are left alone."}}
}

func afterShrink(c *cluster, state State, p params, stopped bool) operations.Result {
	now := len(primaries(c.Segments))
	switch {
	case now == p.Target && state.Phase == PhaseComplete:
		return operations.Result{OK: true, Message: fmt.Sprintf("The cluster has %d segments.", now),
			NextSteps: []string{"Look at the checks below. They list the data directories that you can delete.", "Remove the records of the shrink.", "Make a new full backup."}}
	case now == p.Target:
		return operations.Result{Message: "The segments are removed, but gpshrink did not end properly. " + seeOutput,
			NextSteps: []string{"Check that the removed segments do not run any more."}}
	case state.Phase == PhaseSetupFailed:
		return operations.Result{Message: "The setup failed. No table was moved. " + seeOutput,
			NextSteps: []string{"Remove the records of the shrink and start again."}}
	case state.Phase == PhaseUnknown:
		return operations.Result{Message: state.Problem + " " + seeOutput, NextSteps: []string{"Ask for help before you start anything else."}}
	case state.Phase == PhaseNone:
		return operations.Result{Message: "gpshrink ended before it changed anything. " + seeOutput}
	case stopped && (state.Phase == PhaseStopped || state.Phase == PhaseReady):
		return operations.Result{OK: true, Message: "Stopped at the end time. All segments are still there.",
			NextSteps: []string{"Go on when it suits. All tables can be used meanwhile."}}
	}
	if state.Phase == PhaseReady {
		return operations.Result{Message: "The setup is done, but no table was moved. " + seeOutput, NextSteps: []string{"Go on with the shrink."}}
	}
	return operations.Result{Message: "Not all tables could be moved, so all segments are still there. " + seeOutput,
		NextSteps: []string{"Correct the problem and go on. If the output names tables that are new, shrink them with the command that it shows."}}
}

// stillRunning corrects the result of a shrink: gpshrink stops the servers after
// it wrote that it is complete.
func stillRunning(result operations.Result, running []string, ended bool) operations.Result {
	if ended && len(running) == 0 {
		return result
	}
	next := "Check on their hosts that no server of the removed segments runs before you delete a data directory."
	if len(running) > 0 {
		next = "Stop these servers with pg_ctl before you delete a data directory: " + some(running) + "."
	}
	return operations.Result{Message: "The segments left the cluster, but gpshrink did not stop all of their servers. " + seeOutput, NextSteps: []string{next}}
}

// answering returns the segments whose port accepts connections.
func (s *Service) answering(ctx context.Context, segments []Segment) []string {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var found []string
	for _, segment := range segments {
		wg.Go(func() {
			if s.dial(ctx, segment.Address, uint32(segment.Port)) == nil { //nolint:gosec // a port
				mu.Lock()
				defer mu.Unlock()
				found = append(found, segment.Hostname+":"+segment.DataDir)
			}
		})
	}
	wg.Wait()
	slices.Sort(found)
	return found
}

// Check is one thing to look at after the size of the cluster changed.
type Check struct {
	Title string `json:"title"`
	State string `json:"state"` // "ok", "warning", "unknown" or "info"
	Text  string `json:"text"`
}

func dial(ctx context.Context, host string, port uint32) error {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		return err
	}
	return conn.Close()
}

// Checks looks at everything that depends on the segments.
func (s *Service) Checks(ctx context.Context) ([]Check, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	c, err := db.Cluster(ctx)
	if err != nil {
		return nil, err
	}
	state, err := db.State(ctx)
	if err != nil {
		return nil, err
	}
	checks := []Check{}
	add := func(title, state, text string) { checks = append(checks, Check{title, state, text}) }
	if problems := c.unhealthy(); len(problems) > 0 {
		for _, problem := range problems {
			add("Segments", "warning", problem)
		}
	} else {
		add("Segments", "ok", "All segments run in their preferred role, and the mirrors are in sync.")
	}
	switch {
	case c.Streaming:
		add("Standby coordinator", "ok", "It receives all changes.")
	case slices.ContainsFunc(c.Segments, func(s Segment) bool { return s.Content == -1 && s.Role == "m" }):
		add("Standby coordinator", "warning", "It does not receive changes now. Look at the Replication tab.")
	default:
		add("Standby coordinator", "warning", "The cluster has none, so the coordinator is a single point of failure.")
	}
	tables := s.tableChecks(ctx, db, len(primaries(c.Segments)))
	if p := state.Progress; p != nil && p.TablesDone < p.Tables && state.Utility == "gpexpand" {
		// The catalog says that prepared partitions are on all segments already.
		tables[0] = Check{"Tables", "warning", fmt.Sprintf("%d of %d tables still have to move to the new segments.", p.Tables-p.TablesDone, p.Tables)}
	}
	checks = append(checks, tables...)
	checks = append(checks, s.agentCheck(ctx, segmentHosts(c.Segments)), s.backupCheck(ctx, len(primaries(c.Segments))))
	switch {
	case state.Phase == PhaseComplete:
		add("Records of the utility", "warning", "The schema "+state.Utility+" is still in the database postgres. Remove it with the button above.")
	case state.Phase != PhaseNone:
		add("Records of the utility", "warning", "An expansion or a shrink is not finished.")
	}
	if left := s.leftovers(c); len(left) > 0 {
		add("Data directories", "warning", "These belonged to segments that a shrink removed. Command Center does not delete them, and does not know whether you did: "+strings.Join(left, ", ")+".")
	}
	add("Client access", "info", "New segments get their pg_hba.conf from the coordinator. If you changed the file of single segments by hand, do it for the new ones too.")
	add("Memory settings", "info", "With more or fewer segments on a host, each one gets another share of the memory. Look at the Config Advisor.")
	return checks, nil
}

func (s *Service) tableChecks(ctx context.Context, db database, segments int) []Check {
	uses, err := db.Tables(ctx, segments, false)
	if err != nil {
		return []Check{{"Tables", "unknown", err.Error()}}
	}
	var other, bare []string
	for _, use := range uses {
		if use.Count > 0 {
			other = append(other, fmt.Sprintf("%d in %s", use.Count, use.Database))
		}
		if use.NoStats > 0 {
			bare = append(bare, fmt.Sprintf("%d in %s", use.NoStats, use.Database))
		}
	}
	tables := Check{"Tables", "ok", "All tables are on all segments."}
	if len(other) > 0 {
		tables = Check{"Tables", "warning", "Some tables are not on all segments: " + some(other) + ". Move them, or ALTER TABLE … EXPAND TABLE."}
	}
	statistics := Check{"Statistics", "ok", "All tables with rows have statistics."}
	if len(bare) > 0 {
		statistics = Check{"Statistics", "warning", "Some tables have rows but no statistics: " + some(bare) + ". Run ANALYZE or analyzedb."}
	}
	return []Check{tables, statistics}
}

func (s *Service) agentCheck(ctx context.Context, hosts []string) Check {
	if s.fixedHosts {
		return Check{"Command Center agents", "warning", "The configuration has a custom_segment_list. Change it to the present segments and restart Command Center."}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var silent []string
	for _, host := range hosts {
		wg.Go(func() {
			if s.dial(ctx, host, s.agentPort) != nil {
				mu.Lock()
				silent = append(silent, host)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(silent) > 0 {
		slices.Sort(silent)
		return Check{"Command Center agents", "warning", fmt.Sprintf("No agent answers on port %d of %s. Install it there with the configuration of another segment host. "+
			"Command Center finds the hosts in the catalog by itself.", s.agentPort, some(silent))}
	}
	return Check{"Command Center agents", "ok", "The agents on all segment hosts answer."}
}

func (s *Service) backupCheck(ctx context.Context, segments int) Check {
	count, found, err := 0, false, errors.New("the backup history is not available")
	if s.backups != nil {
		count, found, err = s.backups(ctx)
	}
	switch {
	case err != nil:
		return Check{"Backups", "unknown", err.Error()}
	case !found:
		return Check{"Backups", "warning", "There is no successful backup in the history of gpbackup."}
	case count != segments:
		return Check{"Backups", "warning", fmt.Sprintf("The last backup is from %d segments, now there are %d. Make a new full backup. To restore an older one, use gprestore --resize-cluster.", count, segments)}
	}
	return Check{"Backups", "ok", fmt.Sprintf("The last backup is from %d segments, as now.", count)}
}

// leftovers are the directories of removed segments that no segment uses now.
func (s *Service) leftovers(c *cluster) []string {
	left := []string{}
	for _, op := range s.list() {
		var p params
		if op.Kind != Shrink && op.Kind != ContinueOn || op.State != operations.StateSucceeded || json.Unmarshal(op.Params, &p) != nil {
			continue
		}
		if len(primaries(c.Segments)) > p.Target {
			continue // it stopped before the end, or the cluster grew since
		}
		for _, old := range p.Segments {
			name := old.Hostname + ":" + old.DataDir
			if !slices.Contains(left, name) && !slices.ContainsFunc(c.Segments, func(s Segment) bool { return s.Hostname == old.Hostname && s.DataDir == old.DataDir }) {
				left = append(left, name)
			}
		}
	}
	return left
}
