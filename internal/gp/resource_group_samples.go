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
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

// ResourceGroupSample is the usage of one resource group. A sample with an
// empty Hostname has the cluster-wide query counts; the others have the usage
// on one host, averaged over its primary segments like
// gp_toolkit.gp_resgroup_status_per_host.
type ResourceGroupSample struct {
	GroupName     string
	Hostname      string
	CPUUsage      *float64
	MemoryUsageMB *float64
	NumRunning    *int64
	NumQueueing   *int64
}

// The gp_toolkit views for counts and for usage each call
// pg_resgroup_get_status, which dispatches to all segments and takes at least
// 0.3 seconds. Reading the function gives both with one call.
const resourceGroupStatusQ = `SELECT r.rsgname::text AS group_name,
       s.num_running::bigint AS num_running,
       s.num_queueing::bigint AS num_queueing,
       COALESCE(s.cpu_usage::text, '{}') AS cpu_usage,
       COALESCE(s.memory_usage::text, '{}') AS memory_usage
FROM pg_catalog.pg_resgroup_get_status(NULL) AS s
JOIN pg_catalog.pg_resgroup AS r ON r.oid = s.groupid`

type resourceGroupStatusRow struct {
	GroupName   string `db:"group_name"`
	NumRunning  int64  `db:"num_running"`
	NumQueueing int64  `db:"num_queueing"`
	// JSON objects from segment id to value.
	CPUUsage    string `db:"cpu_usage"`
	MemoryUsage string `db:"memory_usage"`
}

// The query makes every segment measure for about 0.3 seconds, so all pages and
// the archive share one result, and two measurements never run at once.
var resourceGroupUsage = NewSnapshotCache(resourceGroupUsageTTL, 15*time.Second, getResourceGroupSamples)

const resourceGroupUsageTTL = 30 * time.Second

// MeasureResourceGroups reads the current usage of all resource groups. Call
// it only when the cluster uses resource groups.
func MeasureResourceGroups(ctx context.Context) ([]ResourceGroupSample, error) {
	result, err := resourceGroupUsage.Get(ctx, true)
	return result.Value, err
}

// RecentResourceGroupUsage returns usage that was measured at most a minute
// ago, and the time of the measurement.
func RecentResourceGroupUsage(ctx context.Context) ([]ResourceGroupSample, time.Time, error) {
	result, ok := resourceGroupUsage.Peek()
	if ok && time.Since(result.LoadedAt) < 2*resourceGroupUsageTTL {
		return result.Value, result.LoadedAt, nil
	}
	result, err := resourceGroupUsage.Get(ctx, true)
	return result.Value, result.LoadedAt, err
}

// ForgetResourceGroupUsage makes the next reader measure again, because a group
// that was dropped and created again has the same name.
func ForgetResourceGroupUsage() {
	resourceGroupUsage.Invalidate()
}

func getResourceGroupSamples(ctx context.Context) ([]ResourceGroupSample, error) {
	if db == nil {
		return nil, fmt.Errorf("internal - DB not initialized")
	}
	var rows []resourceGroupStatusRow
	if err := db.ExecQueryNoRetry(ctx, resourceGroupStatusQ, &rows); err != nil {
		return nil, err
	}
	return resourceGroupSamples(rows, segmentHosts())
}

func segmentHosts() map[int32]string {
	hosts := make(map[int32]string)
	for hostname, segments := range storage.GetConfiguredHostSegments() {
		for _, segindex := range segments {
			hosts[segindex] = hostname
		}
	}
	return hosts
}

func resourceGroupSamples(rows []resourceGroupStatusRow, hosts map[int32]string) ([]ResourceGroupSample, error) {
	samples := make([]ResourceGroupSample, 0, len(rows)*(len(hosts)+1))
	for i := range rows {
		row := &rows[i]
		samples = append(samples, ResourceGroupSample{
			GroupName: row.GroupName, NumRunning: &row.NumRunning, NumQueueing: &row.NumQueueing,
		})
		cpu, err := averageByHost(row.CPUUsage, hosts)
		if err != nil {
			return nil, fmt.Errorf("cpu_usage of group %s: %w", row.GroupName, err)
		}
		memory, err := averageByHost(row.MemoryUsage, hosts)
		if err != nil {
			return nil, fmt.Errorf("memory_usage of group %s: %w", row.GroupName, err)
		}
		names := make([]string, 0, len(cpu))
		for hostname := range cpu {
			names = append(names, hostname)
		}
		for hostname := range memory {
			if _, ok := cpu[hostname]; !ok {
				names = append(names, hostname)
			}
		}
		sort.Strings(names)
		for _, hostname := range names {
			samples = append(samples, ResourceGroupSample{
				GroupName: row.GroupName, Hostname: hostname,
				CPUUsage: cpu[hostname], MemoryUsageMB: memory[hostname],
			})
		}
	}
	return samples, nil
}

func averageByHost(document string, hosts map[int32]string) (map[string]*float64, error) {
	var bySegment map[string]float64
	if err := json.Unmarshal([]byte(document), &bySegment); err != nil {
		return nil, err
	}
	sums, counts := make(map[string]float64), make(map[string]int)
	for segment, value := range bySegment {
		segindex, err := strconv.ParseInt(segment, 10, 32)
		if err != nil {
			return nil, err
		}
		hostname, ok := hosts[int32(segindex)]
		if !ok {
			continue
		}
		sums[hostname] += value
		counts[hostname]++
	}
	averages := make(map[string]*float64, len(sums))
	for hostname, sum := range sums {
		average := sum / float64(counts[hostname])
		averages[hostname] = &average
	}
	return averages, nil
}
