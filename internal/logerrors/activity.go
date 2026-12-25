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
	"maps"
	"slices"
	"time"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

// ActivityWindow is how far back Activity looks.
const ActivityWindow = 10 * time.Minute

// HostActivity is what the logs of one host had in the last ActivityWindow.
type HostActivity struct {
	Host string
	// Reporting is false when the last pull gave no errors, so the end of the
	// activity cannot be seen.
	Reporting bool
	// Errors counts the records of severity ERROR and above.
	Errors int64
	// Panics has the latest PANIC group of each segment.
	Panics []HostGroup
}

func oldestMinute(now time.Time) int64 {
	return now.Add(-ActivityWindow).Unix()/60 + 1
}

// countRecords adds the records of g that are new since old, the last known
// state of the group, to the minute of the latest one. old can be nil.
//
// Records that can be older than the window are left out: they are a backlog,
// from before a restart or from a time without a connection to the agent.
func (c *Cluster) countRecords(host string, old, g *pb.LogErrorGroup, lastPull, now time.Time) {
	if severityRank(g.Severity) < severityRank("ERROR") {
		return
	}
	added, since := g.Count, g.FirstTime.AsTime()
	if old != nil {
		added, since = g.Count-old.Count, old.LastTime.AsTime()
		if lastPull.After(since) {
			since = lastPull
		}
	}
	oldest := oldestMinute(now)
	// The clock of the host can be ahead.
	minute := min(g.LastTime.Seconds, now.Unix()) / 60
	if added <= 0 || since.Unix()/60 < oldest || minute < oldest {
		return
	}
	counts := c.minutes[host]
	if counts == nil {
		counts = make(map[int64]int64)
		c.minutes[host] = counts
	}
	maps.DeleteFunc(counts, func(minute, _ int64) bool { return minute < oldest })
	counts[minute] += added
}

// Activity returns the recent errors of every host of the cluster. It is empty
// until the hosts are known.
func (c *Cluster) Activity(now time.Time) []HostActivity {
	c.mu.RLock()
	defer c.mu.RUnlock()
	byHost := make(map[string]*HostActivity)
	for host := range c.expected {
		byHost[host] = &HostActivity{Host: host}
	}
	for host, status := range c.hosts {
		activity := &HostActivity{Host: host}
		byHost[host] = activity
		// With an unreadable instance the others still count. A message is
		// about the whole host.
		activity.Reporting = status.State == HostOK || status.State == HostProblem && status.Message == ""
		for minute, count := range c.minutes[host] {
			if minute >= oldestMinute(now) {
				activity.Errors += count
			}
		}
	}
	panics := make(map[string]map[int32]*pb.LogErrorGroup)
	for key, g := range c.groups {
		if g.Severity != "PANIC" || byHost[key.host] == nil || !g.LastTime.AsTime().After(now.Add(-ActivityWindow)) {
			continue
		}
		if panics[key.host] == nil {
			panics[key.host] = make(map[int32]*pb.LogErrorGroup)
		}
		if known := panics[key.host][g.Segindex]; known == nil || g.LastTime.AsTime().After(known.LastTime.AsTime()) {
			panics[key.host][g.Segindex] = g
		}
	}
	result := make([]HostActivity, 0, len(byHost))
	for host, activity := range byHost {
		for _, g := range panics[host] {
			activity.Panics = append(activity.Panics, HostGroup{Host: host, LogErrorGroup: g})
		}
		slices.SortFunc(activity.Panics, func(a, b HostGroup) int { return cmp.Compare(a.Segindex, b.Segindex) })
		result = append(result, *activity)
	}
	slices.SortFunc(result, func(a, b HostActivity) int { return cmp.Compare(a.Host, b.Host) })
	return result
}
