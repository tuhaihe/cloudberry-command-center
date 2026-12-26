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

import "strings"

// Phase is how far an expansion or a shrink got.
type Phase string

const (
	PhaseNone Phase = "none"
	// PhaseSetup: the setup runs now.
	PhaseSetup Phase = "setup"
	// PhaseSetupFailed: the setup ended early and can be undone.
	PhaseSetupFailed Phase = "setup-failed"
	// PhaseSetupHalf: the new segments are in the catalog, so the setup can only go on.
	PhaseSetupHalf Phase = "setup-half"
	// PhaseReady: the tables can be moved.
	PhaseReady Phase = "ready"
	// PhaseStarted: tables are being moved, or this ended without a word.
	PhaseStarted  Phase = "started"
	PhaseStopped  Phase = "stopped"
	PhaseComplete Phase = "complete"
	// PhaseUnknown: a person has to look at it.
	PhaseUnknown Phase = "unknown"
)

// State is what the records of gpexpand and gpshrink say.
type State struct {
	Utility string `json:"utility"` // "gpexpand", "gpshrink" or ""
	Phase   Phase  `json:"phase"`
	// Step is the last one of the setup.
	Step     string    `json:"step"`
	Problem  string    `json:"problem"`
	Progress *Progress `json:"progress"`
	// input is the text of the input file.
	input string
	// built is set when the setup started to create data directories.
	built bool
	// recorded is set when gpshrink says that all tables are done, but the
	// segments are still there.
	recorded bool
}

// Progress counts the tables that are on their new segments.
type Progress struct {
	Tables     int   `json:"tables"`
	TablesDone int   `json:"tablesDone"`
	Bytes      int64 `json:"bytes"`
	BytesDone  int64 `json:"bytesDone"`
	// Running counts the tables that are being moved.
	Running int `json:"running"`
	// RemainingSeconds is an estimate; nil when there is nothing to base it on.
	RemainingSeconds *int64 `json:"remainingSeconds"`
}

func (p *Progress) estimate(bytes int64, seconds float64) {
	if bytes < 1 || seconds < 1 {
		return
	}
	left := int64(float64(p.Bytes-p.BytesDone) / float64(bytes) * seconds)
	p.RemainingSeconds = &left
}

func (p *Progress) percent() float64 {
	switch {
	case p.Tables == 0 || p.Tables == p.TablesDone:
		return 100
	case p.Bytes == 0:
		return 100 * float64(p.TablesDone) / float64(p.Tables)
	}
	return 100 * float64(p.BytesDone) / float64(p.Bytes)
}

// rawState is what a utility left behind.
type rawState struct {
	File   string // <utility>.status in the data directory of the coordinator
	Schema bool
	Status string // the last row of the table status
	Error  string // why the table cannot be read
}

// steps of the status file with what is written after the colon.
func (r rawState) steps() [][2]string {
	var steps [][2]string
	for line := range strings.Lines(r.File) {
		if name, info, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			steps = append(steps, [2]string{name, info})
		}
	}
	return steps
}

func (r rawState) inputFile() string {
	for _, step := range r.steps() {
		if step[0] == "EXPANSION_PREPARE_STARTED" || step[0] == "SHRINK_PREPARE_STARTED" {
			return step[1]
		}
	}
	return ""
}

func (r rawState) state(utility string) State {
	s := State{Utility: utility}
	seen := map[string]bool{}
	for _, step := range r.steps() {
		s.Step = step[0]
		seen[step[0]] = true
	}
	switch {
	case r.File == "" && !r.Schema:
		return State{Phase: PhaseNone}
	case r.Error != "":
		s.Phase, s.Problem = PhaseUnknown, "The records of "+utility+" cannot be read: "+r.Error
	case utility == "gpexpand":
		s.built = seen["BUILD_SEGMENTS_STARTED"]
		s.Phase = r.expandPhase(seen)
	default:
		s.Phase = r.shrinkPhase(seen)
		s.recorded = r.Status == "SHRINK COMPLETE" && s.Phase == PhaseStarted
	}
	if s.Phase == PhaseUnknown && s.Problem == "" {
		s.Problem = "The records of " + utility + " do not say how far it got."
	}
	return s
}

func (r rawState) expandPhase(seen map[string]bool) Phase {
	switch {
	case seen["UPDATE_CATALOG_DONE"]:
		return PhaseSetupHalf
	case r.File != "": // gpexpand removes the file when the setup is complete
		return PhaseSetupFailed
	}
	switch r.Status {
	case "SETUP DONE":
		return PhaseReady
	case "EXPANSION STARTED":
		return PhaseStarted
	case "EXPANSION STOPPED":
		return PhaseStopped
	case "EXPANSION COMPLETE":
		return PhaseComplete
	}
	return PhaseUnknown
}

func (r rawState) shrinkPhase(seen map[string]bool) Phase {
	switch {
	case r.Status == "SHRINK COMPLETE" && seen["SHRINK_CATALOG_DONE"]:
		return PhaseComplete
	case seen["SHRINK_CATALOG_STARTED"]:
		return PhaseUnknown // it ended while it removed the segments
	}
	switch r.Status {
	case "SETUP DONE":
		return PhaseReady
	case "SHRINK STARTED", "SHRINK COMPLETE":
		return PhaseStarted
	case "SHRINK STOPPED":
		return PhaseStopped
	}
	return PhaseSetupFailed
}
