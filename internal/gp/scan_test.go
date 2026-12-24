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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

var scanDay = time.Date(2026, 5, 1, 1, 0, 0, 0, time.UTC)

func scanAt(day int, source, marker string, tables ...TableInfo) *DatabaseScan {
	return &DatabaseScan{
		ScannedAt: scanDay.AddDate(0, 0, day), Tables: tables,
		Activity: ActivityStatus{Source: source, Marker: marker},
	}
}

func counted(oid uint32, scans, changes int64) TableInfo {
	return TableInfo{OID: oid, ScanCount: scans, ChangeCount: changes}
}

func TestCountersShowUseBetweenScans(t *testing.T) {
	first := scanAt(0, ActivityFromCounters, "a", counted(1, 5, 9), counted(2, 5, 9))
	continueObservation(first, nil)
	assert.Equal(t, first.ScannedAt, first.Tables[0].ObservedSince)
	assert.Nil(t, first.Tables[0].LastRead, "counters of the past have no time")

	second := scanAt(1, ActivityFromCounters, "a", counted(1, 6, 9), counted(2, 5, 9), counted(3, 0, 0))
	continueObservation(second, first)
	assert.Equal(t, second.ScannedAt, *second.Tables[0].LastRead)
	assert.Nil(t, second.Tables[0].LastWrite)
	assert.Equal(t, first.ScannedAt, second.Tables[1].ObservedSince)
	assert.Nil(t, second.Tables[1].LastRead)
	assert.Equal(t, second.ScannedAt, second.Tables[2].ObservedSince, "a new table starts now")

	third := scanAt(2, ActivityFromCounters, "a", counted(1, 6, 10), counted(2, 1, 9))
	continueObservation(third, second)
	assert.Equal(t, second.ScannedAt, *third.Tables[0].LastRead, "the last read is kept")
	assert.Equal(t, third.ScannedAt, *third.Tables[0].LastWrite)
	assert.Equal(t, second.ScannedAt, third.Tables[0].UnreadSince())
	assert.Equal(t, third.ScannedAt, third.Tables[1].ObservedSince, "a smaller counter restarts the observation")
}

func TestObservationRestartsWhenDataWasLost(t *testing.T) {
	first := scanAt(0, ActivityFromExtension, "a", TableInfo{OID: 1})
	continueObservation(first, nil)
	assert.Empty(t, first.Activity.Restarted)

	next := scanAt(1, ActivityFromExtension, "a", TableInfo{OID: 1})
	continueObservation(next, first)
	assert.Equal(t, first.ScannedAt, next.Tables[0].ObservedSince)

	for name, scan := range map[string]*DatabaseScan{
		"reset":  scanAt(1, ActivityFromExtension, "b", TableInfo{OID: 1}),
		"source": scanAt(1, ActivityFromCounters, "a", TableInfo{OID: 1}),
		"full":   scanAt(1, ActivityFromExtension, "a", TableInfo{OID: 1}),
	} {
		scan.Activity.Overflow = name == "full"
		continueObservation(scan, first)
		assert.NotEmpty(t, scan.Activity.Restarted, name)
		assert.Equal(t, scan.ScannedAt, scan.Activity.ObservedSince, name)
		assert.Equal(t, scan.ScannedAt, scan.Tables[0].ObservedSince, name)
	}

	first.Activity.RecordsLost = true
	last := scanAt(2, ActivityFromExtension, "a", TableInfo{OID: 1})
	continueObservation(last, first)
	assert.Equal(t, last.ScannedAt, last.Tables[0].ObservedSince, "the scan of another database saw the overflow")
}

func TestNewTableIsObservedSinceItsCreation(t *testing.T) {
	first := scanAt(0, ActivityFromExtension, "a")
	continueObservation(first, nil)
	created := scanDay.Add(5 * time.Hour)
	next := scanAt(1, ActivityFromExtension, "a", TableInfo{OID: 1, CreatedAt: &created})
	continueObservation(next, first)
	assert.Equal(t, created, next.Tables[0].ObservedSince)
}

func TestRelaccessState(t *testing.T) {
	for want, setup := range map[string]activitySetup{
		RelaccessActive:       {Available: true, Loaded: true, Installed: true, Enabled: true},
		RelaccessDisabled:     {Available: true, Loaded: true, Installed: true},
		RelaccessNotInstalled: {Available: true, Loaded: true, Enabled: true},
		RelaccessNotLoaded:    {Available: true, Installed: true},
		RelaccessNotAvailable: {},
	} {
		assert.Equal(t, want, setup.state())
	}
}

func TestSchemaSizes(t *testing.T) {
	scan := &DatabaseScan{
		Database: "shop",
		Tables: []TableInfo{
			{Schema: "a", TableBytes: 10, IndexBytes: 1}, {Schema: "b", TableBytes: 50}, {Schema: "a", TableBytes: 5},
		},
		Rest: []SchemaRest{{Schema: "a", Tables: 3, TableBytes: 100}, {Schema: "c", Tables: 1, TableBytes: 1}},
	}
	assert.Equal(t, []StorageSchema{
		{Database: "shop", Schema: "a", TableBytes: 115, IndexBytes: 1},
		{Database: "shop", Schema: "b", TableBytes: 50},
		{Database: "shop", Schema: "c", TableBytes: 1},
	}, scan.SchemaSizes())
}

func TestLockedTablesKeepTheirSize(t *testing.T) {
	previous := &DatabaseScan{Tables: []TableInfo{{OID: 1, TableBytes: 50}, {OID: 2, TableBytes: 30}}}
	found := []TableInfo{{OID: 2, TableBytes: 40}, {OID: 3, TableBytes: 70}}
	assert.Equal(t, []TableInfo{{OID: 3, TableBytes: 70}, {OID: 2, TableBytes: 40}}, addLockedTables(slices.Clone(found), nil, nil))
	tables := addLockedTables(found, previous, []uint32{1, 9})
	assert.Equal(t, []TableInfo{{OID: 3, TableBytes: 70}, {OID: 1, TableBytes: 50}, {OID: 2, TableBytes: 40}}, tables)
}

func TestLockedTablesAreCountedWithTheirPartitionedTable(t *testing.T) {
	locked := []lockedRelation{{OID: 11, Root: 1}, {OID: 1, Root: 1}, {OID: 12, Root: 1}, {OID: 5, Root: 5}}
	oids, tables := splitLocked(locked)
	assert.Equal(t, []uint32{11, 1, 12, 5}, oids)
	assert.Equal(t, 2, tables)
}
