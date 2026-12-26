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

package operations

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// Service starts operations and knows all of them.
type Service struct {
	cfg   config.ClusterOperationsConfig
	log   *zap.SugaredLogger
	audit func(audit.Entry) error
	kinds map[string]Kind

	// The functions below talk to the outside; tests replace them.
	locate         func(ctx context.Context) (cluster, error)
	runningUtility func(locks []Lock) string
	supervisor     func(dir string) *exec.Cmd
	// How often a running operation is looked at, and how a check that fails is
	// repeated.
	interval, checkInterval, checkTime time.Duration

	// starting is held while an operation starts, so there is only one at a time.
	starting sync.Mutex

	mu      sync.Mutex // guards the fields below
	ctx     context.Context
	records []*record // the oldest first
	loadErr error
	status  Status
	checked time.Time
}

// NewService creates a Service. Register the kinds, then call Resume.
func NewService(cfg config.ClusterOperationsConfig, pg config.PGConfig, log *zap.SugaredLogger, audit func(audit.Entry) error) *Service {
	return &Service{
		cfg: cfg, log: log, audit: audit, kinds: map[string]Kind{},
		locate:         func(ctx context.Context) (cluster, error) { return locate(ctx, pg) },
		runningUtility: func(locks []Lock) string { return runningUtility("/proc", locks) },
		supervisor: func(dir string) *exec.Cmd {
			executable := "/proc/self/exe" // works after an upgrade replaced the file
			if _, err := os.Stat(executable); err != nil {
				executable, _ = os.Executable()
			}
			return exec.Command(executable, SupervisorCommand, dir)
		},
		interval: 2 * time.Second, checkInterval: 10 * time.Second, checkTime: 5 * time.Minute,
		ctx: context.Background(),
	}
}

// Register adds a kind. It must not be called after Resume.
func (s *Service) Register(kind Kind) { s.kinds[kind.Name] = kind }

// Resume reads the operations of earlier runs and goes on watching the ones
// that still run. ctx ends when Command Center stops.
func (s *Service) Resume(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
	if !filepath.IsAbs(s.cfg.StateDir) {
		return // operations never ran
	}
	if s.records, s.loadErr = load(s.cfg.StateDir); s.loadErr != nil {
		s.log.Errorf("operations: read the state: %v", s.loadErr)
	}
	for _, r := range s.records {
		if r.State == StateRunning {
			go s.watch(r)
		}
	}
}

// Status says if operations can start.
type Status struct {
	Enabled   bool `json:"enabled"`
	Available bool `json:"available"`
	// Reason says why they are not available.
	Reason string `json:"reason"`
}

// Status is cached for a short time, because the UI asks often.
func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	status, fresh := s.status, time.Since(s.checked) < 15*time.Second
	s.mu.Unlock()
	if fresh {
		return status
	}
	status = Status{Enabled: s.cfg.Enabled, Available: true}
	if _, err := s.locate(ctx); err != nil {
		status.Available, status.Reason = false, err.Error()
	}
	if ctx.Err() == nil {
		s.mu.Lock()
		s.status, s.checked = status, time.Now()
		s.mu.Unlock()
	}
	return status
}

// Home returns GPHOME of the coordinator on this host.
func (s *Service) Home(ctx context.Context) (string, error) {
	target, err := s.locate(ctx)
	return target.home, err
}

// List returns all operations, the newest first.
func (s *Service) List() []Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	operations := make([]Operation, 0, len(s.records))
	for _, r := range slices.Backward(s.records) {
		operations = append(operations, r.operation())
	}
	return operations
}

// Get returns one operation.
func (s *Service) Get(id string) (Operation, error) {
	r, err := s.find(id)
	if err != nil {
		return Operation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.operation(), nil
}

func (s *Service) find(id string) (*record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Service) dir(id string) string { return filepath.Join(s.cfg.StateDir, id) }

// Log returns a part of the output; a negative offset means the last part.
func (s *Service) Log(id string, offset int64) (LogPart, error) {
	if _, err := s.find(id); err != nil {
		return LogPart{}, err
	}
	return readLog(s.dir(id), offset)
}

// Busy says what keeps an operation of this kind from starting, or "".
func (s *Service) Busy(kind string) string {
	locks := s.kinds[kind].Locks
	s.mu.Lock()
	for _, r := range s.records {
		if r.State == StateRunning && slices.ContainsFunc(r.Locks, func(l Lock) bool { return slices.Contains(locks, l) }) {
			defer s.mu.Unlock()
			return fmt.Sprintf("%q runs since %s, started by %s.", r.Title, r.Started.Format(time.DateTime), userName(r.User))
		}
	}
	s.mu.Unlock()
	if utility := s.runningUtility(locks); utility != "" {
		return fmt.Sprintf("%s runs on the coordinator host. Command Center did not start it. Wait until it ends.", utility)
	}
	return ""
}

func userName(user string) string {
	if user == "" {
		return "Command Center"
	}
	return user
}

// Start runs the operation that build returns. Nothing else starts meanwhile, so
// build should make the preview again and return ErrChanged when its hash is
// another one.
func (s *Service) Start(ctx context.Context, kindName string, build func(ctx context.Context) (Spec, error)) (Operation, error) {
	if !s.cfg.Enabled {
		return Operation{}, ErrDisabled
	}
	kind, ok := s.kinds[kindName]
	if !ok || kind.Check == nil {
		return Operation{}, fmt.Errorf("operation %q is not registered", kindName)
	}
	s.starting.Lock()
	defer s.starting.Unlock()
	s.mu.Lock()
	loadErr := s.loadErr
	s.mu.Unlock()
	if loadErr != nil {
		return Operation{}, UnavailableError(fmt.Sprintf("the state of earlier operations cannot be read: %v", loadErr))
	}
	if busy := s.Busy(kindName); busy != "" {
		return Operation{}, BusyError(busy)
	}
	target, err := s.locate(ctx)
	if err != nil {
		return Operation{}, err
	}
	spec, err := build(ctx)
	if err != nil {
		return Operation{}, err
	}
	// The preview took some time, and somebody may have started a utility by hand.
	if busy := s.Busy(kindName); busy != "" {
		return Operation{}, BusyError(busy)
	}
	r := &record{
		Operation: Operation{
			Kind: kindName, Title: spec.Title, Target: spec.Target, Reason: Redact(spec.Reason), User: spec.User,
			State: StateRunning, Started: time.Now().UTC(), Items: []Item{}, NextSteps: []string{},
		},
		Locks: kind.Locks, Params: spec.Params,
	}
	if err := s.launch(r, spec, target); err != nil {
		s.record("operation.started", r.operation(), spec.ClientIP, http.StatusInternalServerError, "error="+err.Error())
		return Operation{}, fmt.Errorf("start the operation: %w", err)
	}
	s.record("operation.started", r.operation(), spec.ClientIP, http.StatusOK, "")
	s.mu.Lock()
	s.records = append(s.records, r)
	op := r.operation()
	s.mu.Unlock()
	s.prune()
	go s.watch(r)
	return op, nil
}

// launch writes the files of the operation and starts its supervisor.
func (s *Service) launch(r *record, spec Spec, target cluster) (err error) {
	if len(spec.Steps) == 0 {
		return errors.New("there is nothing to run")
	}
	if err = os.MkdirAll(s.cfg.StateDir, 0o700); err != nil {
		return err
	}
	r.ID = r.Started.Format("20060102-150405.000000")
	dir := s.dir(r.ID)
	if err = os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	var programs []programRun
	for _, step := range spec.Steps {
		if err = step.validate(); err != nil {
			return err
		}
		if _, err = regexp.Compile(step.Progress); err != nil {
			return err
		}
		path := filepath.Join(target.home, "bin", step.Program)
		if _, err = os.Stat(path); err != nil {
			return err
		}
		step.Args = slices.Clone(step.Args)
		for i := range step.Args {
			step.Args[i] = strings.ReplaceAll(step.Args[i], dirPlaceholder, dir)
		}
		programs = append(programs, programRun{
			Title: step.Title, Command: step.Command(), Path: path, Args: step.Args, NoCancel: step.NoCancel != "",
			Progress: step.Progress, ContinueOnError: step.ContinueOnError,
		})
		r.Steps = append(r.Steps, StepRun{Title: step.Title, Command: step.Command(), NoCancel: step.NoCancel, State: StatePending})
	}
	for name, content := range spec.Files {
		if name != filepath.Base(name) {
			return fmt.Errorf("%q is not a file name", name)
		}
		if err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			return err
		}
	}
	if err = writeJSON(filepath.Join(dir, specFile), programs); err != nil {
		return err
	}
	held, err := lock(dir)
	if err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	if err = writeJSON(filepath.Join(dir, operationFile), r); err != nil {
		return err
	}
	// The supervisor writes there itself. This is for an error that ends it.
	log, err := os.OpenFile(filepath.Join(dir, logFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	cmd := s.supervisor(dir)
	cmd.Stderr = log
	cmd.Env = append(cmd.Env, target.env...)
	cmd.ExtraFiles = []*os.File{held}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			s.log.Errorf("operations: the supervisor of %s ended: %v", r.ID, err)
		}
	}()
	return nil
}

// prune removes the oldest operations.
func (s *Service) prune() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for extra := len(s.records) - maxOperations; extra > 0; extra-- {
		i := slices.IndexFunc(s.records, func(r *record) bool { return r.State != StateRunning })
		if i < 0 {
			return
		}
		if err := os.RemoveAll(s.dir(s.records[i].ID)); err != nil {
			s.log.Warnf("operations: remove an old operation: %v", err)
		}
		s.records = slices.Delete(s.records, i, i+1)
	}
}

// watch follows an operation to its end.
func (s *Service) watch(r *record) {
	dir, kind := s.dir(r.ID), s.kinds[r.Kind]
	for {
		// The order matters: what a dead supervisor wrote is complete.
		running, err := alive(dir)
		if err != nil {
			s.log.Warnf("operations: look at %s: %v", r.ID, err)
			running = true
		}
		state := s.update(r, kind)
		if !running {
			s.finish(r, kind, outcome(state))
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(s.interval):
		}
	}
}

// update reads what the supervisor reports.
func (s *Service) update(r *record, kind Kind) run {
	var state run
	if err := readJSON(filepath.Join(s.dir(r.ID), runFile), &state); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warnf("operations: read the state of %s: %v", r.ID, err)
	}
	s.mu.Lock()
	for i, step := range state.Steps {
		if i < len(r.Steps) {
			step.NoCancel = r.Steps[i].NoCancel
			r.Steps[i] = step
		}
	}
	op := r.operation()
	s.mu.Unlock()
	if kind.Progress != nil {
		lines := map[string]string{}
		_ = readJSON(filepath.Join(s.dir(r.ID), progressFile), &lines)
		ordered := make([]string, 0, len(lines))
		for _, key := range slices.Sorted(maps.Keys(lines)) {
			ordered = append(ordered, lines[key])
		}
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		items := kind.Progress(ctx, op, ordered)
		cancel()
		if items != nil { // nil: not known at the moment
			s.mu.Lock()
			r.Items = items
			s.mu.Unlock()
		}
	}
	return state
}

// outcome is what the exit codes tell.
func outcome(state run) State {
	if len(state.Steps) == 0 {
		return StateInterrupted
	}
	for i, step := range state.Steps {
		switch step.State {
		case StateSucceeded:
		case StateFailed:
			if state.Canceled {
				return StateCanceled
			}
			// It was allowed to fail when the next step started.
			if i+1 == len(state.Steps) || state.Steps[i+1].State == StatePending {
				return StateFailed
			}
		case StatePending:
			if state.Canceled {
				return StateCanceled
			}
			return StateInterrupted
		default:
			return StateInterrupted
		}
	}
	return StateSucceeded
}

// finish checks the cluster and records the result.
func (s *Service) finish(r *record, kind Kind, state State) {
	s.mu.Lock()
	r.Checking = true
	op := r.operation()
	s.mu.Unlock()
	op.State = state
	result, err := s.check(kind, op)
	if s.ctx.Err() != nil {
		return // the next start does it again
	}
	switch {
	case err != nil:
		result.Message = fmt.Sprintf("The state of the cluster could not be checked: %v", err)
		if state == StateSucceeded {
			state = StateInterrupted
		}
	case state == StateSucceeded && !result.OK:
		state = StateFailed
	}
	now := time.Now().UTC()
	s.mu.Lock()
	r.State, r.Finished, r.Checking = state, &now, false
	r.Message, r.NextSteps = Redact(result.Message), append([]string{}, result.NextSteps...)
	err = writeJSON(filepath.Join(s.dir(r.ID), operationFile), r)
	op = r.operation()
	s.mu.Unlock()
	if err != nil {
		s.log.Errorf("operations: save the result of %s: %v", r.ID, err)
	}
	status := http.StatusOK
	if state != StateSucceeded {
		status = http.StatusInternalServerError
	}
	s.record("operation.finished", op, "", status, "result="+string(state))
}

func (s *Service) check(kind Kind, op Operation) (Result, error) {
	if kind.Check == nil {
		return Result{}, fmt.Errorf("this version does not know %q", op.Kind)
	}
	for deadline := time.Now().Add(s.checkTime); ; {
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
		result, err := kind.Check(ctx, op)
		cancel()
		if err == nil || time.Now().After(deadline) {
			return result, err
		}
		select {
		case <-s.ctx.Done():
			return result, err
		case <-time.After(s.checkInterval):
		}
	}
}

// Cancel asks the running utility to stop. The state changes when it did.
func (s *Service) Cancel(id, user string) (Operation, error) {
	r, err := s.find(id)
	if err != nil {
		return Operation{}, err
	}
	var state run
	if err = readJSON(filepath.Join(s.dir(id), runFile), &state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Operation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	running, err := alive(s.dir(id))
	if err != nil {
		return r.operation(), err
	}
	if r.State != StateRunning || !running {
		return r.operation(), InvalidError("The utility has already ended.")
	}
	i := slices.IndexFunc(state.Steps, func(step StepRun) bool { return step.State == StateRunning })
	if i < 0 {
		return r.operation(), InvalidError("The utility is just starting. Try again.")
	}
	if reason := r.Steps[i].NoCancel; reason != "" {
		return r.operation(), InvalidError(reason)
	}
	if err := syscall.Kill(state.PID, syscall.SIGUSR1); err != nil {
		return r.operation(), err
	}
	r.CanceledBy = user
	if err := writeJSON(filepath.Join(s.dir(id), operationFile), r); err != nil {
		s.log.Warnf("operations: save who canceled %s: %v", id, err)
	}
	return r.operation(), nil
}

// record writes to the audit log.
func (s *Service) record(action string, op Operation, clientIP string, status int, detail string) {
	entry := audit.Entry{
		Time: time.Now(), User: op.User, Role: "admin", Action: action, Target: Describe(op), Outcome: "success",
		Status: status, ClientIP: clientIP,
	}
	if op.User == "" {
		entry.User, entry.Role = "system", "system"
	}
	if status != http.StatusOK {
		entry.Outcome = "failure"
	}
	if detail != "" {
		entry.Target += " " + detail
	}
	if err := s.audit(entry); err != nil {
		s.log.Warnf("operations: write the audit log: %v", err)
	}
}

// Describe names an operation in the audit log.
func Describe(op Operation) string {
	text := fmt.Sprintf("%s target=%q id=%s", op.Kind, op.Target, op.ID)
	if op.Reason != "" {
		text += fmt.Sprintf(" reason=%q", op.Reason)
	}
	return text
}
