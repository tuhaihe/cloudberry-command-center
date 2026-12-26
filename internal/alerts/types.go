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

package alerts

import "time"

type Snapshot struct {
	Time     time.Time
	Segments []SegmentSample
	// Queries holds the queries the collector reported. Command Center keeps
	// them in memory, so they are gone after a restart.
	Queries []QuerySample
	// Statements holds what the sessions run now, read from the database. It
	// also has statements the collector does not report, such as one that
	// waits for a lock before it starts.
	Statements  []QuerySample
	Hosts       []HostSample
	XIDAge      []XIDAgeSample
	Replication []ReplicationSample
	// Queued holds the sessions that wait for a resource group or queue.
	Queued []QueuedSample
	// Connections is nil when it was not read.
	Connections *ConnectionSample
	// Disks holds the filesystems of the hosts that reported recently.
	Disks []DiskSample
	// Probes holds the last result of each probe query.
	Probes []ProbeSample
	// LogErrors holds the recent errors in the server logs of each host.
	LogErrors []LogErrorSample
	// Backups holds the state of each backup schedule and each database.
	Backups    []BackupSample
	DataErrors []DataError
	// CoordinatorError says why the coordinator did not answer the probe. It is
	// empty when it answered or was not probed.
	CoordinatorError string
	// UnavailableRules are skipped for both firing and resolution so that a
	// failed data source cannot clear alerts based on its empty slice.
	UnavailableRules []string
}

type DataError struct {
	Source  string
	Message string
}

func (s Snapshot) RuleSuppressed(ruleID string) bool {
	for _, id := range s.UnavailableRules {
		if id == ruleID {
			return true
		}
	}
	return false
}

type ProbeSample struct {
	ID       string
	Name     string
	Database string
	Status   string // "ok", "failed" or "skipped"
	Error    string
	Seconds  float64
	// SlowSeconds replaces the threshold of probe_slow when it is not 0.
	SlowSeconds float64
}

// BackupSample is the state of the backups of one schedule or, when Schedule is
// empty, of one database.
type BackupSample struct {
	ScheduleID string
	Schedule   string
	Database   string
	// Failed says why the latest backup failed; it is empty when it did not.
	Failed string
	// Missed says why the latest planned backup did not start. Only a schedule
	// has it.
	Missed string
	// Since is the time of the last successful backup, or when the first one
	// was asked for. It is nil when nobody backs up the database, and for a
	// schedule.
	Since *time.Time
	// Never is set when there is no successful backup at all.
	Never bool
}

// LogErrorSample is what the server logs of a host had in the last 10 minutes.
type LogErrorSample struct {
	Hostname string
	// Reporting is false when the logs of the host could not be asked for. The
	// sample then has only what was known before.
	Reporting bool
	// Errors counts the records of severity ERROR, FATAL and PANIC.
	Errors int64
	Panics []PanicSample
}

// PanicSample is the latest PANIC of one segment.
type PanicSample struct {
	Segindex int32
	SQLState string
	Message  string
}

type SegmentSample struct {
	DBID          int32
	Content       int32
	Role          string
	PreferredRole string
	Status        string
	Mode          string
	Hostname      string
	Port          int32
}

type QuerySample struct {
	SessID int64
	SSID   int32
	// CCNT is 0 in a statement that the collector did not report.
	CCNT int32
	// Start identifies a statement within its session, also after a restart.
	Start           time.Time
	User            string
	Database        string
	QueryText       string
	DurationSeconds float64
	SpillBytes      int64
	Waiting         bool
	BlockedBySessID int64
	WaitSeconds     float64
	Status          string
}

type HostSample struct {
	Hostname      string
	CPUPercent    float64
	MemoryPercent float64
}

// QueuedSample is a session whose query waits for a resource group or queue.
type QueuedSample struct {
	SessID        int64
	User          string
	Database      string
	ResourceGroup string
	// Reason is resgroup or resqueue.
	Reason     string
	QueryStart time.Time
	QueryText  string
}

// ConnectionSample is the use of connection slots on the coordinator.
type ConnectionSample struct {
	Clients        int64
	MaxConnections int64
	// Reserved slots are kept for superusers.
	Reserved int64
}

// DiskSample is the space of one mounted filesystem.
type DiskSample struct {
	Hostname       string
	MountPoint     string
	UsedBytes      uint64
	AvailableBytes uint64
}

// UsedPercent matches df: space reserved for root does not count as available.
func (d DiskSample) UsedPercent() float64 {
	total := float64(d.UsedBytes) + float64(d.AvailableBytes)
	if total <= 0 {
		return 0
	}
	return float64(d.UsedBytes) / total * 100
}

// XIDAgeSample is the worst XID/MXID age for one database across the cluster.
type XIDAgeSample struct {
	Database              string
	XIDAge                int64
	MXIDAge               int64
	XIDWraparoundPercent  float64
	MXIDWraparoundPercent float64
	WraparoundPercent     float64 // worst of XID and MXID
}

// ReplicationSample is one primary/mirror WAL stream. LagSeconds is the
// maximum of the available write/flush/replay lag values; HasLag is false
// when all lag values are NULL (an idle stream).
type ReplicationSample struct {
	Content     int32
	PrimaryHost string
	MirrorHost  string
	State       string
	SyncState   string
	LagSeconds  float64
	HasLag      bool
}

type Finding struct {
	RuleID string
	// RuleName is only set for a rule created in the UI.
	RuleName    string
	Fingerprint string
	Severity    string
	Title       string
	Detail      string
	// QueryText is the (shortened) SQL text. It may hold business data, so it
	// must stay out of Title, Detail and Target.
	QueryText string
	Target    string
	Value     float64
	Threshold float64
	Unit      string
	For       time.Duration

	// content is the segment content id for segment rules; used to
	// de-duplicate pair rules against segment_down.
	content int32
}

type Alert struct {
	ID          string     `json:"id"`
	RuleID      string     `json:"ruleId"`
	RuleName    string     `json:"ruleName"`
	Severity    string     `json:"severity"`
	Fingerprint string     `json:"fingerprint"`
	Title       string     `json:"title"`
	Detail      string     `json:"detail"`
	QueryText   string     `json:"queryText,omitempty"`
	Target      string     `json:"target"`
	Value       float64    `json:"value,omitempty"`
	Threshold   float64    `json:"threshold,omitempty"`
	Unit        string     `json:"unit,omitempty"`
	StartedAt   time.Time  `json:"startedAt"`
	FiredAt     time.Time  `json:"firedAt"`
	LastSeenAt  time.Time  `json:"lastSeenAt"`
	ResolvedAt  *time.Time `json:"resolvedAt,omitempty"`
	// CloseReason is set when the alert ended because of a change to its rule
	// and not because the condition went away.
	CloseReason string `json:"closeReason,omitempty"`
	// HeldEvent is the notification that waits for the end of a mute.
	HeldEvent      string     `json:"heldEvent,omitempty"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy string     `json:"acknowledgedBy,omitempty"`
}

type RuleView struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	Severity      string  `json:"severity"`
	Enabled       bool    `json:"enabled"`
	Threshold     float64 `json:"threshold"`
	ThresholdUnit string  `json:"thresholdUnit"`
	ForSeconds    float64 `json:"forSeconds"`
	// Condition is the id of the built-in rule whose condition is used.
	Condition string `json:"condition"`
	// Source is file (read-only) or ui.
	Source string `json:"source"`
	// Channels are the names of the channels that get the alerts of the rule.
	Channels   []string   `json:"channels"`
	MutedUntil *time.Time `json:"mutedUntil,omitempty"`
	MutedBy    string     `json:"mutedBy,omitempty"`
	UpdatedAt  *time.Time `json:"updatedAt,omitempty"`
	UpdatedBy  string     `json:"updatedBy,omitempty"`
}

type Summary struct {
	Active       int `json:"active"`
	Critical     int `json:"critical"`
	Warning      int `json:"warning"`
	Acknowledged int `json:"acknowledged"`
}

type View struct {
	GeneratedAt               time.Time  `json:"generatedAt"`
	Enabled                   bool       `json:"enabled"`
	EvaluationIntervalSeconds float64    `json:"evaluationIntervalSeconds"`
	StateFile                 string     `json:"stateFile"`
	Active                    []Alert    `json:"active"`
	History                   []Alert    `json:"history"`
	Rules                     []RuleView `json:"rules"`
	// RulesVersion must be sent back with every change of a rule.
	RulesVersion int64 `json:"rulesVersion"`
	// RulesReadOnly says why no rule can be edited; empty when they can.
	RulesReadOnly string  `json:"rulesReadOnly,omitempty"`
	Summary       Summary `json:"summary"`
	// Notifications lists the state of every configured channel.
	Notifications []ChannelStatus `json:"notifications"`
}

// ChannelStatus is the delivery state of one notification channel. It never
// holds the target address or credentials.
type ChannelStatus struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	MinSeverity string `json:"minSeverity"`
	// TakesAlerts is false for a channel that only gets usage reports.
	TakesAlerts   bool       `json:"takesAlerts"`
	LastSuccessAt *time.Time `json:"lastSuccessAt,omitempty"`
	// LastError is a sanitized message; it is cleared by a successful send.
	LastError   string     `json:"lastError,omitempty"`
	LastErrorAt *time.Time `json:"lastErrorAt,omitempty"`
	// Pending is the number of events waiting for delivery.
	Pending int `json:"pending"`
	// Dropped counts events given up on: expired, rejected by the receiver,
	// or removed because the queue was full.
	Dropped uint64 `json:"dropped"`
}
