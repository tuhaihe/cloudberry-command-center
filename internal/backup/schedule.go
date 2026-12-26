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

package backup

import (
	"slices"
	"strings"
	"time"
	"unicode"
)

// Frequencies of a schedule.
const (
	Daily   = "daily"
	Weekly  = "weekly"
	Monthly = "monthly"
)

const (
	maxNameRunes     = 100
	maxLateMinutes   = 24 * 60
	maxFullEveryDays = 366
)

// Schedule is a backup that runs regularly.
type Schedule struct {
	ID string `json:"id"`
	// Version changes with each change, so that nobody overwrites the change
	// of another admin.
	Version int    `json:"version"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`

	Frequency string `json:"frequency"`
	// Weekdays count from Sunday = 0 and are for Weekly only, MonthDay (1-28)
	// is for Monthly only.
	Weekdays []int `json:"weekdays,omitempty"`
	MonthDay int   `json:"monthDay,omitempty"`
	// Time is HH:MM in Timezone, an IANA name.
	Time     string `json:"time"`
	Timezone string `json:"timezone"`
	// LateMinutes is how much later than planned a backup may still start, when
	// Command Center was down or another operation was running.
	LateMinutes int `json:"lateMinutes"`

	Options Options `json:"options"`
	// FullEveryDays is for incremental backups: a new full backup is taken when
	// the last one is this old, or when there is none to continue.
	FullEveryDays int       `json:"fullEveryDays,omitempty"`
	Retention     Retention `json:"retention"`

	UpdatedBy string     `json:"updatedBy,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

func (s *Schedule) normalize() error {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || len([]rune(s.Name)) > maxNameRunes || strings.ContainsFunc(s.Name, unicode.IsControl) {
		return invalid("the name must have 1 to %d characters on one line", maxNameRunes)
	}
	switch s.Frequency {
	case Daily:
		s.Weekdays, s.MonthDay = nil, 0
	case Weekly:
		s.MonthDay = 0
		s.Weekdays = slices.Clone(s.Weekdays)
		slices.Sort(s.Weekdays)
		s.Weekdays = slices.Compact(s.Weekdays)
		if len(s.Weekdays) == 0 || s.Weekdays[0] < 0 || s.Weekdays[len(s.Weekdays)-1] > 6 {
			return invalid("choose at least one weekday, 0 (Sunday) to 6")
		}
	case Monthly:
		// Every month has these days.
		if s.Weekdays = nil; s.MonthDay < 1 || s.MonthDay > 28 {
			return invalid("the day of the month must be 1 to 28")
		}
	default:
		return invalid("the frequency must be daily, weekly or monthly")
	}
	if clock, err := time.Parse("15:04", s.Time); err != nil || clock.Format("15:04") != s.Time {
		return invalid("the time must be HH:MM")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "" || s.Timezone == "Local" {
		return invalid("unknown time zone")
	}
	if s.LateMinutes < 1 || s.LateMinutes > maxLateMinutes {
		return invalid("a backup may start 1 to %d minutes late", maxLateMinutes)
	}
	if err := s.Options.normalize(); err != nil {
		return err
	}
	if s.Options.Type != TypeIncremental {
		s.FullEveryDays = 0
	} else if s.FullEveryDays < 1 || s.FullEveryDays > maxFullEveryDays {
		return invalid("a full backup is needed every 1 to %d days", maxFullEveryDays)
	}
	return s.Retention.normalize()
}

func (s *Schedule) location() *time.Location {
	location, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.UTC // normalize has checked the name
	}
	return location
}

// plannedOn returns the planned time on the calendar day of t, if there is one.
// A time that the change of the clock skips becomes the same time after the
// gap; one that comes twice is taken once.
func (s *Schedule) plannedOn(year int, month time.Month, day int) (time.Time, bool) {
	date := time.Date(year, month, day, 12, 0, 0, 0, time.UTC)
	if s.Frequency == Weekly && !slices.Contains(s.Weekdays, int(date.Weekday())) || s.Frequency == Monthly && date.Day() != s.MonthDay {
		return time.Time{}, false
	}
	clock, _ := time.Parse("15:04", s.Time)
	at := time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, s.location())
	if at.Hour() != clock.Hour() || at.Minute() != clock.Minute() {
		// time.Date may take either side of the gap. The offset from before it
		// gives the later one.
		_, offset := at.Add(-12 * time.Hour).Zone()
		at = time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), -offset, 0, time.UTC).In(s.location())
	}
	return at, true
}

// maxGapDays is longer than the time between two runs of any schedule.
const maxGapDays = 33

// next returns the first planned time after t.
func (s *Schedule) next(t time.Time) time.Time {
	year, month, day := t.In(s.location()).Date()
	for i := range maxGapDays {
		if at, ok := s.plannedOn(year, month, day+i); ok && at.After(t) {
			return at
		}
	}
	return time.Time{}
}

// latest returns the last planned time that is not after t.
func (s *Schedule) latest(t time.Time) time.Time {
	year, month, day := t.In(s.location()).Date()
	for i := range maxGapDays {
		if at, ok := s.plannedOn(year, month, day-i); ok && !at.After(t) {
			return at
		}
	}
	return time.Time{}
}

// sameTimes reports whether both run at the same times.
func (s *Schedule) sameTimes(o *Schedule) bool {
	return s.Enabled == o.Enabled && s.Frequency == o.Frequency && slices.Equal(s.Weekdays, o.Weekdays) &&
		s.MonthDay == o.MonthDay && s.Time == o.Time && s.Timezone == o.Timezone
}
