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

package gp

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// SegmentState is the state FTS gave a segment.
type SegmentState struct {
	Role   string `json:"role"`   // 'p' for primary, 'm' for mirror
	Status string `json:"status"` // 'u' for up, 'd' for down
	Mode   string `json:"mode"`   // 's' for synchronized, 'n' for not in sync
}

// FailoverEvent is one row of gp_configuration_history. Event and State are
// set only for rows written by FTS; other rows have just the description.
type FailoverEvent struct {
	Time        time.Time     `json:"time" db:"time"`
	DBID        int32         `json:"dbid" db:"dbid"`
	Content     *int32        `json:"content" db:"content"`
	Hostname    string        `json:"hostname" db:"hostname"`
	Port        int32         `json:"port" db:"port"`
	Event       string        `json:"event,omitempty" db:"-"`
	State       *SegmentState `json:"state,omitempty" db:"-"`
	Description string        `json:"description" db:"description"`
	Previous    string        `json:"-" db:"previous"`
}

// SegmentProblems counts the segments that still need work after a failover.
type SegmentProblems struct {
	Down             int64 `json:"down" db:"down"`
	NotPreferredRole int64 `json:"notPreferredRole" db:"not_preferred_role"`
}

// FailoverHistory is one page of events, newest first. Current is not cached,
// so that it does not lag behind the newest event.
type FailoverHistory struct {
	Current  SegmentProblems `json:"current"`
	Events   []FailoverEvent `json:"events"`
	Total    int64           `json:"total"`
	Page     int64           `json:"page"`
	PageSize int64           `json:"pageSize"`
}

// The history has only the dbid, so host and port are those of today. The
// previous description is looked up before the time filter is applied, so the
// first row of a time range still knows what changed.
const failoverHistoryQ = `
SELECT h.time, h.dbid, c.content,
       COALESCE(c.hostname, '') AS hostname,
       COALESCE(c.port, 0) AS port,
       h.description, h.previous
FROM (
    SELECT time, dbid, COALESCE("desc", '') AS description,
           COALESCE(lag("desc") OVER (PARTITION BY dbid ORDER BY time), '') AS previous
    FROM gp_configuration_history
) h
LEFT JOIN gp_segment_configuration c ON c.dbid = h.dbid
WHERE %s
ORDER BY h.time DESC, h.dbid
LIMIT %d OFFSET %d`

const failoverHistoryCountQ = `SELECT count(*) FROM gp_configuration_history h WHERE %s`

const segmentProblemsQ = `
SELECT count(*) FILTER (WHERE status = 'd') AS down,
       count(*) FILTER (WHERE role <> preferred_role) AS not_preferred_role
FROM gp_segment_configuration
WHERE content >= 0`

// ftsUpdatePattern matches the text of probeWalRepUpdateConfig in fts.c.
var ftsUpdatePattern = regexp.MustCompile(
	`^FTS: update role, status, and mode for dbid \d+ with contentid (-?\d+) to ([pm]), ([ud]), and ([sn])$`)

// GetFailoverHistory returns one page of the segment changes recorded by FTS
// and the management tools. A zero from or to leaves that side open.
func GetFailoverHistory(ctx context.Context, from, to time.Time, page, pageSize int64) (*FailoverHistory, error) {
	currentDB, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	filter := failoverTimeFilter(from, to)

	var total []int64
	if err := currentDB.ExecQuery(ctx, fmt.Sprintf(failoverHistoryCountQ, filter), &total); err != nil {
		return nil, fmt.Errorf("count failover history: %w", err)
	}
	history := &FailoverHistory{Events: make([]FailoverEvent, 0), Page: page, PageSize: pageSize}
	if len(total) > 0 {
		history.Total = total[0]
	}
	query := fmt.Sprintf(failoverHistoryQ, filter, pageSize, (page-1)*pageSize)
	if err := currentDB.ExecQuery(ctx, query, &history.Events); err != nil {
		return nil, fmt.Errorf("query failover history: %w", err)
	}
	var current []SegmentProblems
	if err := currentDB.ExecQuery(ctx, segmentProblemsQ, &current); err != nil {
		return nil, fmt.Errorf("query segment problems: %w", err)
	}
	if len(current) > 0 {
		history.Current = current[0]
	}
	for i := range history.Events {
		history.Events[i].interpret()
	}
	return history, nil
}

func failoverTimeFilter(from, to time.Time) string {
	filter := "true"
	if !from.IsZero() {
		filter += fmt.Sprintf(" AND h.time >= '%s'", from.UTC().Format(time.RFC3339Nano))
	}
	if !to.IsZero() {
		filter += fmt.Sprintf(" AND h.time <= '%s'", to.UTC().Format(time.RFC3339Nano))
	}
	return filter
}

// interpret fills in Event and State when FTS wrote the row.
func (e *FailoverEvent) interpret() {
	content, state := parseFTSUpdate(e.Description)
	if state == nil {
		return
	}
	// A dbid can be reused after a segment was removed. Do not show the host
	// of the segment that has the number now, and do not compare the states of
	// two different segments.
	if e.Content != nil && *e.Content != content {
		e.Hostname, e.Port = "", 0
	}
	e.Content = &content
	e.State = state
	previousContent, previous := parseFTSUpdate(e.Previous)
	if previousContent != content {
		previous = nil
	}
	e.Event = segmentChange(previous, state)
}

func parseFTSUpdate(description string) (int32, *SegmentState) {
	match := ftsUpdatePattern.FindStringSubmatch(description)
	if match == nil {
		return 0, nil
	}
	content, err := strconv.ParseInt(match[1], 10, 32)
	if err != nil {
		return 0, nil
	}
	return int32(content), &SegmentState{Role: match[2], Status: match[3], Mode: match[4]}
}

// segmentChange names the most important difference between two states. It
// returns "state_reported" when the earlier state is not known.
func segmentChange(previous, current *SegmentState) string {
	switch {
	case previous == nil || *previous == *current:
		return "state_reported"
	case previous.Role != current.Role && current.Role == "p":
		return "promoted"
	case previous.Role != current.Role:
		return "demoted"
	case previous.Status != current.Status && current.Status == "d":
		return "down"
	case previous.Status != current.Status:
		return "up"
	case current.Mode == "s":
		return "in_sync"
	default:
		return "out_of_sync"
	}
}
