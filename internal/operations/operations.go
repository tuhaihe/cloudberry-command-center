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

// Package operations runs the utilities of the cluster, such as gprecoverseg,
// for the UI. A utility runs under a supervisor process of its own, so it goes
// on when Command Center restarts, and its exit code is not lost.
package operations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Lock is a part of the cluster that only one operation may change at a time.
type Lock string

const (
	// LockTopology is for recovery, rebalance, standby, expand and shrink.
	LockTopology Lock = "topology"
	// LockBackup is for backup and restore, and for expand and shrink too.
	LockBackup Lock = "backup"
)

// programs are the utilities that may run, with the lock that each one needs. A
// utility that somebody started by hand holds the lock too.
var programs = map[string]Lock{
	"gpactivatestandby": LockTopology,
	"gpaddmirrors":      LockTopology,
	"gpexpand":          LockTopology,
	"gpinitstandby":     LockTopology,
	"gpmovemirrors":     LockTopology,
	"gprecoverseg":      LockTopology,
	"gpshrink":          LockTopology,
	"gpstart":           LockTopology,
	"gpstop":            LockTopology,
	"gpbackup":          LockBackup,
	"gprestore":         LockBackup,
	"gpbackman":         LockBackup,
}

// State of an operation or a step.
type State string

const (
	StatePending   State = "pending" // only a step
	StateRunning   State = "running"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
	// StateInterrupted means that nobody knows how it ended.
	StateInterrupted State = "interrupted"
)

// Kind is a type of operation. It is registered at each start, so that the
// hooks of an operation are found again after a restart.
type Kind struct {
	Name  string
	Locks []Lock
	// Progress turns the latest progress lines (see Step.Progress) into items.
	// Optional; it runs every few seconds.
	Progress func(ctx context.Context, op Operation, lines []string) []Item
	// Check looks at the cluster after the end, whatever the end was: op.State
	// says what the exit codes tell. An error means that it could not check. It
	// is tried again for some minutes; then the result is unknown.
	Check func(ctx context.Context, op Operation) (Result, error)
}

// Result is what Kind.Check found.
type Result struct {
	// OK is needed for success, besides the exit codes.
	OK        bool
	Message   string
	NextSteps []string
}

// Item is one part of an operation, for example a segment.
type Item struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail"`
	// Percent is nil when it is not known.
	Percent *float64 `json:"percent"`
}

// Spec says what to run.
type Spec struct {
	Title  string
	Target string
	Reason string
	// User started it; empty for Command Center itself.
	User     string
	ClientIP string
	Steps    []Step
	// Files are written to the directory of the operation. Steps name them as
	// "{dir}/name".
	Files map[string]string
	// Params are for the hooks of the kind. They must not have secrets.
	Params json.RawMessage
}

// Step is one run of a utility.
type Step struct {
	Title   string
	Program string
	// Args never go through a shell. Check values of users with CheckValue.
	Args []string
	// NoCancel says why the step cannot be stopped. Otherwise it gets SIGTERM.
	NoCancel string
	// Progress is a regular expression for progress lines. They are not in the
	// log. The latest one for each value of the first group is kept.
	Progress string
	// ContinueOnError runs the next step even if this one fails.
	ContinueOnError bool
}

// Operation is a run of a Spec.
type Operation struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Title    string          `json:"title"`
	Target   string          `json:"target"`
	Reason   string          `json:"reason"`
	User     string          `json:"user"`
	State    State           `json:"state"`
	Started  time.Time       `json:"started"`
	Finished *time.Time      `json:"finished"`
	Steps    []StepRun       `json:"steps"`
	Items    []Item          `json:"items"`
	Params   json.RawMessage `json:"-"`
	// Checking is set between the end of the last step and the result.
	Checking   bool     `json:"checking"`
	Message    string   `json:"message"`
	NextSteps  []string `json:"nextSteps"`
	CanceledBy string   `json:"canceledBy"`
}

// StepRun is the progress of a Step.
type StepRun struct {
	Title    string     `json:"title"`
	Command  string     `json:"command"`
	NoCancel string     `json:"noCancel"`
	State    State      `json:"state"`
	ExitCode *int       `json:"exitCode"`
	Error    string     `json:"error"`
	Started  *time.Time `json:"started"`
	Finished *time.Time `json:"finished"`
}

// Preview says what an operation would do. A feature may embed it.
type Preview struct {
	Changes  []string          `json:"changes"`
	Commands []string          `json:"commands"`
	Files    map[string]string `json:"files"`
	Warnings []string          `json:"warnings"`
	// Blockers are the reasons why it cannot start.
	Blockers []string `json:"blockers"`
	// Confirm is a name that the user has to type.
	Confirm string `json:"confirm"`
	// Hash names this preview when the operation starts.
	Hash string `json:"hash"`
}

// Check refuses a start that is not the one of the preview. p is a new preview,
// made in the build function of Service.Start.
func (p Preview) Check(hash, confirm string) error {
	switch {
	case p.Hash != hash:
		return ErrChanged
	case len(p.Blockers) > 0:
		return InvalidError(p.Blockers[0])
	case p.Confirm != confirm:
		return InvalidError(fmt.Sprintf("type %q to confirm", p.Confirm))
	}
	return nil
}

var (
	// ErrDisabled is returned for every start while operations are off.
	ErrDisabled = errors.New("cluster operations are off; set cluster_operations.enabled in the config file to turn them on")
	// ErrChanged means that the situation is not the one of the preview.
	ErrChanged = errors.New("the cluster changed since the preview; check the new preview and start again")
	// ErrNotFound is returned for an unknown operation.
	ErrNotFound = errors.New("there is no such operation")
)

// InvalidError says why a request is refused. Nothing was started.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

// UnavailableError says why operations cannot run here.
type UnavailableError string

func (e UnavailableError) Error() string { return string(e) }

// BusyError says what holds the lock.
type BusyError string

func (e BusyError) Error() string { return string(e) }

// CheckValue refuses a value of a user that a utility could take for something
// else, such as an option.
func CheckValue(name, value string) error {
	switch {
	case value == "":
		return InvalidError(name + " is required")
	case strings.HasPrefix(value, "-"):
		return InvalidError(name + " must not start with a dash")
	case strings.Contains(value, dirPlaceholder), strings.ContainsFunc(value, unicode.IsControl):
		return InvalidError(name + " has characters that are not allowed")
	}
	return nil
}

// Hash is for Preview.Hash. Include everything that the user decided on.
func Hash(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err) // a programming error, such as a channel in a struct
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Command shows a step as a line for a shell.
func (s Step) Command() string {
	words := []string{s.Program}
	for _, arg := range s.Args {
		if arg == "" || strings.ContainsFunc(arg, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_./:,=@%+{}", r)
		}) {
			arg = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
		words = append(words, arg)
	}
	return Redact(strings.Join(words, " "))
}

func (s Step) validate() error {
	if _, ok := programs[s.Program]; !ok {
		return fmt.Errorf("%q is not a utility that Command Center may run", s.Program)
	}
	for _, arg := range s.Args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("an argument has a null character")
		}
	}
	return nil
}
