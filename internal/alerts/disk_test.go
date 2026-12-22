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

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func diskHarness(t *testing.T, channels ...config.NotificationChannelConfig) *harness {
	cfg := notifyConfig(t, channels...)
	cfg.ResolveFor = 30 * time.Second
	cfg.HostDiskHigh = config.AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 85, For: 5 * time.Minute}
	cfg.HostDiskCritical = config.AlertRuleConfig{Enabled: true, Severity: "critical", Threshold: 95, For: time.Minute}
	return newHarness(t, cfg, nil)
}

// hold keeps the state for d, evaluating every 15 seconds.
func (h *harness) hold(t *testing.T, state clusterState, d time.Duration) {
	t.Helper()
	for range int(d / (15 * time.Second)) {
		h.clock.Advance(15 * time.Second)
		h.evaluate(t, state)
	}
}

func (h *harness) sent() [][]string {
	h.clock.Advance(time.Minute)
	h.deliver()
	return h.fakes[h.channels[0].cfg.Name].take()
}

func disk(percent uint64) clusterState {
	return clusterState{diskPercent: map[string]uint64{"sdw1": percent}}
}

func TestDiskUsedPercentIgnoresReservedSpace(t *testing.T) {
	assert.InDelta(t, 90, DiskSample{UsedBytes: 90, AvailableBytes: 10}.UsedPercent(), 0.001)
	assert.Zero(t, DiskSample{}.UsedPercent())
}

func TestDiskOneAlertPerHostAndMount(t *testing.T) {
	h := diskHarness(t, webhookChannel("a"))
	h.cfg.HostDiskHigh.For = 0
	require.NoError(t, h.Evaluate(Snapshot{Time: h.clock.Now(), Disks: []DiskSample{
		{Hostname: "sdw1", MountPoint: "/", UsedBytes: 90, AvailableBytes: 10},
		{Hostname: "sdw1", MountPoint: "/data", UsedBytes: 85, AvailableBytes: 15},
		{Hostname: "sdw2", MountPoint: "/data", UsedBytes: 84, AvailableBytes: 16},
	}}))
	assert.Len(t, h.Snapshot().Active, 2)
}

func TestDiskHandoverSendsNoResolvedUntilRecovery(t *testing.T) {
	h := diskHarness(t, webhookChannel("a"))
	h.hold(t, disk(90), 6*time.Minute)
	assert.Equal(t, [][]string{{"fired host_disk_high"}}, h.sent())
	id := h.Snapshot().Active[0].ID
	_, err := h.Acknowledge(id, "dba")
	require.NoError(t, err)

	h.hold(t, disk(97), 45*time.Second)
	assert.Equal(t, "host_disk_high", h.Snapshot().Active[0].RuleID, "the critical rule waits for one minute")
	h.hold(t, disk(97), 45*time.Second)
	active := h.Snapshot().Active
	require.Len(t, active, 1)
	assert.Equal(t, id, active[0].ID)
	assert.Equal(t, "host_disk_critical", active[0].RuleID)
	assert.Nil(t, active[0].AcknowledgedAt, "the acknowledgement was for the warning")
	assert.Equal(t, [][]string{{"escalated host_disk_critical"}}, h.sent())

	h.hold(t, disk(90), 2*time.Minute)
	active = h.Snapshot().Active
	require.Len(t, active, 1)
	assert.Equal(t, "host_disk_high", active[0].RuleID)
	assert.Equal(t, "warning", active[0].Severity)
	assert.Empty(t, h.sent(), "the disk is still too full")

	h.hold(t, disk(50), time.Minute)
	assert.Empty(t, h.Snapshot().Active)
	assert.Equal(t, [][]string{{"resolved host_disk_high"}}, h.sent())
}

func TestDiskCriticalFiresAloneAndReachesFilteredChannels(t *testing.T) {
	channel := webhookChannel("a")
	channel.Rules = []string{"host_disk_critical"}
	h := diskHarness(t, channel)
	h.hold(t, disk(97), 10*time.Minute)
	assert.Len(t, h.Snapshot().Active, 1)
	assert.Equal(t, [][]string{{"fired host_disk_critical"}}, h.sent())
	h.hold(t, disk(90), 2*time.Minute)
	h.hold(t, disk(50), time.Minute)
	assert.Equal(t, [][]string{{"resolved host_disk_high"}}, h.sent(), "a channel that was told gets the all-clear")
}

func TestDiskWarningWorksWhenCriticalRuleIsOff(t *testing.T) {
	h := diskHarness(t, webhookChannel("a"))
	h.cfg.HostDiskCritical.Enabled = false
	h.hold(t, disk(99), 6*time.Minute)
	assert.Equal(t, [][]string{{"fired host_disk_high"}}, h.sent())
}

func TestDiskAlertSurvivesMissingData(t *testing.T) {
	segments := []SegmentSample{{DBID: 1, Content: 0, Role: "m", Status: "u", Hostname: "sdw1"}, {DBID: 2, Content: 0, Role: "p", Status: "u", Hostname: "sdw2"}}
	ok := DiskSample{Hostname: "sdw2", MountPoint: "/data", UsedBytes: 10, AvailableBytes: 90}
	root := DiskSample{Hostname: "sdw1", MountPoint: "/", UsedBytes: 10, AvailableBytes: 90}
	for name, tc := range map[string]struct {
		snapshot Snapshot
		after    time.Duration
		want     int
	}{
		"host does not report":          {Snapshot{Segments: segments, Disks: []DiskSample{ok}}, time.Hour, 1},
		"no host reports":               {Snapshot{Segments: segments}, time.Hour, 1},
		"cluster unknown":               {Snapshot{Disks: []DiskSample{ok}}, time.Hour, 1},
		"stale data":                    {Snapshot{Segments: segments, UnavailableRules: []string{"host_disk_high", "host_disk_critical"}}, time.Hour, 1},
		"mount skipped for a while":     {Snapshot{Segments: segments, Disks: []DiskSample{ok, root}}, 5 * time.Minute, 1},
		"mount gone":                    {Snapshot{Segments: segments, Disks: []DiskSample{ok, root}}, 15 * time.Minute, 0},
		"host removed from the cluster": {Snapshot{Segments: segments[1:], Disks: []DiskSample{ok}}, 2 * time.Minute, 0},
	} {
		t.Run(name, func(t *testing.T) {
			h := diskHarness(t, webhookChannel("a"))
			h.hold(t, disk(97), 2*time.Minute)
			require.Len(t, h.Snapshot().Active, 1)
			for range int(tc.after / (15 * time.Second)) {
				h.clock.Advance(15 * time.Second)
				tc.snapshot.Time = h.clock.Now()
				require.NoError(t, h.Evaluate(tc.snapshot))
			}
			assert.Len(t, h.Snapshot().Active, tc.want)
		})
	}
}
