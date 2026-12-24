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
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

// mailRows is the number of groups in the body of a mail. The CSV has all.
const mailRows = 20

//go:embed mail.html
var mailSource string

var mailTemplate = template.Must(template.New("mail").Parse(mailSource))

var groupTitles = map[GroupBy]string{
	ByRole: "Role", ByRoleGroup: "Role group", ByDatabase: "Database",
	ByResourceGroup: "Resource group", ByApplication: "Application",
}

type mailMetric struct {
	name, title string
	format      func(float64) string
}

var mailMetrics = []mailMetric{
	{"cpuSeconds", "CPU time", formatSeconds},
	{"queries", "Queries", formatCount},
	{"runSeconds", "Run time", formatSeconds},
	{"queueSeconds", "Queue time", formatSeconds},
	{"spillBytes", "Spill", formatBytes},
	{"readBytes", "Disk read", formatBytes},
	{"writeBytes", "Disk write", formatBytes},
	{"errors", "Failed", formatCount},
	{"canceled", "Canceled", formatCount},
}

type mailTotal struct{ Title, Value, Previous, Change string }

type mailRow struct {
	Name, Share string
	Values      []string
}

type mailView struct {
	Name, Cluster, Period, PreviousPeriod, Group, SortTitle string
	Totals                                                  []mailTotal
	Columns                                                 []string
	Rows                                                    []mailRow
	More                                                    int
	Notes                                                   []string
}

// Notes returns what a reader must know to read the numbers correctly.
func (r *Report) Notes() []string {
	var notes []string
	if r.CompleteUntil.Before(r.To) {
		notes = append(notes, "The period is not complete yet: short queries reach the history up to "+
			formatSeconds(time.Since(r.CompleteUntil).Round(time.Minute).Seconds())+" after they end.")
	}
	if r.ArchiveFrom == nil {
		notes = append(notes, "The query history of this cluster is empty.")
	} else if r.ArchiveFrom.After(r.From) {
		where := "inside"
		if !r.ArchiveFrom.Before(r.To) {
			where = "after"
		}
		notes = append(notes, "The query history starts at "+r.ArchiveFrom.In(r.location()).Format("2006-01-02 15:04 MST")+", "+where+" this period.")
	}
	if r.LegacyQueries > 0 {
		notes = append(notes, formatCount(float64(r.LegacyQueries))+" queries were recorded by an older version of Command Center: their application and queue time are unknown, and CPU time inside functions can be counted twice.")
	}
	if r.GroupBy == ByRoleGroup {
		notes = append(notes, "A role counts in each of its groups, so the rows can add up to more than the total. The membership is the one at the time of this report.")
	}
	return append(notes, "Only finished queries are counted, in the period in which they ended. Utility statements, queries that fail while they are planned, and queries that ran while Command Center did not are not captured.")
}

func (r *Report) location() *time.Location {
	location, err := LoadLocation(r.Timezone)
	if err != nil {
		return time.UTC
	}
	return location
}

func (r *Report) label(row *Row) string {
	switch {
	case row.Kind == KindRest:
		return "(all others)"
	case row.Kind == KindNoGroup:
		return "(in no role group)"
	case row.Kind == KindUnknown:
		return "(not recorded)"
	case row.Name == "":
		return "(empty)"
	default:
		return row.Name
	}
}

// mail renders the report. It has names and numbers only, never SQL text.
func (r *Report) mail(d *Definition, clusterID string) (alerts.ReportMail, error) {
	r.Sort(d.SortBy, false)
	location := r.location()
	view := mailView{
		Name: d.Name, Cluster: clusterID, Group: groupTitles[r.GroupBy], Notes: r.Notes(),
		Period:         formatPeriod(r.From, r.To, location),
		PreviousPeriod: formatPeriod(r.PreviousFrom, r.From, location),
	}
	for _, metric := range mailMetrics {
		current, previous := r.Total.Value(metric.name), r.Previous.Value(metric.name)
		total := mailTotal{Title: metric.title, Value: metric.format(current), Previous: "–", Change: "–"}
		if r.PreviousComplete {
			total.Previous = metric.format(previous)
			if previous > 0 {
				total.Change = fmt.Sprintf("%+.0f%%", 100*(current-previous)/previous)
			}
		}
		view.Totals = append(view.Totals, total)
		view.Columns = append(view.Columns, metric.title)
		if metric.name == d.SortBy {
			view.SortTitle = metric.title
		}
	}
	whole := r.Total.Value(d.SortBy)
	for i := range r.Rows[:min(mailRows, len(r.Rows))] {
		row := &r.Rows[i]
		line := mailRow{Name: r.label(row), Share: "–"}
		if whole > 0 {
			line.Share = fmt.Sprintf("%.1f%%", 100*row.Current.Value(d.SortBy)/whole)
		}
		for _, metric := range mailMetrics {
			line.Values = append(line.Values, metric.format(row.Current.Value(metric.name)))
		}
		view.Rows = append(view.Rows, line)
	}
	view.More = len(r.Rows) - len(view.Rows)

	var html bytes.Buffer
	if err := mailTemplate.Execute(&html, view); err != nil {
		return alerts.ReportMail{}, fmt.Errorf("render mail: %w", err)
	}
	data, err := r.csv()
	if err != nil {
		return alerts.ReportMail{}, fmt.Errorf("write CSV: %w", err)
	}
	return alerts.ReportMail{
		Recipients: d.Recipients,
		Subject:    fmt.Sprintf("[%s] %s: %s", clusterID, d.Name, view.Period),
		Text:       view.text(),
		HTML:       html.String(),
		FileName:   "usage-" + r.From.In(location).Format(time.DateOnly) + ".csv",
		CSV:        data,
	}, nil
}

// text is the version for mail programs without HTML.
func (v *mailView) text() string {
	var out strings.Builder
	line := func(parts ...string) { out.WriteString(strings.Join(parts, "") + "\n") }
	line(v.Name)
	line("Cluster: ", v.Cluster)
	line("Period: ", v.Period)
	line()
	for _, total := range v.Totals {
		line(total.Title, ": ", total.Value, " (previous period: ", total.Previous, ")")
	}
	line()
	line("By ", strings.ToLower(v.Group), ", share of ", v.SortTitle, ":")
	for _, row := range v.Rows {
		line("  ", row.Name, ": ", row.Share)
	}
	if v.More > 0 {
		line("  ", strconv.Itoa(v.More), " more in the attached CSV file")
	}
	line()
	for _, note := range v.Notes {
		line("* ", note)
	}
	return out.String()
}

// formatPeriod names whole days by date, with the last day included.
func formatPeriod(from, to time.Time, location *time.Location) string {
	f, t := from.In(location), to.In(location)
	zone := " (" + location.String() + ")"
	if !isMidnight(f) || !isMidnight(t) {
		return f.Format("2006-01-02 15:04") + " to " + t.Format("2006-01-02 15:04") + zone
	}
	first, last := f.Format(time.DateOnly), t.Add(-time.Second).Format(time.DateOnly)
	if first == last {
		return first + zone
	}
	return first + " to " + last + zone
}

func formatCount(value float64) string {
	digits := strconv.FormatFloat(value, 'f', 0, 64)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

func formatSeconds(seconds float64) string {
	switch {
	case seconds >= 48*3600:
		return fmt.Sprintf("%.1f d", seconds/86400)
	case seconds >= 3600:
		return fmt.Sprintf("%.1f h", seconds/3600)
	case seconds >= 60:
		return fmt.Sprintf("%.1f min", seconds/60)
	default:
		return fmt.Sprintf("%.1f s", seconds)
	}
}

func formatBytes(value float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%.0f B", value)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
