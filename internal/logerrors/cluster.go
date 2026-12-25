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
	"cmp"
	"slices"
	"sync"
	"time"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

// HostState tells whether the errors of a host can be trusted to be complete.
type HostState string

const (
	HostOK          HostState = "ok"
	HostProblem     HostState = "problem"     // the agent reports an unreadable log or no instance
	HostDisabled    HostState = "disabled"    // log_errors.enabled is false on that host
	HostUnsupported HostState = "unsupported" // the agent is older than this feature
	HostUnreachable HostState = "unreachable"
)

// HostStatus is the result of the last pull from one host.
type HostStatus struct {
	Host          string
	State         HostState
	Message       string
	PulledAt      time.Time // last pull that worked
	DroppedGroups uint64
	Sources       []*pb.LogErrorSource
}

// HostGroup is a group and the host it comes from.
type HostGroup struct {
	Host string
	// Epoch of the agent that made the group. Find leaves it empty: memory has
	// only one epoch of a host.
	Epoch string
	*pb.LogErrorGroup
}

// OwnedBy reports whether the group is part of a query of user. A group that
// does not name its user belongs to nobody.
func (g HostGroup) OwnedBy(user string) bool {
	return g.Ssid > 0 && len(g.Samples) > 0 &&
		!slices.ContainsFunc(g.Samples, func(s *pb.LogErrorSample) bool { return s.User != user })
}

type clusterKey struct {
	host string
	id   uint64
}

type cursor struct {
	epoch string
	seq   uint64
}

// Cluster is the view of all hosts that the coordinator keeps in memory. After
// a restart it is filled again from the agents.
type Cluster struct {
	maxGroups int
	retention time.Duration

	mu      sync.RWMutex
	groups  map[clusterKey]*pb.LogErrorGroup // never changed in place
	cursors map[string]cursor
	hosts   map[string]*HostStatus
	dropped uint64
	// expected has the hosts of the cluster, also those not asked yet.
	expected map[string]Instances
	// minutes counts the recent errors per host and minute, see countRecords.
	minutes  map[string]map[int64]int64
	onChange []func([]HostGroup)
}

func NewCluster(maxGroups int, retention time.Duration) *Cluster {
	return &Cluster{
		maxGroups: maxGroups,
		retention: retention,
		groups:    make(map[clusterKey]*pb.LogErrorGroup),
		cursors:   make(map[string]cursor),
		hosts:     make(map[string]*HostStatus),
		minutes:   make(map[string]map[int64]int64),
	}
}

// OnChange calls f with every group that is known now, and then with the groups
// that a pull changed. f must not wait for anything and must not change them.
func (c *Cluster) OnChange(f func([]HostGroup)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onChange = append(c.onChange, f)
	known := make([]HostGroup, 0, len(c.groups))
	for key, g := range c.groups {
		known = append(known, HostGroup{key.host, c.cursors[key.host].epoch, g})
	}
	f(known)
}

// HoldsSince returns the time from which on the errors are kept in memory.
func (c *Cluster) HoldsSince(now time.Time) time.Time {
	return now.Add(-c.retention)
}

// NextRequest returns the request for what is new on a host.
func (c *Cluster) NextRequest(host string) *pb.GetLogErrorsReq {
	c.mu.RLock()
	defer c.mu.RUnlock()
	at := c.cursors[host]
	return &pb.GetLogErrorsReq{Epoch: at.epoch, AfterSeq: at.seq}
}

// Instances are the data directories of this cluster on one host, with their
// content. nil means that they are not known.
type Instances map[string]int32

// Apply merges a response. Data of an instance that is not in want belongs to
// another cluster on the host and is ignored.
func (c *Cluster) Apply(host string, response *pb.GetLogErrorsResponse, want Instances, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := &HostStatus{Host: host, State: HostOK, PulledAt: now, DroppedGroups: response.DroppedGroups}
	var lastPull time.Time
	if last := c.hosts[host]; last != nil {
		lastPull = last.PulledAt
	}
	c.hosts[host] = status
	if !response.Enabled {
		status.State = HostDisabled
		return
	}
	if c.cursors[host].epoch != response.Epoch {
		for key := range c.groups {
			if key.host == host {
				delete(c.groups, key)
			}
		}
		// The agent sends everything again.
		delete(c.minutes, host)
	}
	c.cursors[host] = cursor{response.Epoch, response.LastSeq}
	ours := func(dir string) bool {
		_, ok := want[dir]
		return ok || want == nil
	}
	changed := make([]HostGroup, 0, len(response.Groups))
	for _, g := range response.Groups {
		if ours(g.DataDir) && g.FirstTime != nil && g.LastTime != nil {
			key := clusterKey{host, g.Id}
			c.countRecords(host, c.groups[key], g, lastPull, now)
			c.groups[key] = g
			changed = append(changed, HostGroup{host, response.Epoch, g})
		}
	}
	for _, f := range c.onChange {
		f(changed)
	}
	for _, source := range response.Sources {
		if ours(source.DataDir) {
			status.Sources = append(status.Sources, source)
			if source.Error != "" {
				status.State = HostProblem
			}
		}
	}
	if response.Error != "" {
		status.State, status.Message = HostProblem, response.Error
	} else {
		for dir, content := range want {
			if !slices.ContainsFunc(status.Sources, func(s *pb.LogErrorSource) bool { return s.DataDir == dir }) {
				status.State = HostProblem
				status.Sources = append(status.Sources, &pb.LogErrorSource{
					DataDir: dir, Segindex: content, Error: "the agent has not seen this instance running",
				})
			}
		}
	}
	slices.SortFunc(status.Sources, func(a, b *pb.LogErrorSource) int {
		return cmp.Or(cmp.Compare(a.Segindex, b.Segindex), cmp.Compare(a.DataDir, b.DataDir))
	})
	expire(c.groups, now.Add(-c.retention))
	if len(c.groups) > c.maxGroups {
		c.dropped += uint64(evict(c.groups, c.maxGroups*9/10))
	}
}

// SetFailed records a pull that did not work. The groups of the host stay.
func (c *Cluster) SetFailed(host string, state HostState, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	status := &HostStatus{Host: host, State: state, Message: message}
	if last := c.hosts[host]; last != nil {
		status.PulledAt = last.PulledAt
		status.Sources = last.Sources
		status.DroppedGroups = last.DroppedGroups
	}
	c.hosts[host] = status
}

// KeepHosts sets the hosts of the cluster and forgets the status of those that
// left it.
func (c *Cluster) KeepHosts(hosts map[string]Instances) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expected = hosts
	for host := range c.hosts {
		if _, ok := hosts[host]; !ok {
			delete(c.hosts, host)
			delete(c.cursors, host)
			delete(c.minutes, host)
		}
	}
}

// Hosts returns the status of every host, and how many groups the coordinator
// itself removed because of its size limit.
func (c *Cluster) Hosts() ([]HostStatus, uint64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make([]HostStatus, 0, len(c.hosts))
	for _, status := range c.hosts {
		result = append(result, *status)
	}
	slices.SortFunc(result, func(a, b HostStatus) int { return cmp.Compare(a.Host, b.Host) })
	return result, c.dropped
}

// Find returns the matching groups, newest first. They must not be changed.
func (c *Cluster) Find(match func(HostGroup) bool) []HostGroup {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var result []HostGroup
	for key, g := range c.groups {
		if group := (HostGroup{Host: key.host, LogErrorGroup: g}); match(group) {
			result = append(result, group)
		}
	}
	slices.SortFunc(result, func(a, b HostGroup) int {
		return cmp.Or(b.LastTime.AsTime().Compare(a.LastTime.AsTime()), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Id, b.Id))
	})
	return result
}
