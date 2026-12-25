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

package logerrors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

// pull applies a response of sdw1 after the given time since testTime.
func pull(c *Cluster, epoch string, after time.Duration, groups ...*pb.LogErrorGroup) {
	c.Apply("sdw1", &pb.GetLogErrorsResponse{Enabled: true, Epoch: epoch, Groups: groups}, nil, testTime.Add(after))
}

// counted is a group with count records between two times since testTime.
func counted(id uint64, severity string, count int64, first, last time.Duration) *pb.LogErrorGroup {
	g := testGroup(id, "/d", severity, testTime.Add(last))
	g.FirstTime = timestamppb.New(testTime.Add(first))
	g.Count = count
	return g
}

func TestActivityCountsNewErrors(t *testing.T) {
	const minute = time.Minute
	for _, test := range []struct {
		name string
		now  time.Duration
		pull func(*Cluster)
		want int64
	}{
		{"new records of a known group", 0, func(c *Cluster) {
			pull(c, "a", -2*minute, counted(1, "ERROR", 10, -3*minute, -2*minute))
			pull(c, "a", 0, counted(1, "ERROR", 15, -3*minute, 0))
		}, 15},
		{"every severity from ERROR", 0, func(c *Cluster) {
			pull(c, "a", 0, counted(1, "WARNING", 1000, 0, 0), counted(2, "ERROR", 1, 0, 0), counted(3, "FATAL", 1, 0, 0), counted(4, "PANIC", 1, 0, 0))
		}, 3},
		{"records leave the window", 11 * minute, func(c *Cluster) {
			pull(c, "a", 0, counted(1, "ERROR", 10, 0, 0))
			pull(c, "a", 9*minute, counted(2, "ERROR", 3, 9*minute, 9*minute))
		}, 3},
		{"a long query that starts to fail", 0, func(c *Cluster) {
			pull(c, "a", -5*time.Hour, counted(1, "ERROR", 1, -5*time.Hour, -5*time.Hour))
			pull(c, "a", -5*time.Second)
			pull(c, "a", 0, counted(1, "ERROR", 201, -5*time.Hour, 0))
		}, 200},
		{"the clock of the host is ahead", 0, func(c *Cluster) {
			pull(c, "a", 0, counted(1, "ERROR", 10, 3*minute, 3*minute))
		}, 10},

		{"backlog after a restart of the coordinator", 0, func(c *Cluster) {
			pull(c, "a", 0, counted(1, "ERROR", 5000, -5*time.Hour, 0), counted(2, "ERROR", 5000, -time.Hour, -time.Hour))
		}, 0},
		{"the errors of the last minutes are known again after a restart", 0, func(c *Cluster) {
			pull(c, "a", 0, counted(1, "ERROR", 120, -4*minute, -3*minute))
		}, 120},
		{"a new epoch does not count twice", 0, func(c *Cluster) {
			pull(c, "a", -minute, counted(1, "ERROR", 60, -2*minute, -2*minute))
			pull(c, "b", 0, counted(1, "ERROR", 60, -2*minute, -2*minute), counted(9, "ERROR", 5000, -5*time.Hour, 0))
		}, 60},
		{"backlog after the agent was unreachable", 0, func(c *Cluster) {
			pull(c, "a", -time.Hour, counted(1, "ERROR", 1, -time.Hour, -time.Hour))
			c.SetFailed("sdw1", HostUnreachable, "timeout")
			pull(c, "a", 0, counted(1, "ERROR", 5000, -time.Hour, 0))
		}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := NewCluster(100, 24*time.Hour)
			test.pull(c)
			activity := c.Activity(testTime.Add(test.now))
			require.Len(t, activity, 1)
			assert.Equal(t, test.want, activity[0].Errors)
			assert.LessOrEqual(t, len(c.minutes["sdw1"]), 11, "the buckets are bounded")
		})
	}
}

func TestActivityBucketsAreBounded(t *testing.T) {
	c := NewCluster(10000, 24*time.Hour)
	for i := range 600 {
		at := time.Duration(i) * time.Minute
		pull(c, "a", at, counted(uint64(i+1), "ERROR", 1, at, at))
	}
	assert.LessOrEqual(t, len(c.minutes["sdw1"]), 10)
}

func TestActivityPanics(t *testing.T) {
	c := NewCluster(100, 24*time.Hour)
	older, latest, second, expired := counted(1, "PANIC", 1, -9*time.Minute, -9*time.Minute), counted(2, "PANIC", 1, -time.Minute, -time.Minute),
		counted(3, "PANIC", 1, -5*time.Minute, -5*time.Minute), counted(4, "PANIC", 1, -11*time.Minute, -11*time.Minute)
	second.Segindex, expired.Segindex = 1, 2
	pull(c, "a", 0, older, latest, second, expired)
	panics := c.Activity(testTime)[0].Panics
	require.Len(t, panics, 2, "one per segment")
	assert.EqualValues(t, 2, panics[0].Id)
	assert.EqualValues(t, 3, panics[1].Id)
}

func TestActivityReporting(t *testing.T) {
	c := NewCluster(100, time.Hour)
	assert.Empty(t, c.Activity(testTime))
	c.KeepHosts(map[string]Instances{"asked": nil, "disabled": nil, "gone": nil, "unread": nil, "partly": nil, "waiting": nil})
	source := []*pb.LogErrorSource{{DataDir: "/d", Error: "permission denied"}}
	c.Apply("asked", &pb.GetLogErrorsResponse{Enabled: true}, nil, testTime)
	c.Apply("disabled", &pb.GetLogErrorsResponse{}, nil, testTime)
	c.Apply("unread", &pb.GetLogErrorsResponse{Enabled: true, Error: "the first read of the server logs is not finished"}, nil, testTime)
	c.Apply("partly", &pb.GetLogErrorsResponse{Enabled: true, Sources: source}, nil, testTime)
	c.SetFailed("gone", HostUnreachable, "timeout")
	reporting := map[string]bool{}
	for _, host := range c.Activity(testTime) {
		reporting[host.Host] = host.Reporting
	}
	assert.Equal(t, map[string]bool{"asked": true, "disabled": false, "gone": false, "unread": false, "partly": true, "waiting": false}, reporting)
}
