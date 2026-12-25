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

func testGroup(id uint64, dir, severity string, last time.Time) *pb.LogErrorGroup {
	return &pb.LogErrorGroup{Id: id, DataDir: dir, Severity: severity, Count: 1, FirstTime: timestamppb.New(last), LastTime: timestamppb.New(last)}
}

func all(HostGroup) bool { return true }

func TestClusterApply(t *testing.T) {
	c := NewCluster(100, time.Hour)
	ours := Instances{"/ours": 0}
	apply := func(host, epoch string, seq uint64, groups ...*pb.LogErrorGroup) {
		c.Apply(host, &pb.GetLogErrorsResponse{
			Enabled: true, Epoch: epoch, LastSeq: seq, Groups: groups,
			Sources: []*pb.LogErrorSource{{DataDir: "/ours"}, {DataDir: "/other"}},
		}, ours, testTime)
	}
	apply("sdw1", "a", 5, testGroup(1, "/ours", "ERROR", testTime), testGroup(2, "/other", "ERROR", testTime))
	apply("sdw2", "b", 7, testGroup(1, "/ours", "ERROR", testTime))
	assert.Len(t, c.Find(all), 2, "groups of another cluster on the host are left out")
	assert.Equal(t, "a", c.NextRequest("sdw1").Epoch)
	assert.EqualValues(t, 5, c.NextRequest("sdw1").AfterSeq)

	updated := testGroup(1, "/ours", "ERROR", testTime)
	updated.Count = 9
	apply("sdw1", "a", 6, updated)
	require.Len(t, c.Find(all), 2)
	assert.Len(t, c.Find(func(g HostGroup) bool { return g.Host == "sdw1" && g.Count == 9 }), 1, "a group is replaced, not added")

	apply("sdw1", "restarted", 1, testGroup(8, "/ours", "ERROR", testTime))
	found := c.Find(func(g HostGroup) bool { return g.Host == "sdw1" })
	require.Len(t, found, 1, "groups of the old epoch are void")
	assert.EqualValues(t, 8, found[0].Id)

	hosts, _ := c.Hosts()
	require.Len(t, hosts, 2)
	assert.Equal(t, HostOK, hosts[0].State)
	assert.Len(t, hosts[0].Sources, 1)
}

func TestClusterHostStates(t *testing.T) {
	c := NewCluster(100, time.Hour)
	c.Apply("off", &pb.GetLogErrorsResponse{}, nil, testTime)
	c.Apply("denied", &pb.GetLogErrorsResponse{Enabled: true, Sources: []*pb.LogErrorSource{{DataDir: "/d", Error: "permission denied"}}}, nil, testTime)
	c.Apply("empty", &pb.GetLogErrorsResponse{Enabled: true, Sources: []*pb.LogErrorSource{{DataDir: "/other"}}}, Instances{"/d": 3}, testTime)
	c.Apply("gone", &pb.GetLogErrorsResponse{Enabled: true, Sources: []*pb.LogErrorSource{{DataDir: "/d"}}}, nil, testTime)
	c.SetFailed("gone", HostUnreachable, "timeout")
	states := map[string]HostState{}
	hosts, _ := c.Hosts()
	for _, host := range hosts {
		states[host.Host] = host.State
	}
	assert.Equal(t, map[string]HostState{"off": HostDisabled, "denied": HostProblem, "empty": HostProblem, "gone": HostUnreachable}, states)
	assert.Equal(t, testTime, hosts[len(hosts)-2].PulledAt, "the time of the last good pull stays")

	missing := hosts[1]
	require.Equal(t, "empty", missing.Host)
	require.Len(t, missing.Sources, 1, "an instance that the agent did not find is listed")
	assert.EqualValues(t, 3, missing.Sources[0].Segindex)
	assert.NotEmpty(t, missing.Sources[0].Error)

	c.KeepHosts(map[string]Instances{"off": nil})
	hosts, _ = c.Hosts()
	assert.Len(t, hosts, 1)
}

func TestClusterLimits(t *testing.T) {
	c := NewCluster(10, time.Hour)
	groups := []*pb.LogErrorGroup{testGroup(1, "/d", "PANIC", testTime.Add(-time.Minute)), testGroup(2, "/d", "ERROR", testTime.Add(-2*time.Hour))}
	for id := uint64(3); id < 20; id++ {
		groups = append(groups, testGroup(id, "/d", "WARNING", testTime))
	}
	c.Apply("sdw1", &pb.GetLogErrorsResponse{Enabled: true, Groups: groups}, nil, testTime)
	found := c.Find(all)
	assert.Len(t, found, 9)
	assert.EqualValues(t, 1, found[len(found)-1].Id, "the expired group is gone, the PANIC stays")
	_, dropped := c.Hosts()
	assert.EqualValues(t, 9, dropped)
}
