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
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// Actions of a request. Each one but Finish is an operation with that name.
const (
	Expand        = "expand"
	ContinueSetup = "expand-continue"
	Rollback      = "expand-rollback"
	Redistribute  = "redistribute"
	Shrink        = "shrink"
	ContinueOn    = "shrink-continue"
	ResetShrink   = "shrink-cleanup"
)

// Request says what to do.
type Request struct {
	Action string        `json:"action"`
	Expand ExpandRequest `json:"expand"`
	// Target is the number of primaries after a shrink.
	Target int  `json:"target"`
	Move   Move `json:"move"`
}

// Move says how the tables get to their new segments.
type Move struct {
	Jobs int `json:"jobs"` // tables at a time
	// Until ends the run; the next one goes on. Zero for no limit.
	Until   time.Time `json:"until"`
	Analyze bool      `json:"analyze"`
	// Order is "smallest" or "largest". It only works for an expansion.
	Order string     `json:"order"`
	First []TableRef `json:"first"`
}

// Preview says what a request would do.
type Preview struct {
	operations.Preview
	// Segments are those that come or go.
	Segments []Segment `json:"segments"`
	Findings []Finding `json:"findings"`
	Space    []Space   `json:"space"`
}

const (
	maxJobs  = 96 // of gpexpand
	maxFirst = 1000
	// inputName is written to the directory of the operation.
	inputName = "segments"
	inputArg  = "{dir}/" + inputName
	timeForm  = "2006-01-02 15:04:05"
)

func (m *Move) check(now time.Time) error {
	switch {
	case m.Jobs < 1 || m.Jobs > maxJobs:
		return InvalidError(fmt.Sprintf("move 1 to %d tables at a time", maxJobs))
	case !m.Until.IsZero() && m.Until.Before(now.Add(time.Minute)):
		return InvalidError("the end must be at least one minute from now")
	case len(m.First) > maxFirst:
		return InvalidError(fmt.Sprintf("choose at most %d tables", maxFirst))
	}
	return nil
}

func (m *Move) args() []string {
	args := []string{"-n", strconv.Itoa(m.Jobs)}
	if m.Analyze {
		args = append(args, "-a")
	}
	if !m.Until.IsZero() {
		args = append(args, "-e", m.Until.Local().Format(timeForm))
	}
	return args
}

// params are for the hooks of an operation.
type params struct {
	Segments []Segment `json:"segments"` // that come or go
	Until    time.Time `json:"until"`
	Target   int       `json:"target"`
}

// Service previews and starts the operations.
type Service struct {
	ops       *operations.Service
	name      string // of the cluster, to confirm
	agentPort uint32
	// fixedHosts is set when the agent has a list of segments in its config.
	fixedHosts bool
	list       func() []operations.Operation
	connect    func(ctx context.Context) (database, error)
	run        runScript
	dial       func(ctx context.Context, host string, port uint32) error
	backups    func(ctx context.Context) (segments int, found bool, err error)
	now        func() time.Time
}

// NewService registers the operations. Call it before Resume of ops. backups
// returns the number of segments of the last good backup.
func NewService(cfg *config.Config, ops *operations.Service, backups func(ctx context.Context) (int, bool, error)) *Service {
	s := &Service{
		ops: ops, list: ops.List, name: cfg.ClusterID, agentPort: cfg.ListenPort, fixedHosts: cfg.CustomSegmentList != nil,
		connect: func(ctx context.Context) (database, error) { return connect(ctx, cfg.CoordinatorConnection) },
		run:     runOverSSH, dial: dial, backups: backups, now: time.Now,
	}
	for _, action := range []string{Expand, ContinueSetup, Rollback, Redistribute, Shrink, ContinueOn, ResetShrink} {
		ops.Register(operations.Kind{
			Name: action, Locks: []operations.Lock{operations.LockTopology, operations.LockBackup},
			Progress: s.progress, Check: s.check,
		})
	}
	return s
}

// Overview is what the page shows first.
type Overview struct {
	State
	Primaries int      `json:"primaries"`
	Mirrored  bool     `json:"mirrored"`
	Hosts     []string `json:"hosts"`
	// PrimaryDirs and MirrorDirs are the default places of new segments.
	PrimaryDirs []string `json:"primaryDirs"`
	MirrorDirs  []string `json:"mirrorDirs"`
	CanShrink   bool     `json:"canShrink"`
	// Busy says what keeps an operation from starting.
	Busy string `json:"busy"`
}

// Get reads the state of the cluster.
func (s *Service) Get(ctx context.Context) (Overview, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return Overview{}, err
	}
	defer db.Close()
	c, err := db.Cluster(ctx)
	if err != nil {
		return Overview{}, err
	}
	state, err := db.State(ctx)
	if err != nil {
		return Overview{}, err
	}
	busy := s.ops.Busy(Expand)
	if busy != "" && (state.Phase == PhaseSetupFailed || state.Phase == PhaseSetupHalf) {
		state.Phase = PhaseSetup // the records look the same as after a failure
	}
	old, mirrors := primaries(c.Segments), ofRole(c.Segments, "m")
	return Overview{
		State: state, Primaries: len(old), Mirrored: len(mirrors) > 0, Hosts: append([]string{}, segmentHosts(c.Segments)...),
		PrimaryDirs: append([]string{}, dirsOf(old)...), MirrorDirs: append([]string{}, dirsOf(mirrors)...),
		CanShrink: c.CanShrink, Busy: busy,
	}, nil
}

// Tables returns a page of the tables that are moved, and how many there are.
func (s *Service) Tables(ctx context.Context, status, search string, limit, offset int) ([]Table, int, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer db.Close()
	state, err := db.State(ctx)
	if err != nil || state.Progress == nil {
		return []Table{}, 0, err
	}
	return db.Progress(ctx, state.Utility, status, search, limit, offset)
}

// Preview says what the request would do. It changes nothing.
func (s *Service) Preview(ctx context.Context, r Request) (Preview, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return Preview{}, err
	}
	defer db.Close()
	p, _, err := s.plan(ctx, db, r)
	if busy := s.ops.Busy(Expand); err == nil && busy != "" {
		p.Blockers = append([]string{busy}, p.Blockers...)
	}
	return p, err
}

// Plan makes the preview again and returns the operation to start.
func (s *Service) Plan(ctx context.Context, r Request, hash, confirm string) (operations.Spec, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return operations.Spec{}, err
	}
	defer db.Close()
	p, plan, err := s.plan(ctx, db, r)
	if err != nil {
		return operations.Spec{}, err
	}
	if err = p.Check(hash, confirm); err != nil {
		return operations.Spec{}, err
	}
	if plan.before != nil {
		if err = plan.before(ctx); err != nil {
			return operations.Spec{}, err
		}
	}
	return plan.spec, nil
}

// Finish removes the records of a complete expansion.
func (s *Service) Finish(ctx context.Context) error {
	if !s.ops.Status(ctx).Enabled {
		return operations.ErrDisabled
	}
	if busy := s.ops.Busy(Expand); busy != "" {
		return operations.BusyError(busy)
	}
	db, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	state, err := db.State(ctx)
	if err != nil {
		return err
	}
	if state.Utility != "gpexpand" || state.Phase != PhaseComplete {
		return InvalidError("the expansion is not complete")
	}
	return db.DropRecords(ctx)
}

// plan is what a start needs besides the preview.
type plan struct {
	spec operations.Spec
	// before runs after the last check.
	before func(ctx context.Context) error
}

// draft is a preview that is being made.
type draft struct {
	Preview
	s      *Service
	db     database
	c      *cluster
	state  State
	params params
	found  findings
	space  spaces
}

func (d *draft) block(format string, args ...any) {
	d.Blockers = append(d.Blockers, fmt.Sprintf(format, args...))
}
func (d *draft) warn(format string, args ...any) {
	d.Warnings = append(d.Warnings, fmt.Sprintf(format, args...))
}
func (d *draft) change(format string, args ...any) {
	d.Changes = append(d.Changes, fmt.Sprintf(format, args...))
}

func (s *Service) plan(ctx context.Context, db database, r Request) (Preview, plan, error) {
	d := &draft{s: s, db: db}
	d.Changes, d.Commands, d.Warnings, d.Blockers = []string{}, []string{}, []string{}, []string{}
	d.Segments = []Segment{}
	var err error
	if d.c, err = db.Cluster(ctx); err != nil {
		return Preview{}, plan{}, err
	}
	if d.state, err = db.State(ctx); err != nil {
		return Preview{}, plan{}, err
	}
	var result plan
	switch r.Action {
	case Expand:
		result, err = d.expand(ctx, r.Expand)
	case ContinueSetup:
		result, err = d.continueSetup()
	case Rollback:
		result, err = d.rollback(ctx)
	case Redistribute:
		result, err = d.redistribute(ctx, r.Move)
	case Shrink, ContinueOn:
		result, err = d.shrink(ctx, r)
	case ResetShrink:
		result, err = d.resetShrink()
	default:
		err = InvalidError("unknown action")
	}
	if err != nil {
		return Preview{}, plan{}, err
	}
	d.space.check(&d.found)
	if d.found.errors() {
		d.block("The checks of the hosts found errors. Correct them first.")
	}
	d.Findings = append([]Finding{}, d.found...)
	d.Space = append([]Space{}, d.space...)
	for _, step := range result.spec.Steps {
		d.Commands = append(d.Commands, step.Command())
	}
	d.Files = result.spec.Files
	// Free space and load change all the time; the things to decide on do not.
	d.Hash = operations.Hash([]any{r, d.c.Segments, d.state.Phase, d.state.Step, d.Segments, d.Commands, d.Files, d.Blockers})
	d.params.Segments = d.Segments
	if result.spec.Params, err = json.Marshal(d.params); err != nil {
		return Preview{}, plan{}, err
	}
	return d.Preview, result, nil
}

// cluster name to type before something that cannot be undone.
func (d *draft) confirm() string {
	if d.s.name != "" && d.s.name != "unknown" {
		return d.s.name
	}
	return d.c.coordinator().Hostname
}

// expand adds segments. The tables stay where they are.
func (d *draft) expand(ctx context.Context, r ExpandRequest) (plan, error) {
	// The names of the directories do not depend on the ports.
	added, err := layout(d.c.Segments, r, nil)
	if err != nil {
		return plan{}, err
	}
	if d.state.Phase != PhaseNone {
		d.block("An earlier expansion or shrink is not finished. Finish it first.")
	}
	d.Blockers = append(d.Blockers, d.c.unhealthy()...)
	if len(d.c.Tablespaces) > 0 {
		d.block("The cluster has tablespaces of its own: %s. gpexpand of this version says that it succeeded, but leaves them broken on the new segments. "+
			"Move their tables to pg_default and drop the tablespaces, or expand with the help of an expert.", some(d.c.Tablespaces))
	}
	if d.c.Interconnect == "proxy" {
		d.block("gp_interconnect_type is proxy. The new segments need entries in gp_interconnect_proxy_addresses, which Command Center does not write.")
	}

	coordinator := d.c.coordinator().Hostname
	present := segmentHosts(d.c.Segments)[0]
	// All present hosts, to notice a new name for one of them.
	hosts := append(segmentHosts(d.c.Segments), coordinator)
	dirs := map[string][]string{coordinator: {d.c.coordinator().DataDir}}
	for _, segment := range added {
		hosts = append(hosts, segment.Hostname)
		dirs[segment.Hostname] = append(dirs[segment.Hostname], segment.DataDir)
	}
	slices.Sort(hosts)
	hosts = slices.Compact(hosts)
	facts, failed := d.s.probeHosts(ctx, d.c, hosts, dirs)
	d.found.unreachable(failed, d.c.Owner)
	used := map[string][]int{}
	for host, f := range facts {
		used[host] = f.Ports
	}
	if added, err = layout(d.c.Segments, r, used); err != nil {
		return plan{}, err
	}
	d.Segments = added
	for _, host := range r.NewHosts {
		if facts[host] != nil {
			checkNewHost(host, facts, coordinator, present, &d.found)
		}
	}
	if f := facts[coordinator]; f != nil {
		// A new segment starts as a copy of the coordinator. gpexpand first makes
		// one there, and a tar file of it, which it also sends to each host.
		data := f.DataKB << 10
		d.space.add(coordinator, d.c.coordinator().DataDir, 2*data, f)
		for _, segment := range added {
			if host := facts[segment.Hostname]; host != nil {
				checkPlace(segment, host, &d.found)
				d.space.add(segment.Hostname, segment.DataDir, data, host)
			}
		}
		for _, host := range hosts {
			if f := facts[host]; f != nil && len(dirs[host]) > 0 && host != coordinator {
				d.space.add(host, f.Home, data, f)
			}
		}
	}

	news := len(primaries(added))
	d.change("Add %d primary segments%s. The cluster grows from %d to %d primaries.", news, mirrorWord(added), len(primaries(d.c.Segments)), len(primaries(d.c.Segments))+news)
	d.change("Tables stay where they are. Moving them to the new segments is a second step, which you start later.")
	d.warn("Meanwhile nobody can create, change or drop tables. Queries and loads go on.")
	d.warn("Afterwards new tables use all segments. Until the old ones are moved, joins between old and new tables can be slower.")
	d.uneven(added)
	if len(ofRole(added, "m")) > 0 && len(segmentHosts(slices.Concat(d.c.Segments, added))) == 1 {
		d.warn("All segments are on one host, so the mirrors do not help when it fails.")
	}
	return plan{spec: operations.Spec{
		Title: fmt.Sprintf("Add %d segments", news), Target: some(segmentHosts(added)),
		Files: map[string]string{inputName: inputFile(added)},
		Steps: []operations.Step{{
			Title: "Create the new segments", Program: "gpexpand", Args: []string{"-i", inputArg},
			NoCancel: "Creating segments must not be interrupted. If it fails, you can roll back.",
		}},
	}}, nil
}

func mirrorWord(segments []Segment) string {
	if len(ofRole(segments, "m")) > 0 {
		return " and their mirrors"
	}
	return ""
}

// uneven warns when hosts have different numbers of primaries.
func (d *draft) uneven(added []Segment) {
	count := map[string]int{}
	for _, segment := range slices.Concat(primaries(d.c.Segments), primaries(added)) {
		count[segment.Hostname]++
	}
	least, most := slices.Min(slices.Collect(maps.Values(count))), slices.Max(slices.Collect(maps.Values(count)))
	if least != most {
		d.warn("The hosts will have different numbers of primaries (%d to %d). The host with the most sets the speed of a query.", least, most)
	}
}

func (d *draft) continueSetup() (plan, error) {
	if d.state.Phase != PhaseSetupHalf {
		return plan{}, InvalidError("there is no setup to go on with")
	}
	d.change("gpexpand does the rest of the setup again: it lists the tables to move and brings the new mirrors up.")
	d.warn("The new segments are part of the cluster already, so this cannot be rolled back.")
	d.Segments = append(d.Segments, parseInput(d.state.input)...)
	return plan{spec: operations.Spec{
		Title: "Go on with the setup of the new segments", Target: some(segmentHosts(d.Segments)),
		Steps: []operations.Step{{Title: "Finish the setup", Program: "gpexpand",
			NoCancel: "The setup must not be interrupted."}},
	}}, nil
}

func (d *draft) rollback(ctx context.Context) (plan, error) {
	if d.state.Phase != PhaseSetupFailed {
		return plan{}, InvalidError("there is no failed setup to roll back")
	}
	added := parseInput(d.state.input)
	d.Segments = append(d.Segments, added...)
	d.Confirm = d.confirm()
	d.change("The cluster stays as it was before: %d primaries.", len(primaries(d.c.Segments)))
	if d.state.built {
		if len(added) == 0 {
			d.block("The input file of the setup is gone, so gpexpand cannot tell which directories to remove.")
		} else if !d.s.started(added) {
			d.block("Command Center did not start this setup, so nobody checked that its directories were empty. " +
				"Look at them, then run gpexpand -r on the command line.")
		}
		d.change("gpexpand deletes the data directories of the %d new segments below, with all that is in them.", len(added))
		dirs := map[string][]string{}
		for _, segment := range added {
			dirs[segment.Hostname] = append(dirs[segment.Hostname], segment.DataDir)
			if slices.ContainsFunc(d.c.Segments, func(s Segment) bool { return s.Hostname == segment.Hostname && s.DataDir == segment.DataDir }) {
				d.block("%s on %s belongs to a segment of the cluster. Do not roll back.", segment.DataDir, segment.Hostname)
			}
		}
		facts, failed := d.s.probeHosts(ctx, d.c, slices.Sorted(maps.Keys(dirs)), dirs)
		d.found.unreachable(failed, d.c.Owner)
		for _, segment := range added {
			if f := facts[segment.Hostname]; f != nil && !d.s.started(added) {
				for _, dir := range f.Dirs {
					if dir.Path == segment.DataDir && dir.State == "used" {
						d.found.add("warning", segment.Hostname, segment.DataDir+" has files and will be deleted.",
							"Look at it before you roll back.")
					}
				}
			}
		}
	}
	return plan{spec: operations.Spec{
		Title: "Roll back the failed setup", Target: some(segmentHosts(added)),
		Steps: []operations.Step{{Title: "Roll back", Program: "gpexpand", Args: []string{"-r"},
			NoCancel: "The rollback must not be interrupted."}},
	}}, nil
}

// started says if Command Center added these segments. Then their directories
// were empty and belong to no other segment.
func (s *Service) started(added []Segment) bool {
	return slices.ContainsFunc(s.list(), func(op operations.Operation) bool {
		var p params
		return op.Kind == Expand && json.Unmarshal(op.Params, &p) == nil && inputFile(p.Segments) == inputFile(added)
	})
}

func (d *draft) movable() bool {
	return slices.Contains([]Phase{PhaseReady, PhaseStarted, PhaseStopped}, d.state.Phase)
}

// redistribute moves the tables to all segments.
func (d *draft) redistribute(ctx context.Context, m Move) (plan, error) {
	if err := m.check(d.s.now()); err != nil {
		return plan{}, err
	}
	if m.Order != "smallest" && m.Order != "largest" {
		return plan{}, InvalidError("the order is smallest or largest")
	}
	if d.state.Utility != "gpexpand" || !d.movable() || d.state.Progress == nil {
		return plan{}, InvalidError("there are no tables to move")
	}
	p := d.state.Progress
	d.change("Move %d tables (%s) to all %d segments. %d of %d are done.", p.Tables-p.TablesDone, size(p.Bytes-p.BytesDone),
		len(primaries(d.c.Segments)), p.TablesDone, p.Tables)
	d.moveWarnings(m)
	largest, err := d.db.Largest(ctx, "gpexpand", m.Jobs)
	if err != nil {
		return plan{}, err
	}
	var copies int64
	for _, bytes := range largest {
		copies += bytes
	}
	segments := len(primaries(d.c.Segments))
	d.spaceOnAll(ctx, copies/int64(segments), d.c.Segments)
	d.down()
	d.params.Until = m.Until
	return plan{
		spec: operations.Spec{
			Title: "Move tables to the new segments", Target: fmt.Sprintf("%d tables", p.Tables-p.TablesDone),
			Steps: []operations.Step{{Title: "Move the tables", Program: "gpexpand", Args: m.args()}},
		},
		before: func(ctx context.Context) error { return d.db.Prepare(ctx, m.Order, m.First, segments) },
	}, nil
}

func (d *draft) moveWarnings(m Move) {
	d.warn("Each table is locked while it moves. Queries that need it wait, also those that only read.")
	d.warn("A table that moves needs space for a second copy. Moving uses disks and network, so queries can be slower.")
	d.warn("Until all tables are moved, joins between moved and other tables can be slower.")
	if !m.Until.IsZero() {
		d.warn("At the end time, a table that is being moved starts again in the next run. Tables that moved already stay.")
	}
	if !m.Analyze {
		d.warn("The moved tables are not analyzed. Do it afterwards, or plans can be bad.")
	}
}

// down blocks while a segment is down: moving a table would fail.
func (d *draft) down() {
	for _, s := range d.c.Segments {
		if s.Status != "u" {
			d.block("The segment with content %d on %s is down. Recover it first.", s.Content, s.Hostname)
		}
	}
}

// spaceOnAll adds what each of the segments needs, primaries and mirrors.
func (d *draft) spaceOnAll(ctx context.Context, each int64, segments []Segment) {
	dirs := map[string][]string{}
	for _, s := range segments {
		if s.Content >= 0 {
			dirs[s.Hostname] = append(dirs[s.Hostname], s.DataDir)
		}
	}
	facts, failed := d.s.probeHosts(ctx, d.c, slices.Sorted(maps.Keys(dirs)), dirs)
	for host, text := range failed {
		d.found.add("warning", host, "The free space is not known: "+text, "")
	}
	for _, s := range segments {
		if s.Content >= 0 {
			d.space.add(s.Hostname, s.DataDir, each, facts[s.Hostname])
		}
	}
}

// shrink moves the tables to the first segments and removes the others.
func (d *draft) shrink(ctx context.Context, r Request) (plan, error) {
	if err := r.Move.check(d.s.now()); err != nil {
		return plan{}, err
	}
	old := len(primaries(d.c.Segments))
	goOn := r.Action == ContinueOn
	if goOn {
		if d.state.Utility != "gpshrink" || !d.movable() {
			return plan{}, InvalidError("there is no shrink to go on with")
		}
		gone := parseInput(d.state.input)
		if len(gone) == 0 {
			return plan{}, InvalidError("the input file of the shrink is gone; run gpshrink on the command line")
		}
		r.Target = old - len(primaries(gone))
		if r.Target < 1 || inputFile(gone) != inputFile(lastSegments(d.c.Segments, r.Target)) {
			return plan{}, InvalidError("the input file of the shrink does not match the last segments of the cluster; look at it and run gpshrink on the command line")
		}
	} else if d.state.Phase != PhaseNone {
		d.block("An earlier expansion or shrink is not finished. Finish it first.")
	}
	if r.Target < 1 || r.Target >= old {
		return plan{}, InvalidError(fmt.Sprintf("choose 1 to %d segments", old-1))
	}
	if !d.c.CanShrink {
		d.block("gpshrink of this Cloudberry version can lose data. It removes the segments even when some tables still have rows there, " +
			"for example when the time limit is over or when somebody created a table meanwhile. Update to a version in which gpshrink checks this.")
	}
	d.Blockers = append(d.Blockers, d.c.unhealthy()...)
	d.Segments = append(d.Segments, lastSegments(d.c.Segments, r.Target)...)
	d.Confirm = d.confirm()

	uses, err := d.db.Tables(ctx, r.Target, true)
	if err != nil {
		return plan{}, err
	}
	count, bytes, largest := 0, int64(0), []int64{}
	for _, use := range uses {
		count += use.Count
		bytes += use.Bytes
		largest = append(largest, use.Largest...)
		if use.Estimated {
			d.warn("Somebody has a lock on a table in %s, so the sizes there are from the last ANALYZE.", use.Database)
		}
		if len(use.Fixed) > 0 {
			d.block("gpshrink cannot move directory tables: %s in %s. Save their files and drop them first.", some(use.Fixed), use.Database)
		}
	}
	slices.SortFunc(largest, func(a, b int64) int { return int(min(1, max(-1, b-a))) })
	var copies int64
	for _, one := range largest[:min(r.Move.Jobs, len(largest))] {
		copies += one
	}
	stay := slices.DeleteFunc(slices.Clone(d.c.Segments), func(s Segment) bool { return s.Content >= r.Target })
	// What a segment gets, and the second copies meanwhile.
	d.spaceOnAll(ctx, (bytes*int64(old-r.Target)/int64(old)+copies)/int64(r.Target), stay)

	d.change("Move %d tables (%s) to the first %d of %d primaries.", count, size(bytes), r.Target, old)
	d.change("Then remove the segments below from the cluster and stop them.")
	var empty []string
	left := segmentHosts(stay)
	for _, host := range segmentHosts(d.c.Segments) {
		if !slices.Contains(left, host) {
			empty = append(empty, host)
		}
	}
	if len(empty) > 0 {
		d.change("No segments are left on: %s.", strings.Join(empty, ", "))
	} else {
		d.warn("Every host keeps some segments, so this frees no host. gpshrink can only remove the segments with the highest numbers.")
	}
	d.change("The data directories of the removed segments stay on their hosts. You can delete them later.")
	d.moveWarnings(r.Move)
	d.warn("This cannot be undone. To get the segments back, expand the cluster again. Make a backup first.")
	run := func(title string, args ...string) operations.Step {
		return operations.Step{Title: title, Program: "gpshrink", Args: append([]string{"-i", inputArg}, args...),
			NoCancel: "At the end gpshrink removes the segments, which must not be interrupted. Use an end time to do it in parts."}
	}
	var steps []operations.Step
	if !goOn {
		steps = append(steps, run("List the tables to move"))
	}
	steps = append(steps, run("Move the tables and remove the segments", r.Move.args()...))
	d.params.Until, d.params.Target = r.Move.Until, r.Target
	result := plan{spec: operations.Spec{
		Title: fmt.Sprintf("Shrink to %d segments", r.Target), Target: some(segmentHosts(d.Segments)),
		Files: map[string]string{inputName: inputFile(d.Segments)}, Steps: steps,
	}}
	if d.state.recorded {
		result.before = d.db.MarkStopped
	}
	return result, nil
}

// resetShrink removes the records of a shrink that is complete or never began.
func (d *draft) resetShrink() (plan, error) {
	if d.state.Utility != "gpshrink" || d.state.Phase != PhaseComplete && d.state.Phase != PhaseSetupFailed {
		return plan{}, InvalidError("there are no records of a shrink to remove")
	}
	d.change("Remove the progress records of gpshrink (the schema gpshrink and its status file). Your tables stay as they are.")
	return plan{spec: operations.Spec{
		Title: "Remove the records of the shrink", Target: path.Base(d.c.coordinator().DataDir),
		Steps: []operations.Step{{Title: "Clean up", Program: "gpshrink", Args: []string{"-c"},
			NoCancel: "This only takes a moment."}},
	}}, nil
}
