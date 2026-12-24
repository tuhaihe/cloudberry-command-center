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

package recommendations

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

const stateFormat = 1

// state is the content of the state file.
type state struct {
	Format int `json:"format"`
	// Schedule is nil until it is changed in the UI.
	Schedule        *Schedule `json:"schedule,omitempty"`
	ScheduleVersion int       `json:"scheduleVersion"`
	// Limits are the thresholds changed in the UI.
	Limits savedLimits `json:"limits"`
	// LastScheduled is the start of the last scheduled run that ended.
	LastScheduled time.Time          `json:"lastScheduled"`
	LastRun       *Run               `json:"lastRun,omitempty"`
	Failures      []gp.DatabaseError `json:"failures,omitempty"`
	Databases     []*gp.DatabaseScan `json:"databases"`
}

func loadState(path string) (state, error) {
	empty := state{Format: stateFormat}
	if path == "" {
		return empty, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, fmt.Errorf("read recommendations.state_file: %w", err)
	}
	loaded := empty
	if err := json.Unmarshal(data, &loaded); err != nil {
		return empty, fmt.Errorf("read recommendations.state_file %s: %w", path, err)
	}
	if loaded.Format != stateFormat {
		return empty, fmt.Errorf("recommendations.state_file %s has format %d, expected %d", path, loaded.Format, stateFormat)
	}
	if loaded.Schedule != nil {
		if err := loaded.Schedule.validate(); err != nil {
			return empty, fmt.Errorf("recommendations.state_file %s: %w", path, err)
		}
	}
	if limits := loaded.Limits.Limits; limits != nil && !limits.valid() {
		return empty, fmt.Errorf("recommendations.state_file %s: %w", path, ErrInvalidLimits)
	}
	return loaded, nil
}

func (st state) save(path string) error {
	if path == "" {
		return nil
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// CreateTemp gives the file mode 0600.
	tmp, err := os.CreateTemp(dir, ".recommendations-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(append(data, '\n'))
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
