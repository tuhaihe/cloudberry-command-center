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

package usage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

type fakeSource struct {
	err    error
	before func()
}

func (f *fakeSource) Settle() time.Duration { return 20 * time.Minute }

func (f *fakeSource) Report(_ context.Context, p Params) (*Report, error) {
	if f.before != nil {
		f.before()
	}
	if f.err != nil {
		return nil, f.err
	}
	archive := p.From.Add(-90 * 24 * time.Hour)
	return &Report{
		From: p.From, To: p.To, PreviousFrom: previousFrom(p.From, p.To, p.Location), Timezone: p.Location.String(), GroupBy: p.GroupBy,
		CompleteUntil: p.To, ArchiveFrom: &archive, PreviousComplete: true,
		Total: Metrics{Queries: 1200, CPUSeconds: 7200}, Previous: Metrics{Queries: 1000, CPUSeconds: 3600},
		Rows: []Row{
			{Name: "alice", Current: Metrics{Queries: 1100, CPUSeconds: 1800}},
			{Name: "<b>=cmd()</b>", Current: Metrics{Queries: 100, CPUSeconds: 5400, SpillBytes: 3 << 30}},
		},
	}, nil
}

type fakeMailer struct {
	sent []alerts.ReportMail
	err  error
	// before runs while the mail is on its way.
	before func()
}

func (f *fakeMailer) ReportChannels() []alerts.ReportChannel {
	return []alerts.ReportChannel{{Name: "mail", Recipients: []string{"boss@example.com", "finance@example.com"}}}
}

func (f *fakeMailer) SendReport(_ context.Context, _ string, mail alerts.ReportMail) error {
	if f.before != nil {
		f.before()
	}
	f.sent = append(f.sent, mail)
	return f.err
}

type schedulerTest struct {
	*Scheduler
	t      *testing.T
	source *fakeSource
	mailer *fakeMailer
	clock  time.Time
	audits []string
}

func newSchedulerTest(t *testing.T, start string) *schedulerTest {
	test := &schedulerTest{t: t, source: &fakeSource{}, mailer: &fakeMailer{}}
	test.setClock(start)
	test.restart(filepath.Join(t.TempDir(), "state", "usage.json"))
	return test
}

func (s *schedulerTest) setClock(berlin string) {
	location, err := LoadLocation("Europe/Berlin")
	require.NoError(s.t, err)
	s.clock = mustTime(s.t, location, berlin)
}

func (s *schedulerTest) restart(path string) {
	scheduler, err := NewScheduler(zap.NewNop().Sugar(), "prod", path, s.source, s.mailer, func(_, outcome string) { s.audits = append(s.audits, outcome) })
	require.NoError(s.t, err)
	scheduler.now = func() time.Time { return s.clock }
	s.Scheduler = scheduler
}

func (s *schedulerTest) tickAt(berlin string) {
	s.setClock(berlin)
	s.tick(context.Background())
}

func (s *schedulerTest) runs() []Run {
	views := s.List()
	require.Len(s.t, views, 1)
	return views[0].Runs
}

func TestScheduledReportIsSentOncePerDay(t *testing.T) {
	s := newSchedulerTest(t, "2026-10-24 12:00")
	_, saved, err := s.Save(dailyReport())
	require.NoError(t, err)

	s.tickAt("2026-10-24 12:01")
	assert.Empty(t, s.mailer.sent, "the time of the first day is over")
	s.tickAt("2026-10-25 06:59")
	assert.Empty(t, s.mailer.sent)
	s.tickAt("2026-10-25 07:00")
	s.tickAt("2026-10-25 07:01")
	require.Len(t, s.mailer.sent, 1)
	assert.Equal(t, "[prod] Chargeback: 2026-10-24 (Europe/Berlin)", s.mailer.sent[0].Subject)

	s.restart(s.path)
	s.tickAt("2026-10-25 08:00")
	assert.Len(t, s.mailer.sent, 1, "a restart sends nothing again")
	s.tickAt("2026-10-26 07:00")
	require.Len(t, s.mailer.sent, 2)
	assert.NotEqual(t, s.mailer.sent[0].ID, s.mailer.sent[1].ID)
	assert.Equal(t, []string{RunSent, RunSent}, s.audits)

	info, err := os.Stat(s.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Equal(t, saved.ID, s.List()[0].ID)
}

func TestMissedRunsAreSentOnce(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-01 08:00")
	_, _, err := s.Save(dailyReport())
	require.NoError(t, err)

	s.restart(s.path)
	s.tickAt("2026-05-04 09:00")
	require.Len(t, s.mailer.sent, 3)
	assert.Contains(t, s.mailer.sent[0].Subject, "2026-05-01")
	assert.Contains(t, s.mailer.sent[2].Subject, "2026-05-03")
	s.restart(s.path)
	s.tickAt("2026-05-04 09:01")
	assert.Len(t, s.mailer.sent, 3)

	s.tickAt("2026-06-20 09:00")
	assert.Len(t, s.mailer.sent, 3+8, "runs older than a week are skipped")
}

func TestMissedMonthlyRunIsSentWhateverItsAge(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-10 08:00")
	d := dailyReport()
	d.Frequency, d.MonthDay = Monthly, 1
	_, _, err := s.Save(d)
	require.NoError(t, err)
	s.tickAt("2026-07-25 08:00")
	require.Len(t, s.mailer.sent, 1)
	assert.Contains(t, s.mailer.sent[0].Subject, "2026-06-01 to 2026-06-30")
}

func TestStopWhileSendingDoesNotSendAgain(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-01 08:00")
	_, _, err := s.Save(dailyReport())
	require.NoError(t, err)
	var onDisk []byte
	s.mailer.before = func() { onDisk, _ = os.ReadFile(s.path) }
	s.tickAt("2026-05-02 07:00")
	require.Len(t, s.mailer.sent, 1)

	require.NoError(t, os.WriteFile(s.path, onDisk, 0o600))
	s.restart(s.path)
	s.tickAt("2026-05-02 07:10")
	assert.Len(t, s.mailer.sent, 1)
	assert.Equal(t, RunUnknown, s.runs()[0].Status)
}

func TestNothingIsSentWithoutTheStateFile(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-01 08:00")
	_, _, err := s.Save(dailyReport())
	require.NoError(t, err)
	path := s.path
	s.path = filepath.Join(path, "not-a-directory", "usage.json")
	s.tickAt("2026-05-02 07:00")
	assert.Empty(t, s.mailer.sent)
	assert.Equal(t, RunPending, s.runs()[0].Status)

	s.path = path
	s.tickAt("2026-05-02 07:02")
	assert.Len(t, s.mailer.sent, 1)
	assert.Equal(t, RunSent, s.runs()[0].Status)
}

func TestDeliveryResults(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		status string
		again  bool
	}{
		{"accepted", nil, RunSent, false},
		{"some recipients refused", &alerts.DeliveryError{Delivered: true}, RunPartial, false},
		{"answer lost", &alerts.DeliveryError{Uncertain: true}, RunUnknown, false},
		{"refused", &alerts.DeliveryError{Permanent: true}, RunFailed, false},
		{"recipient not allowed", alerts.ErrRecipient, RunFailed, false},
		{"server away", &alerts.DeliveryError{}, RunPending, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newSchedulerTest(t, "2026-05-01 08:00")
			_, _, err := s.Save(dailyReport())
			require.NoError(t, err)
			s.mailer.err = test.err
			s.tickAt("2026-05-02 07:00")
			require.Len(t, s.mailer.sent, 1)
			assert.Equal(t, test.status, s.runs()[0].Status)

			s.mailer.err = nil
			s.tickAt("2026-05-02 07:02")
			if test.again {
				require.Len(t, s.mailer.sent, 2)
				assert.Equal(t, s.mailer.sent[0].ID, s.mailer.sent[1].ID)
				assert.Equal(t, RunSent, s.runs()[0].Status)
			} else {
				assert.Len(t, s.mailer.sent, 1)
			}
		})
	}
}

func TestRetriesEnd(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-01 08:00")
	d := dailyReport()
	d.Frequency, d.Weekday = Weekly, 6
	_, _, err := s.Save(d)
	require.NoError(t, err)
	s.source.err = errors.New("clickhouse at 10.0.0.1 is away")
	s.tickAt("2026-05-02 07:00")
	for range 60 {
		s.clock = s.clock.Add(time.Hour)
		s.tick(context.Background())
	}
	assert.Empty(t, s.mailer.sent)
	run := s.runs()[0]
	assert.Equal(t, RunFailed, run.Status)
	assert.NotContains(t, run.Error, "10.0.0.1")
	assert.Equal(t, []string{RunFailed}, s.audits)
}

func TestChangingReports(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-01 08:00")
	bad := dailyReport()
	bad.Recipients = []string{"stranger@example.org"}
	_, _, err := s.Save(bad)
	assert.ErrorIs(t, err, ErrInvalid, "only recipients from the configuration")
	bad = dailyReport()
	bad.Channel = "oncall"
	_, _, err = s.Save(bad)
	assert.ErrorIs(t, err, ErrInvalid)

	_, saved, err := s.Save(dailyReport())
	require.NoError(t, err)
	change := *saved
	change.Time = "09:00"
	before, after, err := s.Save(change)
	require.NoError(t, err)
	assert.Equal(t, "07:00", before.Time)
	assert.Equal(t, 2, after.Version)
	_, _, err = s.Save(change)
	assert.ErrorIs(t, err, ErrConflict)
	_, err = s.Delete(saved.ID, 1)
	assert.ErrorIs(t, err, ErrConflict)

	s.tickAt("2026-05-01 09:00")
	assert.Len(t, s.mailer.sent, 1, "the new time is still to come on this day")

	off := *after
	off.Enabled = false
	_, after, err = s.Save(off)
	require.NoError(t, err)
	assert.Nil(t, s.List()[0].NextAt)
	s.tickAt("2026-05-05 09:00")
	on := *after
	on.Enabled = true
	_, _, err = s.Save(on)
	require.NoError(t, err)
	s.tick(context.Background())
	assert.Len(t, s.mailer.sent, 1, "runs are not missed while a report is off")

	_, err = s.Delete(saved.ID, 4)
	require.NoError(t, err)
	assert.Empty(t, s.List())
}

func TestSendNowKeepsTheSchedule(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-01 06:00")
	_, saved, err := s.Save(dailyReport())
	require.NoError(t, err)
	run, _, err := s.SendNow(context.Background(), saved.ID)
	require.NoError(t, err)
	assert.Equal(t, RunSent, run.Status)
	s.tickAt("2026-05-01 07:00")
	require.Len(t, s.mailer.sent, 2)
	assert.Equal(t, s.mailer.sent[0].Subject, s.mailer.sent[1].Subject)
	assert.NotEqual(t, s.mailer.sent[0].ID, s.mailer.sent[1].ID)
	assert.Len(t, s.runs(), 2)

	s.mailer.before = func() {
		_, _, busy := s.SendNow(context.Background(), saved.ID)
		assert.ErrorIs(t, busy, ErrBusy)
	}
	_, _, err = s.SendNow(context.Background(), saved.ID)
	require.NoError(t, err)
}

func TestBrokenStateFileIsNotReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"version":1,"reports":[{`), 0o600))
	_, err := NewScheduler(zap.NewNop().Sugar(), "prod", path, &fakeSource{}, &fakeMailer{}, nil)
	assert.Error(t, err)
}

func TestMailContent(t *testing.T) {
	s := newSchedulerTest(t, "2026-05-02 08:00")
	mail, err := s.Preview(context.Background(), dailyReport())
	require.NoError(t, err)
	assert.Empty(t, s.mailer.sent)
	assert.Equal(t, "usage-2026-05-01.csv", mail.FileName)
	assert.Contains(t, mail.HTML, "&lt;b&gt;=cmd()&lt;/b&gt;")
	assert.NotContains(t, mail.HTML, "<b>=cmd")
	for _, text := range []string{"2.0 h", "&#43;100%", "75.0%", "3.0 GB", "1,200"} {
		assert.Contains(t, mail.HTML, text)
	}
	assert.Contains(t, mail.Text, "CPU time: 2.0 h (previous period: 1.0 h)")
	assert.Contains(t, string(mail.CSV), "alice")
	assert.Contains(t, string(mail.CSV), "role,<b>=cmd()</b>,,5400,100")
}

func TestLaterTimeOnTheSameDaySendsNothingAgain(t *testing.T) {
	s := newSchedulerTest(t, "2026-10-24 12:00")
	_, saved, err := s.Save(dailyReport())
	require.NoError(t, err)
	s.tickAt("2026-10-25 07:00")
	require.Len(t, s.mailer.sent, 1)

	s.setClock("2026-10-25 08:00")
	saved.Time = "09:00"
	_, _, err = s.Save(*saved)
	require.NoError(t, err)
	assert.Equal(t, "2026-10-26T08:00:00Z", s.List()[0].NextAt.Format(time.RFC3339))
	s.tickAt("2026-10-25 09:00")
	assert.Len(t, s.mailer.sent, 1)
	s.tickAt("2026-10-26 09:00")
	assert.Len(t, s.mailer.sent, 2)
}

func TestReportIsNotSentTwiceAtTheSameTime(t *testing.T) {
	s := newSchedulerTest(t, "2026-10-24 12:00")
	_, saved, err := s.Save(dailyReport())
	require.NoError(t, err)
	s.setClock("2026-10-25 07:00")
	var second error
	s.source.before = func() {
		s.source.before = nil
		_, _, second = s.SendNow(context.Background(), saved.ID)
		s.tick(context.Background())
	}
	_, _, err = s.SendNow(context.Background(), saved.ID)
	require.NoError(t, err)
	assert.ErrorIs(t, second, ErrBusy)
	assert.Len(t, s.mailer.sent, 1)
	s.tick(context.Background())
	assert.Len(t, s.mailer.sent, 2, "the planned run follows")
}

func TestRemovedRecipientGetsNoMail(t *testing.T) {
	s := newSchedulerTest(t, "2026-10-24 12:00")
	_, saved, err := s.Save(dailyReport())
	require.NoError(t, err)
	change := func() {
		s.source.before = nil
		saved.Recipients = []string{"finance@example.com"}
		_, saved, err = s.Save(*saved)
		require.NoError(t, err)
	}
	s.source.before = change
	s.tickAt("2026-10-25 07:00")
	require.Len(t, s.mailer.sent, 1)
	assert.Equal(t, []string{"finance@example.com"}, s.mailer.sent[0].Recipients)
	assert.Equal(t, []string{RunSent}, s.audits)

	s.source.before = change
	_, _, sendErr := s.SendNow(context.Background(), saved.ID)
	assert.ErrorIs(t, sendErr, ErrConflict)
	assert.Len(t, s.mailer.sent, 1)
}

func TestMailSaysThatThePeriodIsUnknown(t *testing.T) {
	to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	report := Report{From: to.AddDate(0, -1, 0), To: to, CompleteUntil: to, Timezone: "UTC"}
	for start, want := range map[time.Time]string{to: "after this period", to.Add(-time.Hour): "inside this period"} {
		report.ArchiveFrom = &start
		assert.Contains(t, strings.Join(report.Notes(), "\n"), want)
	}
}
