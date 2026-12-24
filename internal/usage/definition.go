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
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Frequencies of a scheduled report.
const (
	Daily   = "daily"   // the day before
	Weekly  = "weekly"  // the seven days before
	Monthly = "monthly" // the calendar month before
)

const (
	maxNameRunes  = 100
	maxRecipients = 50
)

// Definition is a scheduled report.
type Definition struct {
	ID string `json:"id"`
	// Version changes with each change, so that nobody overwrites the change
	// of another admin.
	Version   int     `json:"version"`
	Name      string  `json:"name"`
	Enabled   bool    `json:"enabled"`
	GroupBy   GroupBy `json:"groupBy"`
	SortBy    string  `json:"sortBy"`
	Frequency string  `json:"frequency"`
	// Weekday counts from Sunday = 0 and is for Weekly only, MonthDay (1-28)
	// for Monthly only.
	Weekday  int `json:"weekday"`
	MonthDay int `json:"monthDay"`
	// Time is HH:MM in Timezone, an IANA name.
	Time       string   `json:"time"`
	Timezone   string   `json:"timezone"`
	Channel    string   `json:"channel"`
	Recipients []string `json:"recipients"`
}

func (d *Definition) normalize() error {
	invalid := func(text string) error { return fmt.Errorf("%w: %s", ErrInvalid, text) }
	d.Name = strings.TrimSpace(d.Name)
	if d.Name == "" || len([]rune(d.Name)) > maxNameRunes || strings.ContainsFunc(d.Name, unicode.IsControl) {
		return invalid(fmt.Sprintf("the name must have 1 to %d characters on one line", maxNameRunes))
	}
	if !d.GroupBy.Valid() {
		return invalid("unknown grouping")
	}
	if d.SortBy == "" {
		d.SortBy = MetricNames[0]
	}
	if !slices.Contains(MetricNames, d.SortBy) {
		return invalid("unknown sort column")
	}
	switch d.Frequency {
	case Daily:
		d.Weekday, d.MonthDay = 0, 0
	case Weekly:
		if d.MonthDay = 0; d.Weekday < 0 || d.Weekday > 6 {
			return invalid("the weekday must be 0 (Sunday) to 6")
		}
	case Monthly:
		// Every month has these days.
		if d.Weekday = 0; d.MonthDay < 1 || d.MonthDay > 28 {
			return invalid("the day of the month must be 1 to 28")
		}
	default:
		return invalid("the frequency must be daily, weekly or monthly")
	}
	if clock, err := time.Parse("15:04", d.Time); err != nil || clock.Format("15:04") != d.Time {
		return invalid("the time must be HH:MM")
	}
	if _, err := LoadLocation(d.Timezone); err != nil {
		return err
	}
	if len(d.Recipients) == 0 || len(d.Recipients) > maxRecipients {
		return invalid(fmt.Sprintf("a report needs 1 to %d recipients", maxRecipients))
	}
	seen := make(map[string]bool, len(d.Recipients))
	for _, address := range d.Recipients {
		key := strings.ToLower(address)
		if seen[key] {
			return invalid("a recipient is listed twice")
		}
		seen[key] = true
	}
	return nil
}

func (d *Definition) location() *time.Location {
	location, err := LoadLocation(d.Timezone)
	if err != nil {
		return time.UTC // normalize has checked the name
	}
	return location
}

// sameSchedule reports whether both send at the same times.
func (d *Definition) sameSchedule(o *Definition) bool {
	return d.Enabled == o.Enabled && d.Frequency == o.Frequency && d.Weekday == o.Weekday &&
		d.MonthDay == o.MonthDay && d.Time == o.Time && d.Timezone == o.Timezone
}

// A calendar day is its date at noon UTC, so that adding days never meets a
// change of the clock.
func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC)
}

func parseDay(date string) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, date)
	return day.Add(12 * time.Hour), err
}

func (d *Definition) runsOn(day time.Time) bool {
	switch d.Frequency {
	case Weekly:
		return int(day.Weekday()) == d.Weekday
	case Monthly:
		return day.Day() == d.MonthDay
	default:
		return true
	}
}

// at returns the planned time on a day. A time that the change of the clock
// skips becomes the same time after the gap; one that comes twice is taken once.
func (d *Definition) at(day time.Time) time.Time {
	clock, _ := time.Parse("15:04", d.Time)
	return time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, d.location())
}

// period returns the range that the run on a day reports.
func (d *Definition) period(day time.Time) (from, to time.Time) {
	location := d.location()
	midnight := func(year int, month time.Month, dayOfMonth int) time.Time {
		return startOfDay(year, month, dayOfMonth, location).UTC()
	}
	year, month, date := day.Date()
	switch d.Frequency {
	case Monthly:
		return midnight(year, month-1, 1), midnight(year, month, 1)
	case Weekly:
		return midnight(year, month, date-7), midnight(year, month, date)
	default:
		return midnight(year, month, date-1), midnight(year, month, date)
	}
}

// dueAt is the planned time of the run on a day, or later when the archive
// still misses queries of the period.
func (d *Definition) dueAt(day time.Time, settle time.Duration) time.Time {
	at := d.at(day)
	if _, to := d.period(day); at.Before(to.Add(settle)) {
		return to.Add(settle)
	}
	return at
}

// latestDay returns the last day whose run is due at now, or the zero time.
func (d *Definition) latestDay(now time.Time, settle time.Duration) time.Time {
	day := dayOf(now.In(d.location()))
	for range 32 { // the longest gap between two runs is 31 days
		if d.runsOn(day) && !now.Before(d.dueAt(day, settle)) {
			return day
		}
		day = day.AddDate(0, 0, -1)
	}
	return time.Time{}
}

// nextDay returns the first day after a day that has a run.
func (d *Definition) nextDay(after time.Time) time.Time {
	day := after.AddDate(0, 0, 1)
	for !d.runsOn(day) {
		day = day.AddDate(0, 0, 1)
	}
	return day
}
