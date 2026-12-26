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
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"
)

// SupervisorCommand is the first argument that makes the binary call Supervise.
const SupervisorCommand = "run-operation"

const (
	maxLogBytes  = 5 << 20
	logTailBytes = 256 << 10
	maxLineBytes = 8 << 10
	// The supervisor gets the locked file as its first extra one.
	lockFD = 3
)

var (
	secretValue = regexp.MustCompile(`(?i)((?:passw(?:or)?d|secret|token|access_key)[a-z_]*["']?\s*[=:]\s*["']?)[^\s"',;]+`)
	secretURL   = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
)

// Redact hides passwords and keys in a text.
func Redact(text string) string {
	return secretURL.ReplaceAllString(secretValue.ReplaceAllString(text, "$1***"), "://***@")
}

// Supervise runs the steps of the operation in dir and records how they end. It
// is the whole life of the supervisor process.
func Supervise(dir string) error {
	syscall.CloseOnExec(lockFD)
	// Ending the supervisor would only hide what the utility does. The signals
	// are caught, not ignored, because the utility would inherit that.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	cancel := make(chan os.Signal, 1)
	signal.Notify(cancel, syscall.SIGUSR1)

	var programs []programRun
	if err := readJSON(filepath.Join(dir, specFile), &programs); err != nil {
		return err
	}
	state := run{PID: os.Getpid()}
	for _, p := range programs {
		state.Steps = append(state.Steps, StepRun{Title: p.Title, Command: p.Command, State: StatePending})
	}
	save := func() error { return writeJSON(filepath.Join(dir, runFile), state) }
	if err := save(); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, logFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	out := &output{file: log, progressPath: filepath.Join(dir, progressFile), progress: map[string]string{}}
	defer out.close()

	for i, p := range programs {
		select {
		case <-cancel:
			state.Canceled = true
			return save()
		default:
		}
		now := time.Now()
		step := &state.Steps[i]
		step.State, step.Started = StateRunning, &now
		// Without a record of it, a step must not start.
		if err := save(); err != nil {
			return err
		}
		out.line(fmt.Sprintf("--- Step %d of %d: %s", i+1, len(programs), p.Title))
		out.line("$ " + p.Command)
		canceled, err := runProgram(dir, p, out, cancel)
		end := time.Now()
		step.State, step.Finished = StateSucceeded, &end
		if err != nil {
			step.State, step.Error = StateFailed, err.Error()
			out.line("--- failed: " + err.Error())
		}
		var exit *exec.ExitError
		if err == nil || errors.As(err, &exit) && exit.ExitCode() >= 0 {
			code := 0
			if exit != nil {
				code = exit.ExitCode()
			}
			step.ExitCode = &code
		}
		state.Canceled = state.Canceled || canceled
		if err := save(); err != nil {
			return err
		}
		if state.Canceled || step.State == StateFailed && !p.ContinueOnError {
			break
		}
	}
	return nil
}

// runProgram runs one program. It tells if the user stopped it.
func runProgram(dir string, p programRun, out *output, cancel <-chan os.Signal) (canceled bool, err error) {
	out.match = nil
	if p.Progress != "" {
		if out.match, err = regexp.Compile(p.Progress); err != nil {
			return false, err
		}
	}
	defer out.flush()
	cmd := exec.Command(p.Path, p.Args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, out, out
	// A server that the utility started may keep the pipe open.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case err := <-done:
			if errors.Is(err, exec.ErrWaitDelay) {
				err = nil // it is only returned after exit code 0
			}
			return canceled, err
		case <-cancel:
			if !p.NoCancel {
				canceled = true
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
		}
	}
}

// output writes the log. It keeps the start and the end of a very long one.
type output struct {
	file         *os.File
	size         int
	rest         []byte // a line that is not complete
	tail         []byte // the end, when the file is full
	dropped      int
	match        *regexp.Regexp
	progress     map[string]string
	progressPath string
	saved        time.Time
}

// Write never fails: a full disk must not end the utility.
func (o *output) Write(data []byte) (int, error) {
	o.rest = append(o.rest, data...)
	for {
		end := bytes.IndexAny(o.rest, "\r\n")
		if end < 0 && len(o.rest) < maxLineBytes {
			return len(data), nil
		}
		next := end + 1
		if end < 0 || end > maxLineBytes {
			end, next = maxLineBytes, maxLineBytes
		}
		if end > 0 {
			o.line(string(o.rest[:end]))
		}
		o.rest = o.rest[next:]
	}
}

func (o *output) line(line string) {
	if o.match != nil {
		if found := o.match.FindStringSubmatch(line); found != nil {
			o.progress[found[min(1, len(found)-1)]] = line
			if time.Since(o.saved) > time.Second {
				o.saveProgress()
			}
			return
		}
	}
	data := append([]byte(Redact(line)), '\n')
	if o.tail == nil && o.size+len(data) <= maxLogBytes {
		_, _ = o.file.Write(data)
		o.size += len(data)
		return
	}
	if o.tail == nil {
		_, _ = o.file.WriteString("--- The log is too long. Its last part follows when the operation ends.\n")
	}
	o.tail = append(o.tail, data...)
	if extra := len(o.tail) - logTailBytes; extra > logTailBytes {
		o.dropped += extra
		o.tail = slices.Clone(o.tail[extra:])
	}
}

func (o *output) saveProgress() {
	o.saved = time.Now()
	_ = writeJSON(o.progressPath, o.progress)
}

// flush ends the output of one program.
func (o *output) flush() {
	if len(o.rest) > 0 {
		o.line(string(o.rest))
		o.rest = nil
	}
	if len(o.progress) > 0 {
		o.saveProgress()
	}
}

func (o *output) close() {
	if o.tail != nil {
		_, _ = fmt.Fprintf(o.file, "--- %d bytes are left out here.\n", o.dropped)
		_, _ = o.file.Write(o.tail)
	}
}
