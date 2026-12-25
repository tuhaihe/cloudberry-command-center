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
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// ErrChannelNotFound is returned by TestNotification for an unknown channel.
var ErrChannelNotFound = errors.New("notification channel not found")

const (
	eventFired     = "fired"
	eventEscalated = "escalated"
	eventResolved  = "resolved"
	// eventClosed ends an alert because its rule was changed, disabled or
	// deleted. The condition may still hold.
	eventClosed = "closed"
	eventTest   = "test"
)

func endsAlert(eventType string) bool { return eventType == eventResolved || eventType == eventClosed }

const (
	// maxChannelEvents caps the events one channel may have waiting.
	maxChannelEvents = 1000
	// maxEventAge is how long an event is retried before it is given up on.
	maxEventAge = 24 * time.Hour
	// maxBatchEvents caps the events sent in one message.
	maxBatchEvents = 100
)

// retryDelays are the waits after consecutive failures of one channel; the
// last one repeats.
var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute}

func retryDelay(failures int) time.Duration {
	return retryDelays[min(max(failures, 1), len(retryDelays))-1]
}

// outboxEvent is one alert change waiting for delivery to one channel. It is
// saved in the alert state file.
type outboxEvent struct {
	EventID string `json:"eventId"`
	Type    string `json:"type"`
	// Repeat marks a reminder for an alert that was already sent.
	Repeat    bool      `json:"repeat,omitempty"`
	Alert     Alert     `json:"alert"`
	CreatedAt time.Time `json:"createdAt"`
}

// urgent events are sent without waiting for the group.
func (e outboxEvent) urgent() bool {
	return !e.Repeat && !endsAlert(e.Type) && e.Alert.Severity == "critical"
}

// channelRecord remembers what a channel was told about one active alert. An
// alert without a record (older than the channel, or than this feature) gets
// no reminder and no resolved event.
type channelRecord struct {
	Fired     int       `json:"fired"`
	Escalated int       `json:"escalated"`
	LastAt    time.Time `json:"lastAt"`
}

// channelStats is the part of ChannelStatus kept across restarts.
type channelStats struct {
	LastSuccessAt *time.Time `json:"lastSuccessAt,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	LastErrorAt   *time.Time `json:"lastErrorAt,omitempty"`
	Dropped       uint64     `json:"dropped,omitempty"`
}

// notifyState is saved with the alerts, so that an alert change and its
// events reach the disk in the same atomic write.
type notifyState struct {
	// Outbox holds the waiting events per channel, oldest first.
	Outbox map[string][]outboxEvent `json:"outbox,omitempty"`
	// Notified maps alert id to channel name.
	Notified map[string]map[string]channelRecord `json:"notified,omitempty"`
	Channels map[string]channelStats             `json:"channels,omitempty"`
}

func (n *notifyState) init() {
	if n.Outbox == nil {
		n.Outbox = make(map[string][]outboxEvent)
	}
	if n.Notified == nil {
		n.Notified = make(map[string]map[string]channelRecord)
	}
	if n.Channels == nil {
		n.Channels = make(map[string]channelStats)
	}
}

// sender delivers one message. Implementations return a *DeliveryError whose
// text is safe to log and show.
type sender interface {
	send(ctx context.Context, msg message) error
}

// channel is the in-memory schedule of one configured channel. Except for the
// immutable cfg, rules, sender and wake, fields are guarded by Service.mu.
type channel struct {
	cfg    config.NotificationChannelConfig
	rules  map[string]struct{}
	sender sender
	wake   chan struct{}

	// flushAt is when the waiting events are due.
	flushAt time.Time
	// urgentHold ends the group window opened by an immediate critical send;
	// further critical events wait for it.
	urgentHold time.Time
	// retryAt, lastAttempt and failures implement the backoff.
	retryAt     time.Time
	lastAttempt time.Time
	failures    int
	// urgentWaiting is set when an urgent event arrived after the last
	// attempt started.
	urgentWaiting bool
	inFlight      map[string]struct{}
}

// takesSeverity applies the min_severity of the channel.
func (c *channel) takesSeverity(severity string) bool {
	return c.cfg.MinSeverity != "critical" || severity == "critical"
}

// takesAlerts is false for an email channel that is only for reports.
func (c *channel) takesAlerts() bool {
	return c.cfg.Type != config.NotificationEmail || len(c.cfg.To) > 0
}

// matches applies the filters of the channel to an alert of a built-in rule.
func (c *channel) matches(alert *Alert) bool {
	if !c.takesAlerts() || !c.takesSeverity(alert.Severity) {
		return false
	}
	if len(c.rules) == 0 {
		return true
	}
	_, ok := c.rules[alert.RuleID]
	return ok
}

func (c *channel) wakeUp() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// ConfigureNotifications sets up the configured channels. It must be called
// before Run. lookupEnv is os.LookupEnv in production; a missing variable is
// an error.
func (s *Service) ConfigureNotifications(clusterID string, lookupEnv func(string) (string, bool)) error {
	cfg := s.cfg.Notifications
	channels := make([]*channel, 0, len(cfg.Channels))
	for _, channelCfg := range cfg.Channels {
		secrets, err := channelCfg.ResolveSecrets(lookupEnv)
		if err != nil {
			return err
		}
		var target sender
		if channelCfg.Type == config.NotificationEmail {
			target, err = newEmailSender(channelCfg, secrets)
			if err != nil {
				return fmt.Errorf("alerts.notifications channel %q: %w", channelCfg.Name, err)
			}
		} else {
			webhook := newWebhookSender(secrets)
			if webhook.plaintext() {
				s.logger.Warnf("alerts: notification channel %q uses http, so messages and the token are sent unencrypted", channelCfg.Name)
			}
			target = webhook
		}
		c := &channel{cfg: channelCfg, sender: target, wake: make(chan struct{}, 1), rules: make(map[string]struct{}, len(channelCfg.Rules))}
		for _, rule := range channelCfg.Rules {
			c.rules[rule] = struct{}{}
		}
		channels = append(channels, c)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.clusterID = clusterID
	s.channels = channels
	s.pruneNotifyStateLocked()
	if len(channels) > 0 && s.cfg.StateFile == "" {
		s.logger.Warnf("alerts: notifications are configured without alerts.state_file; undelivered notifications are kept in memory only and lost on restart")
	}
	return nil
}

// pruneNotifyStateLocked forgets channels that are no longer configured and
// alerts that are no longer active.
func (s *Service) pruneNotifyStateLocked() {
	for name, events := range s.notify.Outbox {
		if c := s.channelLocked(name); c != nil && c.takesAlerts() {
			continue
		}
		if len(events) > 0 {
			s.logger.Warnf("alerts: discarding %d undelivered notifications of channel %q, which is removed or only for reports", len(events), name)
		}
		delete(s.notify.Outbox, name)
	}
	for name := range s.notify.Channels {
		if s.channelLocked(name) == nil {
			delete(s.notify.Channels, name)
		}
	}
	activeIDs := make(map[string]struct{}, len(s.active))
	for _, alert := range s.active {
		activeIDs[alert.ID] = struct{}{}
	}
	for id, records := range s.notify.Notified {
		for name := range records {
			if c := s.channelLocked(name); c == nil || !c.takesAlerts() {
				delete(records, name)
			}
		}
		if _, active := activeIDs[id]; !active || len(records) == 0 {
			delete(s.notify.Notified, id)
		}
	}
}

func (s *Service) channelLocked(name string) *channel {
	for _, c := range s.channels {
		if c.cfg.Name == name {
			return c
		}
	}
	return nil
}

// eventID is stable across retries and restarts. It includes the fire time
// because alert numbers restart when the state file is missing or lost, and
// receivers drop ids they have already seen.
func eventID(alert *Alert, eventType string, sequence int) string {
	return fmt.Sprintf("%s-%s:%s:%d", alert.ID, strconv.FormatInt(alert.FiredAt.UnixMilli(), 36), eventType, sequence)
}

// wantsLocked reports whether alert goes to c. A rule created in the UI names
// its channels; for a built-in rule the channel decides.
func (s *Service) wantsLocked(c *channel, alert *Alert) bool {
	if rule := s.rules.find(alert.RuleID); rule != nil {
		return slices.Contains(rule.Channels, c.cfg.Name) && c.takesAlerts() && c.takesSeverity(alert.Severity)
	}
	// Without the rules file it is not known which channels a rule names.
	return !isCustomRule(alert.RuleID) && c.matches(alert)
}

// notifyActiveLocked queues a fired or escalated event on every channel that
// wants the alert. While the rule is muted the event is held back.
func (s *Service) notifyActiveLocked(alert *Alert, eventType string) {
	eventType = cmp.Or(alert.HeldEvent, eventType)
	alert.HeldEvent = ""
	if s.mutedLocked(alert.RuleID) {
		alert.HeldEvent = eventType
		return
	}
	for _, c := range s.channels {
		_, told := s.notify.Notified[alert.ID][c.cfg.Name]
		if s.wantsLocked(c, alert) && (!told || eventType != eventFired) {
			s.queueActiveLocked(c, alert, eventType, false)
		}
	}
}

// releaseHeldLocked sends what was held back by a mute that is over, for alerts
// that are still active.
func (s *Service) releaseHeldLocked() {
	if s.rulesErr != nil {
		// The mutes are in the file that could not be read.
		return
	}
	for _, fingerprint := range slices.Sorted(maps.Keys(s.active)) {
		alert := s.active[fingerprint]
		if _, clearing := s.clearing[fingerprint]; alert.HeldEvent == "" || clearing || s.mutedLocked(alert.RuleID) {
			continue
		}
		s.notifyActiveLocked(alert, alert.HeldEvent)
		s.dirty = true
	}
}

// holdQueuedLocked takes back the notifications of a rule that wait to be sent,
// so that a mute works at once. They are sent when the mute is over.
func (s *Service) holdQueuedLocked(ruleID string) {
	for _, alert := range s.active {
		if alert.RuleID != ruleID {
			continue
		}
		records := s.notify.Notified[alert.ID]
		for _, c := range s.channels {
			name := c.cfg.Name
			s.notify.Outbox[name] = slices.DeleteFunc(s.notify.Outbox[name], func(e outboxEvent) bool {
				if _, sending := c.inFlight[e.EventID]; sending || e.Alert.ID != alert.ID {
					return false
				}
				record := records[name]
				if e.Type == eventEscalated {
					record.Escalated--
				} else {
					record.Fired--
				}
				if records[name] = record; record.Fired+record.Escalated <= 0 {
					delete(records, name)
				}
				if !e.Repeat && alert.HeldEvent != eventFired {
					alert.HeldEvent = e.Type
				}
				return true
			})
		}
		s.dirty = true
	}
}

func (s *Service) queueActiveLocked(c *channel, alert *Alert, eventType string, repeat bool) {
	records := s.notify.Notified[alert.ID]
	if records == nil {
		records = make(map[string]channelRecord)
		s.notify.Notified[alert.ID] = records
	}
	record := records[c.cfg.Name]
	sequence := 0
	if eventType == eventEscalated {
		record.Escalated++
		sequence = record.Escalated
	} else {
		record.Fired++
		sequence = record.Fired
	}
	now := s.now()
	record.LastAt = now
	records[c.cfg.Name] = record
	s.enqueueLocked(c, outboxEvent{
		EventID: eventID(alert, eventType, sequence), Type: eventType, Repeat: repeat, Alert: *alert, CreatedAt: now,
	})
}

// notifyEndedLocked queues a resolved or closed event on the channels that were
// told about the alert, also while the rule is muted: the receiver would keep
// the alert open otherwise.
func (s *Service) notifyEndedLocked(alert *Alert) {
	eventType := eventResolved
	if alert.CloseReason != "" {
		eventType = eventClosed
	}
	records := s.notify.Notified[alert.ID]
	for _, c := range s.channels {
		if _, told := records[c.cfg.Name]; !told || !c.cfg.ShouldSendResolved() {
			continue
		}
		s.enqueueLocked(c, outboxEvent{
			EventID: eventID(alert, eventType, 1), Type: eventType, Alert: *alert, CreatedAt: s.now(),
		})
	}
	delete(s.notify.Notified, alert.ID)
}

// queueRepeatsLocked reminds channels of critical alerts nobody acknowledged.
// Alerts whose condition is currently absent are about to resolve and are
// skipped.
func (s *Service) queueRepeatsLocked() {
	interval := s.cfg.Notifications.RepeatInterval
	if interval <= 0 || len(s.channels) == 0 {
		return
	}
	now := s.now()
	fingerprints := make([]string, 0, len(s.active))
	for fingerprint := range s.active {
		fingerprints = append(fingerprints, fingerprint)
	}
	sort.Strings(fingerprints)
	for _, fingerprint := range fingerprints {
		alert := s.active[fingerprint]
		if alert.Severity != "critical" || alert.AcknowledgedAt != nil || s.mutedLocked(alert.RuleID) {
			continue
		}
		if _, clearing := s.clearing[fingerprint]; clearing {
			continue
		}
		for _, c := range s.channels {
			record, told := s.notify.Notified[alert.ID][c.cfg.Name]
			if !told || !s.wantsLocked(c, alert) || now.Sub(record.LastAt) < interval {
				continue
			}
			// A channel that is down needs no second copy of the same alert.
			if slices.ContainsFunc(s.notify.Outbox[c.cfg.Name], func(e outboxEvent) bool { return e.Alert.ID == alert.ID }) {
				continue
			}
			s.queueActiveLocked(c, alert, eventFired, true)
			s.dirty = true
		}
	}
}

// dropRepeatsLocked removes reminders of an alert that are not sent yet.
func (s *Service) dropRepeatsLocked(alertID string) {
	for _, c := range s.channels {
		s.notify.Outbox[c.cfg.Name] = slices.DeleteFunc(s.notify.Outbox[c.cfg.Name], func(e outboxEvent) bool {
			return e.Repeat && e.Alert.ID == alertID
		})
	}
}

func (s *Service) enqueueLocked(c *channel, event outboxEvent) {
	now := s.now()
	name := c.cfg.Name
	s.notify.Outbox[name] = append(s.notify.Outbox[name], event)
	s.enforceCapLocked(c)

	due := now.Add(s.cfg.Notifications.GroupWait)
	if event.urgent() {
		due = now
		if c.urgentHold.After(now) {
			due = c.urgentHold
		}
		c.urgentWaiting = true
		// Do not let a long backoff hold back a new critical alert.
		if soon := c.lastAttempt.Add(retryDelays[0]); c.retryAt.After(soon) {
			c.retryAt = soon
		}
	}
	if c.flushAt.IsZero() || due.Before(c.flushAt) {
		c.flushAt = due
	}
	c.wakeUp()
}

// enforceCapLocked drops events above maxChannelEvents: the oldest resolved
// first, then the oldest warning, then the oldest of any kind. Events being
// sent right now are kept.
func (s *Service) enforceCapLocked(c *channel) {
	name := c.cfg.Name
	for len(s.notify.Outbox[name]) > maxChannelEvents {
		events := s.notify.Outbox[name]
		index := -1
		for _, droppable := range []func(outboxEvent) bool{
			func(e outboxEvent) bool { return endsAlert(e.Type) },
			func(e outboxEvent) bool { return e.Alert.Severity != "critical" },
			func(outboxEvent) bool { return true },
		} {
			index = slices.IndexFunc(events, func(e outboxEvent) bool {
				_, sending := c.inFlight[e.EventID]
				return !sending && droppable(e)
			})
			if index >= 0 {
				break
			}
		}
		if index < 0 {
			return
		}
		s.notify.Outbox[name] = slices.Delete(events, index, index+1)
		stats := s.notify.Channels[name]
		stats.Dropped++
		s.notify.Channels[name] = stats
		if stats.Dropped%100 == 1 {
			s.logger.Warnf("alerts: notification queue of channel %q is full; %d events dropped so far", name, stats.Dropped)
		}
	}
}

func (s *Service) expireLocked(c *channel, now time.Time) {
	name := c.cfg.Name
	before := len(s.notify.Outbox[name])
	s.notify.Outbox[name] = slices.DeleteFunc(s.notify.Outbox[name], func(e outboxEvent) bool {
		return now.Sub(e.CreatedAt) >= maxEventAge
	})
	if expired := before - len(s.notify.Outbox[name]); expired > 0 {
		stats := s.notify.Channels[name]
		stats.Dropped += uint64(expired)
		s.notify.Channels[name] = stats
		s.logger.Warnf("alerts: giving up on %d notifications of channel %q after %s", expired, name, maxEventAge)
		s.persistNotifyLocked()
	}
}

// persistNotifyLocked saves the state after the outbox shrank. On failure the
// next evaluation tries again.
func (s *Service) persistNotifyLocked() {
	s.dirty = true
	if err := s.maybeSaveLocked(s.now()); err != nil {
		s.logger.Warnf("alerts: could not save notification state: %v", err)
	}
}

// runDelivery sends due events until ctx is cancelled. Every channel has its
// own goroutine, so a hung receiver delays neither evaluation nor the other
// channels.
func (s *Service) runDelivery(ctx context.Context) {
	var group sync.WaitGroup
	for _, c := range s.channels {
		group.Go(func() {
			for ctx.Err() == nil {
				timer := time.NewTimer(s.deliverDue(ctx, c))
				select {
				case <-ctx.Done():
				case <-c.wake:
				case <-timer.C:
				}
				timer.Stop()
			}
		})
	}
	group.Wait()
}

// deliverDue makes at most one delivery attempt and returns how long to wait
// before the next call. An enqueue wakes the channel earlier.
func (s *Service) deliverDue(ctx context.Context, c *channel) time.Duration {
	const idle = time.Hour
	name := c.cfg.Name

	s.mu.Lock()
	now := s.now()
	s.expireLocked(c, now)
	events := s.notify.Outbox[name]
	if len(events) == 0 {
		c.flushAt = time.Time{}
		s.mu.Unlock()
		return idle
	}
	due := c.flushAt
	if c.retryAt.After(due) {
		due = c.retryAt
	}
	if due.After(now) {
		s.mu.Unlock()
		return due.Sub(now)
	}
	batch := slices.Clone(events[:min(len(events), maxBatchEvents)])
	c.inFlight = make(map[string]struct{}, len(batch))
	c.flushAt = time.Time{}
	if len(events) > len(batch) {
		c.flushAt = now
	}
	for _, event := range batch {
		c.inFlight[event.EventID] = struct{}{}
		if event.urgent() {
			c.urgentHold = now.Add(s.cfg.Notifications.GroupWait)
		}
	}
	c.lastAttempt = now
	c.urgentWaiting = false
	s.mu.Unlock()

	err := s.send(ctx, c, batch)

	s.mu.Lock()
	defer s.mu.Unlock()
	sent := c.inFlight
	c.inFlight = nil
	if ctx.Err() != nil && err != nil {
		// Shutting down: the events stay in the outbox for the next start.
		return idle
	}
	s.recordResultLocked(c, err)
	delivered, permanent := deliveryOutcome(err)
	if !delivered && !permanent {
		c.failures++
		delay := retryDelay(c.failures)
		if c.urgentWaiting {
			delay = retryDelays[0]
		}
		finished := s.now()
		c.flushAt = finished
		c.retryAt = finished.Add(delay)
		s.touched = true
		s.logger.Warnf("alerts: notification channel %q: %v; retrying in %s", name, err, delay)
		return delay
	}
	c.failures = 0
	c.retryAt = time.Time{}
	if delivered && err != nil {
		s.logger.Warnf("alerts: notification channel %q delivered only partly: %v", name, err)
	}
	if !delivered {
		stats := s.notify.Channels[name]
		stats.Dropped += uint64(len(sent))
		s.notify.Channels[name] = stats
		s.logger.Warnf("alerts: notification channel %q rejected %d events, not retrying: %v", name, len(sent), err)
	}
	s.notify.Outbox[name] = slices.DeleteFunc(s.notify.Outbox[name], func(e outboxEvent) bool {
		_, done := sent[e.EventID]
		return done
	})
	s.persistNotifyLocked()
	return 0
}

// send makes one attempt without holding Service.mu.
func (s *Service) send(ctx context.Context, c *channel, events []outboxEvent) error {
	sendCtx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	return c.sender.send(sendCtx, newMessage(s.clusterID, s.cfg.Notifications, events))
}

func (s *Service) recordResultLocked(c *channel, err error) {
	now := s.now()
	stats := s.notify.Channels[c.cfg.Name]
	if delivered, _ := deliveryOutcome(err); delivered {
		stats.LastSuccessAt = &now
		stats.LastError = ""
		stats.LastErrorAt = nil
	}
	if err != nil {
		stats.LastError = err.Error()
		stats.LastErrorAt = &now
	}
	s.notify.Channels[c.cfg.Name] = stats
}

// TestNotification sends a test message to one configured channel and waits
// for the result. Apart from ErrChannelNotFound, errors are *DeliveryError.
func (s *Service) TestNotification(ctx context.Context, name string) error {
	s.mu.Lock()
	c := s.channelLocked(name)
	now := s.now()
	s.mu.Unlock()
	if c == nil {
		return ErrChannelNotFound
	}
	err := s.send(ctx, c, []outboxEvent{{
		EventID: fmt.Sprintf("test-%s:test:1", strconv.FormatInt(now.UnixMilli(), 36)),
		Type:    eventTest,
		Alert: Alert{
			ID: "test", RuleID: "test", RuleName: "Test notification", Severity: "warning",
			Title:  "Test notification from Command Center",
			Detail: "No action is needed.", Target: "channel=" + name,
			StartedAt: now, FiredAt: now, LastSeenAt: now,
		},
		CreatedAt: now,
	}})
	if ctx.Err() != nil && err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordResultLocked(c, err)
	s.touched = true
	if err == nil {
		// The channel works again: do not wait for the backoff.
		c.failures = 0
		c.retryAt = time.Time{}
		c.wakeUp()
	}
	return err
}

// HasAlertChannels reports whether any notification channel takes alerts.
func (s *Service) HasAlertChannels() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.channels, (*channel).takesAlerts)
}

// OutageReported reports whether every enabled rule about an unreachable
// coordinator has fired and every channel is done with the alerts.
func (s *Service) OutageReported() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	const condition = "coordinator_unreachable"
	fingerprints := []string{}
	if s.cfg.CoordinatorUnreachable.Enabled {
		fingerprints = append(fingerprints, condition+":")
	}
	for _, rule := range s.rules.Rules {
		if rule.Enabled && rule.Condition == condition {
			fingerprints = append(fingerprints, rule.ID+"|"+condition+":")
		}
	}
	for _, fingerprint := range fingerprints {
		alert, active := s.active[fingerprint]
		if !active {
			return false
		}
		for _, c := range s.channels {
			if slices.ContainsFunc(s.notify.Outbox[c.cfg.Name], func(e outboxEvent) bool { return e.Alert.ID == alert.ID }) {
				return false
			}
		}
	}
	return len(fingerprints) > 0
}

func (s *Service) channelStatusesLocked() []ChannelStatus {
	statuses := make([]ChannelStatus, 0, len(s.channels))
	for _, c := range s.channels {
		stats := s.notify.Channels[c.cfg.Name]
		statuses = append(statuses, ChannelStatus{
			Name: c.cfg.Name, Type: c.cfg.Type, MinSeverity: c.cfg.MinSeverity, TakesAlerts: c.takesAlerts(),
			LastSuccessAt: stats.LastSuccessAt, LastError: stats.LastError, LastErrorAt: stats.LastErrorAt,
			Pending: len(s.notify.Outbox[c.cfg.Name]), Dropped: stats.Dropped,
		})
	}
	return statuses
}
