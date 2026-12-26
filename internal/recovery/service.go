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

package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// The kinds of operations. They are in the state files, so keep the names.
const (
	kindRecover   = "segment-recovery"
	kindRebalance = "segment-rebalance"
	kindStandby   = "standby-coordinator"
)

// Actions of a Request.
const (
	ActionRecover       = "recover"
	ActionRebalance     = "rebalance"
	ActionStandbyStart  = "standby-start"
	ActionStandbyCreate = "standby-create"
)

// Ways to recover a segment.
const (
	ModeIncremental  = "incremental"
	ModeDifferential = "differential"
	ModeFull         = "full"
)

// Request says what a user wants to do.
type Request struct {
	Action string `json:"action"`
	// DBIDs are the failed segments to recover.
	DBIDs []int  `json:"dbids,omitempty"`
	Mode  string `json:"mode,omitempty"`
	// NewHosts maps each failed host to the one that takes its segments. Empty
	// means that the segments stay where they are.
	NewHosts map[string]string `json:"newHosts,omitempty"`

	StandbyHost    string `json:"standbyHost,omitempty"`
	StandbyPort    int    `json:"standbyPort,omitempty"`
	StandbyDataDir string `json:"standbyDataDir,omitempty"`
}

// Kind returns the kind of operation that does it, or "".
func (r Request) Kind() string {
	switch r.Action {
	case ActionRecover:
		return kindRecover
	case ActionRebalance:
		return kindRebalance
	case ActionStandbyStart, ActionStandbyCreate:
		return kindStandby
	}
	return ""
}

// Preview says what would happen now.
type Preview struct {
	operations.Preview
	// Differential is set when gprecoverseg can do a differential recovery.
	Differential bool `json:"differential"`
	// Segments are the rows that the action changes.
	Segments []SegmentPlan `json:"segments"`
	// Sessions are the ones that the action can interrupt.
	Sessions []Session `json:"sessions"`
}

// SegmentPlan is what happens to a segment.
type SegmentPlan struct {
	Segment
	// Peer has the data.
	Peer string `json:"peer"`
	// NewHost and NewPort are set when it moves.
	NewHost string `json:"newHost"`
	NewPort int    `json:"newPort"`
	// Bytes is the size of its databases; nil when it is not known. An
	// incremental recovery copies less.
	Bytes *int64 `json:"bytes"`
	// Problem says why it cannot be done.
	Problem string `json:"problem"`
}

// runner is the part of operations.Service that a preview needs.
type runner interface {
	Home(ctx context.Context) (string, error)
	Busy(kind string) string
}

// Service makes the previews and checks the results.
type Service struct {
	runner runner

	// The functions below talk to the outside; tests replace them.
	connect func(ctx context.Context) (database, error)
	inspect func(ctx context.Context, host, home string, directories []string) hostReport
	help    func(home string) string
	// settle is how long a check waits until the cluster is stable.
	settle, interval time.Duration
}

// NewService creates a Service for the coordinator behind pg and registers its
// kinds of operations.
func NewService(pg config.PGConfig, ops *operations.Service) *Service {
	s := &Service{
		runner:  ops,
		connect: func(ctx context.Context) (database, error) { return connect(ctx, pg) },
		inspect: inspect,
		help: func(home string) string {
			data, _ := os.ReadFile(filepath.Join(home, "docs", "cli_help", "gprecoverseg_help"))
			return string(data)
		},
		settle: 30 * time.Second, interval: 2 * time.Second,
	}
	locks := []operations.Lock{operations.LockTopology}
	ops.Register(operations.Kind{Name: kindRecover, Locks: locks, Progress: s.recoverProgress, Check: s.checkRecover})
	ops.Register(operations.Kind{Name: kindRebalance, Locks: locks, Progress: s.rebalanceProgress, Check: s.checkRebalance})
	ops.Register(operations.Kind{Name: kindStandby, Locks: locks, Check: s.checkStandby})
	return s
}

// params are kept with an operation for its hooks.
type params struct {
	Action   string    `json:"action"`
	Mode     string    `json:"mode,omitempty"`
	Segments []Segment `json:"segments,omitempty"`
	Host     string    `json:"host,omitempty"`
	Port     int       `json:"port,omitempty"`
}

// Prepare says what the request would do, and how. A start calls it again and
// compares the hash.
func (s *Service) Prepare(ctx context.Context, req Request) (Preview, operations.Spec, error) {
	kind := req.Kind()
	if kind == "" {
		return Preview{}, operations.Spec{}, operations.InvalidError("There is no such action.")
	}
	home, err := s.runner.Home(ctx)
	if err != nil {
		return Preview{}, operations.Spec{}, err
	}
	db, err := s.connect(ctx)
	if err != nil {
		return Preview{}, operations.Spec{}, err
	}
	defer db.Close()
	segments, err := db.Segments(ctx)
	if err != nil {
		return Preview{}, operations.Spec{}, err
	}
	p := &plan{Service: s, db: db, home: home, layout: segments, req: req}
	p.preview.Segments, p.preview.Sessions = []SegmentPlan{}, []Session{}
	p.params.Action = req.Action
	if busy := s.runner.Busy(kind); busy != "" {
		p.block(busy)
	}
	switch req.Action {
	case ActionRecover:
		err = p.recover(ctx)
	case ActionRebalance:
		err = p.rebalance(ctx)
	case ActionStandbyStart:
		err = p.startStandby(ctx)
	case ActionStandbyCreate:
		err = p.createStandby(ctx)
	}
	if err != nil {
		return Preview{}, operations.Spec{}, err
	}
	return p.finish()
}

// plan is a preview in the making.
type plan struct {
	*Service
	layout
	db      database
	home    string
	req     Request
	preview Preview
	spec    operations.Spec
	params  params
}

func (p *plan) block(text string)  { p.preview.Blockers = append(p.preview.Blockers, text) }
func (p *plan) warn(text string)   { p.preview.Warnings = append(p.preview.Warnings, text) }
func (p *plan) change(text string) { p.preview.Changes = append(p.preview.Changes, text) }

func (p *plan) finish() (Preview, operations.Spec, error) {
	p.preview.Commands = []string{}
	for _, step := range p.spec.Steps {
		p.preview.Commands = append(p.preview.Commands, step.Command())
	}
	p.preview.Files = p.spec.Files
	var err error
	if p.spec.Params, err = json.Marshal(p.params); err != nil {
		return Preview{}, operations.Spec{}, err
	}
	// Sizes, sessions and other operations change all the time; they are not
	// what the user decided on.
	segments := make([]SegmentPlan, len(p.preview.Segments))
	for i, segment := range p.preview.Segments {
		segment.Bytes = nil
		segments[i] = segment
	}
	p.preview.Hash = operations.Hash([]any{p.req, p.spec.Target, p.preview.Changes, p.preview.Commands, p.preview.Files, p.preview.Confirm, segments})
	return p.preview, p.spec, nil
}

// unreachable returns a text for the hosts that do not answer.
func unreachable(reports map[string]hostReport, hosts []string) []string {
	var problems []string
	for _, host := range hosts {
		if report := reports[host]; report.Error != "" {
			problems = append(problems, host+" does not answer over SSH: "+report.Error)
		}
	}
	return problems
}

// The utilities put these values into shell commands without quoting them.
var (
	safeHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	safeDir  = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

func checkHost(host string) error {
	if !safeHost.MatchString(host) {
		return operations.InvalidError("The name of the new host may have only letters, digits, dots, dashes, underscores and colons.")
	}
	return nil
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
