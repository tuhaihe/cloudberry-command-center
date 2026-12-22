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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/apache/cloudberry-command-center/internal/config"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// fakeSender records messages and returns the scripted result.
type fakeSender struct {
	mu       sync.Mutex
	messages []message
	err      error
}

func (f *fakeSender) send(_ context.Context, msg message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, msg)
	return f.err
}

func (f *fakeSender) setError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// take returns "eventType:title-or-repeat" lists per message and forgets them.
func (f *fakeSender) take() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, msg := range f.messages {
		var types []string
		for _, event := range msg.Events {
			label := event.Type
			if event.Repeat {
				label = "repeat"
			}
			types = append(types, label+" "+event.Alert.RuleID)
		}
		out = append(out, types)
	}
	f.messages = nil
	return out
}

func webhookChannel(name string) config.NotificationChannelConfig {
	return config.NotificationChannelConfig{
		Name: name, Type: config.NotificationWebhook, MinSeverity: "warning",
		URLEnv: "URL_" + name, Timeout: 10 * time.Second,
	}
}

func notifyConfig(t *testing.T, channels ...config.NotificationChannelConfig) config.AlertsConfig {
	cfg := testAlertsConfig(t)
	cfg.SegmentDown.Enabled = true
	cfg.HostCPUHigh = config.AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 90}
	cfg.Notifications = config.DefaultNotificationsConfig()
	cfg.Notifications.Channels = channels
	return cfg
}

func env(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func anyEnv(string) (string, bool) { return "http://127.0.0.1:1/hook", true }

type harness struct {
	*Service
	clock *fakeClock
	fakes map[string]*fakeSender
}

// newHarness builds a service whose channels use fake senders.
func newHarness(t *testing.T, cfg config.AlertsConfig, clock *fakeClock) *harness {
	t.Helper()
	if clock == nil {
		clock = &fakeClock{t: time.Unix(1700000000, 0)}
	}
	h := &harness{Service: NewService(cfg, zap.NewNop().Sugar()), clock: clock, fakes: map[string]*fakeSender{}}
	h.now = clock.Now
	require.NoError(t, h.ConfigureNotifications("prod", anyEnv))
	for _, c := range h.channels {
		fake := &fakeSender{}
		c.sender = fake
		h.fakes[c.cfg.Name] = fake
	}
	return h
}

func (h *harness) deliver() time.Duration { return h.deliverDue(context.Background(), h.channels[0]) }

type clusterState struct {
	segmentsDown []int32
	hotHosts     []string
	// diskPercent is the usage of /data per host; a host that is absent sent
	// no data.
	diskPercent map[string]uint64
}

func (h *harness) evaluate(t *testing.T, state clusterState) {
	t.Helper()
	require.NoError(t, h.Evaluate(snapshotOf(h.clock.Now(), state)))
}

func snapshotOf(at time.Time, state clusterState) Snapshot {
	snapshot := Snapshot{Time: at}
	for _, id := range state.segmentsDown {
		snapshot.Segments = append(snapshot.Segments, SegmentSample{DBID: id, Content: id, Role: "p", Status: "d", Hostname: "sdw1"})
	}
	for _, host := range state.hotHosts {
		snapshot.Hosts = append(snapshot.Hosts, HostSample{Hostname: host, CPUPercent: 95})
	}
	for host, percent := range state.diskPercent {
		snapshot.Disks = append(snapshot.Disks, DiskSample{Hostname: host, MountPoint: "/data", UsedBytes: percent << 30, AvailableBytes: (100 - percent) << 30})
	}
	return snapshot
}

func readState(t *testing.T, cfg config.AlertsConfig) persistedState {
	t.Helper()
	data, err := os.ReadFile(cfg.StateFile)
	require.NoError(t, err)
	var state persistedState
	require.NoError(t, json.Unmarshal(data, &state))
	return state
}

func TestConfigRuleIDsMatchCatalog(t *testing.T) {
	known := config.DefaultAlertsConfig().RulesByID()
	require.Len(t, known, len(ruleOrder))
	for _, id := range ruleOrder {
		assert.Contains(t, known, id)
	}
}

func TestFirstCriticalIsImmediateAndTheRestIsGrouped(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	fake := h.fakes["a"]

	// A warning waits for the group.
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}})
	assert.Equal(t, 30*time.Second, h.deliver())
	assert.Empty(t, fake.take())

	// The first critical goes out at once and takes the warning along.
	h.clock.Advance(5 * time.Second)
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}, segmentsDown: []int32{1, 2}})
	assert.Zero(t, h.deliver())
	assert.Equal(t, [][]string{{"fired host_cpu_high", "fired segment_down", "fired segment_down"}}, fake.take())

	// More criticals within 30s are collected.
	h.clock.Advance(10 * time.Second)
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}, segmentsDown: []int32{1, 2, 3}})
	assert.Equal(t, 20*time.Second, h.deliver())
	h.clock.Advance(10 * time.Second)
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}, segmentsDown: []int32{1, 2, 3, 4}})
	assert.Equal(t, 10*time.Second, h.deliver())
	assert.Empty(t, fake.take())
	h.clock.Advance(10 * time.Second)
	h.deliver()
	assert.Equal(t, [][]string{{"fired segment_down", "fired segment_down"}}, fake.take())
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)
}

func TestWarningFlushDoesNotDelayFirstCritical(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}})
	h.clock.Advance(30 * time.Second)
	h.deliver()
	require.Len(t, h.fakes["a"].take(), 1)
	h.clock.Advance(time.Second)
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}, segmentsDown: []int32{1}})
	h.deliver()
	assert.Equal(t, [][]string{{"fired segment_down"}}, h.fakes["a"].take())
}

func TestEscalationMinSeverityRulesAndResolve(t *testing.T) {
	critical := webhookChannel("critical")
	critical.MinSeverity = "critical"
	other := webhookChannel("other")
	other.Rules = []string{"segment_down"}
	quiet := webhookChannel("quiet")
	no := false
	quiet.SendResolved = &no
	h := newHarness(t, notifyConfig(t, critical, other, quiet), nil)
	flush := func() map[string][][]string {
		h.clock.Advance(time.Minute)
		out := map[string][][]string{}
		for _, c := range h.channels {
			h.deliverDue(context.Background(), c)
			out[c.cfg.Name] = h.fakes[c.cfg.Name].take()
		}
		return out
	}
	hot := clusterState{hotHosts: []string{"sdw1"}}
	h.evaluate(t, hot)
	got := flush()
	assert.Empty(t, got["critical"])
	assert.Empty(t, got["other"])
	assert.Equal(t, [][]string{{"fired host_cpu_high"}}, got["quiet"])

	h.cfg.HostCPUHigh.Severity = "critical"
	h.evaluate(t, hot)
	h.evaluate(t, hot)
	got = flush()
	assert.Equal(t, [][]string{{"escalated host_cpu_high"}}, got["critical"])
	assert.Empty(t, got["other"])
	assert.Equal(t, [][]string{{"escalated host_cpu_high"}}, got["quiet"])

	h.evaluate(t, clusterState{})
	got = flush()
	assert.Equal(t, [][]string{{"resolved host_cpu_high"}}, got["critical"])
	assert.Empty(t, got["other"])
	assert.Empty(t, got["quiet"], "send_resolved: false")
	assert.Empty(t, h.notify.Notified)
}

func TestRepeatOnlyUnacknowledgedCritical(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	fake := h.fakes["a"]
	state := clusterState{hotHosts: []string{"sdw1"}, segmentsDown: []int32{1}}
	h.evaluate(t, state)
	h.deliver()
	first := h.fakes["a"].messages[0].Events
	fake.take()

	h.clock.Advance(4*time.Hour - time.Second)
	h.evaluate(t, state)
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)

	h.clock.Advance(time.Second)
	h.evaluate(t, state)
	h.clock.Advance(30 * time.Second)
	h.deliver()
	require.Len(t, fake.messages, 1)
	repeat := fake.messages[0].Events
	require.Len(t, repeat, 1, "the warning is not repeated")
	assert.True(t, repeat[0].Repeat)
	assert.Equal(t, eventFired, repeat[0].Type)
	for _, event := range first {
		assert.NotEqual(t, event.EventID, repeat[0].EventID, "receivers would drop a known id")
	}
	fake.take()

	// Acknowledging removes a reminder that is still queued and stops more.
	h.clock.Advance(4 * time.Hour)
	h.evaluate(t, state)
	require.Equal(t, 1, h.Snapshot().Notifications[0].Pending)
	_, err := h.Acknowledge(repeat[0].Alert.ID, "alice")
	require.NoError(t, err)
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)
	h.clock.Advance(8 * time.Hour)
	h.evaluate(t, state)
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)
}

func TestRepeatDisabledAndNotPiledUpWhileDown(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	h := newHarness(t, cfg, nil)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.clock.Advance(5 * time.Hour)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	assert.Equal(t, 1, h.Snapshot().Notifications[0].Pending, "undelivered alert needs no reminder")

	cfg = notifyConfig(t, webhookChannel("a"))
	cfg.Notifications.RepeatInterval = 0
	h = newHarness(t, cfg, nil)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.deliver()
	h.clock.Advance(48 * time.Hour)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)
}

func TestBackoffScheduleAndExpiry(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	fake := h.fakes["a"]
	fake.setError(&DeliveryError{text: "webhook: HTTP 503"})
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	start := h.clock.Now()
	for i, want := range []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
		require.Equal(t, want, h.deliver(), "attempt %d", i+1)
		require.Len(t, fake.take(), 1)
		h.clock.Advance(want - time.Second)
		require.Equal(t, time.Second, h.deliver(), "too early")
		require.Empty(t, fake.take())
		h.clock.Advance(time.Second)
	}
	status := h.Snapshot().Notifications[0]
	assert.Equal(t, 1, status.Pending)
	assert.Equal(t, "webhook: HTTP 503", status.LastError)
	assert.Nil(t, status.LastSuccessAt)

	h.clock.Advance(start.Add(maxEventAge).Sub(h.clock.Now()))
	h.deliver()
	assert.Empty(t, fake.take(), "expired events are not sent")
	status = h.Snapshot().Notifications[0]
	assert.Equal(t, 0, status.Pending)
	assert.Equal(t, uint64(1), status.Dropped)
}

func TestNewCriticalShortensBackoff(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	fake := h.fakes["a"]
	fake.setError(&DeliveryError{text: "down"})
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	for h.deliver() < 15*time.Minute {
		h.clock.Advance(h.deliver())
	}
	fake.take()
	fake.setError(nil)
	h.clock.Advance(time.Minute)
	h.evaluate(t, clusterState{segmentsDown: []int32{1, 2}})
	h.deliver()
	assert.Equal(t, [][]string{{"fired segment_down", "fired segment_down"}}, fake.take())
	assert.Zero(t, h.channels[0].failures)
}

func TestPermanentFailureIsDroppedNotRetried(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	h := newHarness(t, cfg, nil)
	h.fakes["a"].setError(webhookStatusError(http.StatusBadRequest))
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.deliver()
	status := h.Snapshot().Notifications[0]
	assert.Equal(t, 0, status.Pending)
	assert.Equal(t, uint64(1), status.Dropped)
	assert.Equal(t, "webhook: HTTP 400", status.LastError)
	assert.Empty(t, readState(t, cfg).Outbox["a"])
}

func TestQueueCapDropOrder(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	c := h.channels[0]
	add := func(id, eventType, severity string) {
		h.enqueueLocked(c, outboxEvent{EventID: id, Type: eventType, Alert: Alert{ID: id, Severity: severity}, CreatedAt: h.clock.Now()})
	}
	ids := func() map[string]bool {
		out := map[string]bool{}
		for _, event := range h.notify.Outbox["a"] {
			out[event.EventID] = true
		}
		return out
	}
	add("critical-old", eventFired, "critical")
	add("warning-old", eventFired, "warning")
	add("resolved-old", eventResolved, "critical")
	add("resolved-new", eventResolved, "warning")
	for i := range maxChannelEvents - 4 {
		add(fmt.Sprint("fill-", i), eventFired, "critical")
	}
	require.Len(t, h.notify.Outbox["a"], maxChannelEvents)
	for i, gone := range []string{"resolved-old", "resolved-new", "warning-old", "critical-old"} {
		require.True(t, ids()[gone])
		add(fmt.Sprint("more-", i), eventFired, "critical")
		assert.False(t, ids()[gone], gone)
		assert.Len(t, h.notify.Outbox["a"], maxChannelEvents)
	}
	assert.Equal(t, uint64(4), h.Snapshot().Notifications[0].Dropped)
}

func TestRestartBeforeSendingStillDelivers(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	clock := &fakeClock{t: time.Unix(1700000000, 0)}
	h := newHarness(t, cfg, clock)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})

	// The alert and its event are in the same file; nothing was sent.
	saved := readState(t, cfg)
	require.Len(t, saved.Active, 1)
	require.Len(t, saved.Outbox["a"], 1)
	require.Empty(t, h.fakes["a"].take())

	restarted := newHarness(t, cfg, clock)
	restarted.deliver()
	require.Len(t, restarted.fakes["a"].messages, 1)
	event := restarted.fakes["a"].messages[0].Events[0]
	assert.Equal(t, saved.Outbox["a"][0].EventID, event.EventID)

	// Success is saved: the next start sends nothing.
	assert.Empty(t, readState(t, cfg).Outbox["a"])
	again := newHarness(t, cfg, clock)
	again.deliver()
	assert.Empty(t, again.fakes["a"].take())
	assert.NotNil(t, again.Snapshot().Notifications[0].LastSuccessAt)

	// The alert is still known, so its end is reported.
	again.evaluate(t, clusterState{})
	clock.Advance(time.Minute)
	again.deliver()
	assert.Equal(t, [][]string{{"resolved segment_down"}}, again.fakes["a"].take())
}

const oldStateFile = `{
  "version": 1,
  "active": [
    {"id":"alert-000007","ruleId":"segment_down","ruleName":"Segment down","severity":"critical",
     "fingerprint":"segment_down:dbid=1","title":"Segment 1 (p) is down","detail":"x","target":"content=1",
     "startedAt":"2023-11-14T00:00:00Z","firedAt":"2023-11-14T00:00:00Z","lastSeenAt":"2023-11-14T00:00:00Z"},
    {"id":"alert-000008","ruleId":"host_cpu_high","ruleName":"Host CPU high","severity":"warning",
     "fingerprint":"host_cpu_high:host=sdw1","title":"Host sdw1 CPU 95.0%","detail":"x","target":"host=sdw1",
     "startedAt":"2023-11-14T00:00:00Z","firedAt":"2023-11-14T00:00:00Z","lastSeenAt":"2023-11-14T00:00:00Z"}
  ],
  "history": [
    {"id":"alert-000001","ruleId":"query_long_running","severity":"warning","fingerprint":"q","title":"Query 1/1",
     "detail":"user=a database=b text=\"select 1\"","target":"ssid=1","startedAt":"2023-11-13T00:00:00Z",
     "firedAt":"2023-11-13T00:00:00Z","lastSeenAt":"2023-11-13T00:00:00Z","resolvedAt":"2023-11-13T01:00:00Z"}
  ],
  "nextId": 8
}`

func TestUpgradeFromOldStateFileStaysSilent(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	require.NoError(t, os.WriteFile(cfg.StateFile, []byte(oldStateFile), 0o600))
	h := newHarness(t, cfg, nil)
	view := h.Snapshot()
	require.Len(t, view.Active, 2)
	require.Len(t, view.History, 1)

	state := clusterState{segmentsDown: []int32{1}, hotHosts: []string{"sdw1"}}
	h.evaluate(t, state)
	h.clock.Advance(24 * time.Hour)
	h.evaluate(t, state) // no reminder either
	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}})
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)

	// New alerts, and an old alert that gets worse, are reported.
	h.cfg.HostCPUHigh.Severity = "critical"
	h.evaluate(t, clusterState{segmentsDown: []int32{2}, hotHosts: []string{"sdw1"}})
	h.deliver()
	assert.Equal(t, [][]string{{"fired segment_down", "escalated host_cpu_high"}}, h.fakes["a"].take())
}

func TestChannelAddedLaterGetsNoBackfillAndRemovedChannelIsForgotten(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	clock := &fakeClock{t: time.Unix(1700000000, 0)}
	h := newHarness(t, cfg, clock)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})

	cfg.Notifications.Channels = []config.NotificationChannelConfig{webhookChannel("b")}
	h = newHarness(t, cfg, clock)
	assert.Empty(t, h.notify.Outbox["a"])
	clock.Advance(5 * time.Hour)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.evaluate(t, clusterState{})
	assert.Equal(t, 0, h.Snapshot().Notifications[0].Pending)
}

func TestEventIDsDifferWhenAlertNumbersRestart(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	cfg.StateFile = ""
	clock := &fakeClock{t: time.Unix(1700000000, 0)}
	seen := map[string]bool{}
	for range 2 {
		h := newHarness(t, cfg, clock)
		h.evaluate(t, clusterState{segmentsDown: []int32{1}})
		h.deliver()
		event := h.fakes["a"].messages[0].Events[0]
		assert.Equal(t, "alert-000001", event.Alert.ID)
		assert.False(t, seen[event.EventID])
		seen[event.EventID] = true
		clock.Advance(time.Hour)
	}
}

func TestMissingStateFileWarnsAtStartup(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	cfg := notifyConfig(t, webhookChannel("a"))
	cfg.StateFile = ""
	require.NoError(t, NewService(cfg, zap.New(core).Sugar()).ConfigureNotifications("prod", anyEnv))
	assert.Equal(t, 1, logs.FilterMessageSnippet("without alerts.state_file").Len())

	cfg.Notifications.Channels = nil
	logs.TakeAll()
	require.NoError(t, NewService(cfg, zap.New(core).Sugar()).ConfigureNotifications("prod", anyEnv))
	assert.Zero(t, logs.Len())
}

func TestQueryTextIsOmittedByDefault(t *testing.T) {
	const sql = "select 'card-4111'"
	query := Snapshot{Statements: []QuerySample{{SSID: 42, CCNT: 1, User: "alice", Database: "sales", QueryText: sql, DurationSeconds: 7200}}}
	for _, include := range []bool{false, true} {
		cfg := notifyConfig(t, webhookChannel("a"))
		cfg.QueryLongRunning.Enabled = true
		cfg.Notifications.IncludeQueryText = include
		cfg.Notifications.UIBaseURL = "https://cc.example.com/"
		h := newHarness(t, cfg, nil)
		query.Time = h.clock.Now()
		require.NoError(t, h.Evaluate(query))
		assert.Equal(t, sql, h.Snapshot().Active[0].QueryText, "the UI keeps showing it")
		h.clock.Advance(time.Minute)
		h.deliver()
		msg := h.fakes["a"].messages[0]
		body, err := json.Marshal(msg)
		require.NoError(t, err)
		email := emailSubject(msg) + emailBody(msg)
		assert.Equal(t, include, strings.Contains(string(body), "card-4111"))
		assert.Equal(t, include, strings.Contains(email, "card-4111"))
		assert.Contains(t, string(body), "user=alice database=sales")
		assert.Contains(t, string(body), `"url":"https://cc.example.com/alerts"`)
	}
}

// startRun runs the evaluation loop's delivery part and returns a stop
// function that waits for a clean exit.
func startDelivery(t *testing.T, s *Service) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runDelivery(ctx)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("delivery did not stop after cancel")
		}
	}
	t.Cleanup(stop)
	return stop
}

func TestHungReceiversDoNotDelayEvaluation(t *testing.T) {
	reached := make(chan struct{}, 10)
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		reached <- struct{}{}
		<-release
	}))
	defer hung.Close()
	defer close(release)
	healthyGot := make(chan struct{}, 10)
	healthy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { healthyGot <- struct{}{} }))
	defer healthy.Close()
	smtpServer := startFakeSMTP(t, fakeSMTPOptions{hang: true})

	mailChannel := emailChannel(smtpServer.addr, config.SMTPNone)
	mailChannel.Timeout = time.Minute
	slow := webhookChannel("slow")
	slow.Timeout = time.Minute
	cfg := notifyConfig(t, slow, mailChannel, webhookChannel("ok"))
	service := NewService(cfg, zap.NewNop().Sugar())
	require.NoError(t, service.ConfigureNotifications("prod", env(map[string]string{"URL_slow": hung.URL, "URL_ok": healthy.URL})))
	stop := startDelivery(t, service)

	require.NoError(t, service.Evaluate(snapshotOf(time.Now(), clusterState{segmentsDown: []int32{1}})))
	for name, signal := range map[string]<-chan struct{}{"webhook": reached, "smtp": smtpServer.connected, "healthy": healthyGot} {
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s was not contacted", name)
		}
	}

	// Both receivers hang now. Evaluation, status and ack must not wait.
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for i := range 20 {
			assert.NoError(t, service.Evaluate(snapshotOf(time.Now(), clusterState{segmentsDown: []int32{1, int32(i + 2)}})))
			service.Snapshot()
		}
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("evaluation was blocked by a hung receiver")
	}

	// Shutdown aborts the requests and keeps their events for the next start.
	stop()
	state := readState(t, cfg)
	assert.NotEmpty(t, state.Outbox["slow"])
	assert.NotEmpty(t, state.Outbox["mail"])
	assert.Empty(t, service.Snapshot().Notifications[0].LastError, "a shutdown is not a delivery failure")
}

func TestRunDeliversSavedEventsAndStops(t *testing.T) {
	got := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- string(body)
	}))
	defer server.Close()
	cfg := notifyConfig(t, webhookChannel("a"))
	first := newHarness(t, cfg, &fakeClock{t: time.Now()})
	first.evaluate(t, clusterState{segmentsDown: []int32{1}})

	service := NewService(cfg, zap.NewNop().Sugar())
	require.NoError(t, service.ConfigureNotifications("prod", env(map[string]string{"URL_a": server.URL})))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Run(ctx, func(context.Context) (Snapshot, error) { return Snapshot{}, nil })
	}()
	select {
	case body := <-got:
		assert.Contains(t, body, `"ruleId":"segment_down"`)
	case <-time.After(5 * time.Second):
		t.Fatal("saved event was not delivered")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
}
