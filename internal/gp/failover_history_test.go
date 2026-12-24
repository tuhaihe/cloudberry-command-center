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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ftsText(dbid, content int, role, status, mode string) string {
	return fmt.Sprintf("FTS: update role, status, and mode for dbid %d with contentid %d to %s, %s, and %s",
		dbid, content, role, status, mode)
}

// The rows are those of a real failover, recovery and rebalance of content 0.
func TestFailoverEventsOfOneFailover(t *testing.T) {
	for _, test := range []struct {
		name, previous, current, event string
	}{
		{"primary lost", ftsText(2, 0, "p", "u", "s"), ftsText(2, 0, "m", "d", "n"), "demoted"},
		{"mirror takes over", ftsText(5, 0, "m", "u", "s"), ftsText(5, 0, "p", "u", "n"), "promoted"},
		{"acting primary after recovery", ftsText(5, 0, "p", "u", "n"), ftsText(5, 0, "p", "u", "s"), "in_sync"},
		{"old primary recovered", ftsText(2, 0, "m", "d", "n"), ftsText(2, 0, "m", "u", "s"), "up"},
		{"mirror lost", ftsText(5, 0, "m", "u", "s"), ftsText(5, 0, "m", "d", "n"), "down"},
		{"primary without mirror", ftsText(2, 0, "p", "u", "s"), ftsText(2, 0, "p", "u", "n"), "out_of_sync"},
		{"first row", "", ftsText(2, 0, "p", "u", "s"), "state_reported"},
		{"after a tool", "gpaddmirrors: segment config for resync: inserted mirror segment configuration",
			ftsText(5, 0, "m", "u", "s"), "state_reported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := FailoverEvent{Description: test.current, Previous: test.previous}
			event.interpret()
			assert.Equal(t, test.event, event.Event)
			require.NotNil(t, event.Content)
			assert.Equal(t, int32(0), *event.Content)
			assert.NotNil(t, event.State)
		})
	}
}

func TestFailoverEventKeepsUnknownText(t *testing.T) {
	content := int32(3)
	for _, text := range []string{
		"gpaddmirrors: segment config for resync: inserted mirror segment configuration",
		ftsText(2, 0, "p", "u", "s") + " later",
		ftsText(2, 0, "x", "u", "s"),
		"",
	} {
		event := FailoverEvent{Content: &content, Hostname: "sdw1", Port: 6000, Description: text}
		event.interpret()
		assert.Empty(t, event.Event, text)
		assert.Nil(t, event.State, text)
		assert.Equal(t, "sdw1", event.Hostname, text)
		assert.Equal(t, text, event.Description)
	}
}

func TestFailoverEventOfReusedDBID(t *testing.T) {
	now := int32(7)
	event := FailoverEvent{
		Content: &now, Hostname: "sdw2", Port: 6001,
		Previous:    ftsText(5, 3, "p", "u", "s"),
		Description: ftsText(5, 0, "m", "d", "n"),
	}
	event.interpret()
	assert.Equal(t, int32(0), *event.Content)
	assert.Equal(t, "state_reported", event.Event)
	assert.Empty(t, event.Hostname)
	assert.Zero(t, event.Port)
}

func TestFailoverTimeFilter(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("", 3600))
	assert.Equal(t, "true", failoverTimeFilter(time.Time{}, time.Time{}))
	assert.Equal(t, "true AND h.time >= '2026-01-02T02:04:05Z'", failoverTimeFilter(at, time.Time{}))
	assert.Equal(t, "true AND h.time <= '2026-01-02T02:04:05Z'", failoverTimeFilter(time.Time{}, at))
}
