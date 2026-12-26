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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// An operation has a directory of its own. Command Center writes operationFile,
// the supervisor runFile, logFile and progressFile.
const (
	operationFile = "operation.json"
	specFile      = "spec.json"
	runFile       = "run.json"
	logFile       = "output.log"
	progressFile  = "progress.json"
	// lockFile is locked while the supervisor lives.
	lockFile = "lock"

	dirPlaceholder = "{dir}"
	maxOperations  = 100
	maxLogRead     = 256 << 10
)

// record is an operation on disk.
type record struct {
	Operation
	Locks  []Lock          `json:"locks"`
	Params json.RawMessage `json:"params"`
}

func (r record) operation() Operation {
	op := r.Operation
	op.Params = r.Params
	op.Steps = slices.Clone(op.Steps)
	return op
}

// programRun is what the supervisor has to run.
type programRun struct {
	Title           string   `json:"title"`
	Command         string   `json:"command"`
	Path            string   `json:"path"`
	Args            []string `json:"args"`
	NoCancel        bool     `json:"noCancel"`
	Progress        string   `json:"progress"`
	ContinueOnError bool     `json:"continueOnError"`
}

// run is what the supervisor reports.
type run struct {
	PID      int       `json:"pid"`
	Canceled bool      `json:"canceled"`
	Steps    []StepRun `json:"steps"`
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON replaces a private file. After a crash there is the old file or the
// new one, never a part.
func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	temp := path + ".tmp"
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(append(data, '\n'))
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// lock takes the lock that the supervisor inherits. There is no moment in which
// a running operation has none.
func lock(dir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// alive tells if the supervisor still runs.
func alive(dir string) (bool, error) {
	file, err := os.Open(filepath.Join(dir, lockFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = file.Close() }()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// load reads all operations, the oldest first.
func load(root string) ([]*record, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []*record
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		r := &record{}
		err := readJSON(filepath.Join(root, entry.Name(), operationFile), r)
		if errors.Is(err, os.ErrNotExist) {
			continue // a start that failed early
		}
		if err != nil {
			return nil, err
		}
		if r.ID != entry.Name() {
			return nil, fmt.Errorf("%s has the state of operation %q", entry.Name(), r.ID)
		}
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b *record) int { return strings.Compare(a.ID, b.ID) })
	return records, nil
}

// LogPart is a piece of the output.
type LogPart struct {
	Text string `json:"text"`
	// Offset is where Text starts, Next where the next part starts.
	Offset int64 `json:"offset"`
	Next   int64 `json:"next"`
	Size   int64 `json:"size"`
}

// readLog returns the output from offset. A negative one means the last part.
func readLog(dir string, offset int64) (LogPart, error) {
	file, err := os.Open(filepath.Join(dir, logFile))
	if errors.Is(err, os.ErrNotExist) {
		return LogPart{}, nil
	}
	if err != nil {
		return LogPart{}, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return LogPart{}, err
	}
	size := info.Size()
	if offset < 0 {
		offset = max(0, size-maxLogRead)
	}
	offset = min(offset, size)
	data, err := io.ReadAll(io.NewSectionReader(file, offset, maxLogRead))
	if err != nil {
		return LogPart{}, err
	}
	// End with a whole line, so that no character is cut in two.
	if end := strings.LastIndexByte(string(data), '\n'); end >= 0 {
		data = data[:end+1]
	}
	return LogPart{Text: strings.ToValidUTF8(string(data), "?"), Offset: offset, Next: offset + int64(len(data)), Size: size}, nil
}
