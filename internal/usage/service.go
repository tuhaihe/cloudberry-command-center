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

// Package usage reports who used how much of the cluster, from the query
// archive in ClickHouse.
package usage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

const (
	// MaxRangeDays is a little more than the default retention of the archive.
	MaxRangeDays = 186

	// maxGroups bounds the memory of one report. The groups with the fewest
	// queries beyond it are summed in one row.
	maxGroups = 10000

	queryTimeout         = 60 * time.Second
	tableRecheckInterval = 5 * time.Minute
)

// ErrInvalid marks errors in the parameters of a report.
var ErrInvalid = errors.New("invalid report parameters")

type GroupBy string

const (
	ByRole          GroupBy = "role"
	ByRoleGroup     GroupBy = "role_group"
	ByDatabase      GroupBy = "database"
	ByResourceGroup GroupBy = "resource_group"
	ByApplication   GroupBy = "application"
)

var groupColumns = map[GroupBy]string{
	ByRole:          "user_name",
	ByRoleGroup:     "user_name",
	ByDatabase:      "database_name",
	ByResourceGroup: "rsgname",
	ByApplication:   "application_name",
}

// Valid reports whether g is a known grouping.
func (g GroupBy) Valid() bool { return groupColumns[g] != "" }

// Kinds of rows that do not stand for one name.
const (
	KindUnknown = "unknown" // the archive has no value
	KindNoGroup = "none"    // the role is in no role group
	KindRest    = "rest"    // all groups beyond maxGroups
)

// Metrics are sums over the finished statements of a period. CPU, disk and
// spill are sums over all processes on all hosts.
type Metrics struct {
	Queries      uint64  `json:"queries" ch:"queries"`
	RunSeconds   float64 `json:"runSeconds" ch:"run_seconds"`
	QueueSeconds float64 `json:"queueSeconds" ch:"queue_seconds"`
	CPUSeconds   float64 `json:"cpuSeconds" ch:"cpu_seconds"`
	ReadBytes    uint64  `json:"readBytes" ch:"read_bytes"`
	WriteBytes   uint64  `json:"writeBytes" ch:"write_bytes"`
	SpillBytes   uint64  `json:"spillBytes" ch:"spill_bytes"`
	Errors       uint64  `json:"errors" ch:"errors"`
	Canceled     uint64  `json:"canceled" ch:"canceled"`
}

func (m *Metrics) add(o Metrics) {
	m.Queries += o.Queries
	m.RunSeconds += o.RunSeconds
	m.QueueSeconds += o.QueueSeconds
	m.CPUSeconds += o.CPUSeconds
	m.ReadBytes += o.ReadBytes
	m.WriteBytes += o.WriteBytes
	m.SpillBytes += o.SpillBytes
	m.Errors += o.Errors
	m.Canceled += o.Canceled
}

// MetricNames are the JSON names of Metrics, in the order of display.
var MetricNames = []string{
	"cpuSeconds", "queries", "runSeconds", "queueSeconds", "spillBytes", "readBytes", "writeBytes", "errors", "canceled",
}

// Value returns the metric with a JSON name of MetricNames.
func (m Metrics) Value(name string) float64 {
	switch name {
	case "queries":
		return float64(m.Queries)
	case "runSeconds":
		return m.RunSeconds
	case "queueSeconds":
		return m.QueueSeconds
	case "cpuSeconds":
		return m.CPUSeconds
	case "readBytes":
		return float64(m.ReadBytes)
	case "writeBytes":
		return float64(m.WriteBytes)
	case "spillBytes":
		return float64(m.SpillBytes)
	case "errors":
		return float64(m.Errors)
	case "canceled":
		return float64(m.Canceled)
	default:
		return 0
	}
}

// Row is the use of one group. Kind is empty for a group with a name; the name
// itself can be empty, for example when a client sets no application name.
type Row struct {
	Name     string  `json:"name"`
	Kind     string  `json:"kind,omitempty"`
	Current  Metrics `json:"current"`
	Previous Metrics `json:"previous"`
}

// Day is the use on one calendar day in the time zone of the report.
type Day struct {
	Date string `json:"date"`
	Metrics
}

// Filter limits a report to exact names. Nil means no limit. An empty role
// group means the roles that are in no group.
type Filter struct {
	Role, Database, ResourceGroup, Application, RoleGroup *string
}

// Params selects a report. The period is From <= t < To.
type Params struct {
	From, To time.Time
	Location *time.Location
	GroupBy  GroupBy
	Filter   Filter
}

type Report struct {
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	PreviousFrom time.Time `json:"previousFrom"`
	Timezone     string    `json:"timezone"`
	GroupBy      GroupBy   `json:"groupBy"`
	Total        Metrics   `json:"total"`
	Previous     Metrics   `json:"previousTotal"`
	// PreviousComplete reports whether the archive covers the previous period.
	// Otherwise a comparison with it is misleading.
	PreviousComplete bool  `json:"previousComplete"`
	Days             []Day `json:"days"`
	Rows             []Row `json:"rows"`
	// CompleteUntil is the time up to which all captured queries are in the
	// archive. Short queries are written in intervals.
	CompleteUntil time.Time `json:"completeUntil"`
	// ArchiveFrom is when the oldest archived query of the cluster ended; nil
	// when the archive is empty.
	ArchiveFrom *time.Time `json:"archiveFrom"`
	// LegacyQueries were archived before the usage columns existed. Their
	// application and queue time are unknown, and the CPU time of queries
	// inside functions is counted twice.
	LegacyQueries uint64 `json:"legacyQueries"`
}

type conn interface {
	Select(ctx context.Context, dest any, query string, args ...any) error
}

// Service reads the archive of one cluster with the settings of the first
// enabled ClickHouse writer target.
type Service struct {
	cfg       config.ClickhouseConfig
	clusterID string
	// settle is how long it takes at most until a finished query is archived.
	settle time.Duration
	// roles returns the direct groups of every database role.
	roles func(ctx context.Context) (map[string][]string, error)

	mu        sync.Mutex
	client    driver.Conn
	table     string
	tableTime time.Time
}

// NewService returns nil when no ClickHouse writer target is enabled. roles
// returns the names of all database roles with the groups they are direct
// members of.
func NewService(cfg *config.Config, roles func(ctx context.Context) (map[string][]string, error)) *Service {
	if cfg == nil || cfg.Writers == nil {
		return nil
	}
	for i := range cfg.Writers.Targets {
		target := &cfg.Writers.Targets[i]
		if target.Enabled && target.Type == "clickhouse" {
			return &Service{
				cfg:       target.ClickhouseConfig(),
				clusterID: cfg.ClusterID,
				settle:    2*cfg.ShortAggInterval + time.Duration(cfg.SegmentGetTimeoutSec*float64(time.Second)) + time.Minute,
				roles:     roles,
			}
		}
	}
	return nil
}

// Settle returns how long after its end a period can still change.
func (s *Service) Settle() time.Duration { return s.settle }

func (s *Service) connect(ctx context.Context) (conn, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		cfg := s.cfg
		client, err := clickhouse.NewClient(ctx, &cfg)
		if err != nil {
			return nil, "", fmt.Errorf("open clickhouse: %w", err)
		}
		s.client = client
	}
	if time.Since(s.tableTime) > tableRecheckInterval {
		table, err := clickhouse.StatementsTable(ctx, s.client, s.cfg.Database)
		if err != nil {
			return nil, "", fmt.Errorf("find statements table: %w", err)
		}
		s.table, s.tableTime = table, time.Now()
	}
	return s.client, s.table, nil
}

const (
	isAggregated = "ifNull(stat_kind, '') = 'SK_AGGREGATED'"

	// usageTime is the time that decides to which period and day a row belongs:
	// the end of a query, or the start of the interval of an aggregated row.
	// All queries of such a row ended in the interval.
	usageTime = "if(" + isAggregated + ", ifNull(start_time, collect_time), collect_time)"
)

// metricColumns has the expression of each metric. The fallbacks are for rows
// that were archived before migration 7.
var metricColumns = [][2]string{
	{"queries", "ifNull(usage_statements, if(" + isAggregated + ", toUInt64(greatest(ifNull(calls, 1), 1)), toUInt64(1)))"},
	{"run_seconds", "ifNull(usage_run_seconds, if(" + isAggregated + ", ifNull(total_time, 0) / 1e9, toFloat64(greatest(dateDiff('second', ifNull(start_time, collect_time), ifNull(end_time, collect_time)), 0))))"},
	{"queue_seconds", "ifNull(usage_queue_seconds, 0)"},
	{"cpu_seconds", "ifNull(usage_cpu_seconds, ifNull(total_running_seconds, 0))"},
	{"read_bytes", "ifNull(usage_read_bytes, toUInt64(ifNull(total_readbytes, 0)))"},
	{"write_bytes", "ifNull(usage_write_bytes, toUInt64(ifNull(total_writebytes, 0)))"},
	{"spill_bytes", "ifNull(usage_spill_bytes, toUInt64(ifNull(total_spill_totalbytes, 0)))"},
	{"errors", "ifNull(usage_errors, toUInt64(ifNull(query_status, '') = 'QUERY_STATUS_ERROR'))"},
	{"canceled", "ifNull(usage_canceled, toUInt64(ifNull(query_status, '') = 'QUERY_STATUS_CANCELED'))"},
}

// resultRow is a sum for one group (ByName) or for one day of one period.
type resultRow struct {
	ByName    uint8   `ch:"by_name"`
	Name      *string `ch:"name"`
	Date      string  `ch:"date"`
	IsCurrent bool    `ch:"is_current"`
	Legacy    uint64  `ch:"legacy"`
	Metrics
}

// Report computes one report.
func (s *Service) Report(ctx context.Context, p Params) (*Report, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, table, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	var groups roleGroups
	if p.GroupBy == ByRoleGroup || p.Filter.RoleGroup != nil {
		if groups, err = s.roleGroups(ctx); err != nil {
			return nil, err
		}
	}
	report := &Report{
		From: p.From, To: p.To, PreviousFrom: previousFrom(p.From, p.To, p.Location),
		Timezone: p.Location.String(), GroupBy: p.GroupBy,
		CompleteUntil: time.Now().Add(-s.settle).UTC().Truncate(time.Second),
	}
	if report.ArchiveFrom, err = s.archiveFrom(ctx, c, table); err != nil {
		return nil, err
	}
	report.PreviousComplete = previousComplete(report.ArchiveFrom, report.PreviousFrom, p.From)
	query, args := reportQuery(table, p.GroupBy, p.Location, p.From, condition(s.clusterID, report.PreviousFrom, p.To, p.Filter, groups))
	var rows []resultRow
	if err = c.Select(ctx, &rows, query, args...); err != nil {
		return nil, fmt.Errorf("read usage: %w", err)
	}
	report.fill(rows, p, groups)
	return report, nil
}

func (p *Params) check() error {
	switch {
	case !p.GroupBy.Valid():
		return fmt.Errorf("%w: unknown grouping", ErrInvalid)
	case p.Location == nil:
		return fmt.Errorf("%w: a time zone is required", ErrInvalid)
	}
	p.From, p.To = p.From.UTC().Truncate(time.Second), p.To.UTC().Truncate(time.Second)
	switch {
	case !p.From.Before(p.To):
		return fmt.Errorf("%w: the range must start before it ends", ErrInvalid)
	case p.To.Sub(p.From) > MaxRangeDays*24*time.Hour:
		return fmt.Errorf("%w: the range must not be longer than %d days", ErrInvalid, MaxRangeDays)
	case p.From.Year() < 2000 || p.To.Year() > 2100:
		return fmt.Errorf("%w: the range is out of bounds", ErrInvalid)
	}
	return nil
}

// LoadLocation returns the time zone with an IANA name, such as Europe/Berlin.
func LoadLocation(name string) (*time.Location, error) {
	location, err := time.LoadLocation(name)
	if err != nil || name == "" || name == "Local" {
		return nil, fmt.Errorf("%w: unknown time zone", ErrInvalid)
	}
	return location, nil
}

// previousFrom returns the start of the period to compare with. It ends at
// from. Whole months are compared with as many months, whole days with as many
// days, so a change of the clock does not move the bounds.
func previousFrom(from, to time.Time, loc *time.Location) time.Time {
	f, t := from.In(loc), to.In(loc)
	if !isMidnight(f) || !isMidnight(t) {
		return from.Add(-to.Sub(from))
	}
	if f.Day() == 1 && t.Day() == 1 {
		months := (t.Year()-f.Year())*12 + int(t.Month()) - int(f.Month())
		return startOfDay(f.Year(), f.Month()-time.Month(months), 1, loc).UTC()
	}
	days := int((t.Sub(f) + 12*time.Hour) / (24 * time.Hour))
	return startOfDay(f.Year(), f.Month(), f.Day()-days, loc).UTC()
}

// startOfDay returns the first moment of a day. Some zones change their clock at
// midnight; the day then starts at 01:00.
func startOfDay(year int, month time.Month, day int, loc *time.Location) time.Time {
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	if start.Hour() == 23 {
		return start.Add(time.Hour)
	}
	return start
}

// previousComplete allows a small gap, because the first query of a cluster
// rarely ends right at the start of a period.
func previousComplete(archiveFrom *time.Time, from, to time.Time) bool {
	return archiveFrom != nil && !archiveFrom.After(from.Add(min(24*time.Hour, to.Sub(from)/20)))
}

func isMidnight(t time.Time) bool {
	return t.Equal(startOfDay(t.Year(), t.Month(), t.Day(), t.Location()))
}

func (s *Service) archiveFrom(ctx context.Context, c conn, table string) (*time.Time, error) {
	var rows []struct {
		Oldest time.Time `ch:"oldest"`
		Count  uint64    `ch:"c"`
	}
	if err := c.Select(ctx, &rows,
		"SELECT min(collect_time) AS oldest, count() AS c FROM "+table+" WHERE cluster_id = ?", s.clusterID); err != nil {
		return nil, fmt.Errorf("find the oldest archived query: %w", err)
	}
	if len(rows) == 0 || rows[0].Count == 0 {
		return nil, nil
	}
	oldest := rows[0].Oldest.UTC()
	return &oldest, nil
}

// scope is a condition on the statements table.
type scope struct {
	where string
	args  []any
}

func condition(clusterID string, from, to time.Time, f Filter, groups roleGroups) scope {
	out := scope{
		// collect_time prunes partitions. An aggregated row has the end of its
		// interval there, which can be after the period.
		where: "cluster_id = ? AND collect_time >= ? AND collect_time < ? AND " + usageTime + " >= ? AND " + usageTime + " < ?",
		args:  []any{clusterID, from, to.Add(24 * time.Hour), from, to},
	}
	for _, exact := range []struct {
		column string
		value  *string
	}{
		{"user_name", f.Role},
		{"database_name", f.Database},
		{"ifNull(rsgname, '')", f.ResourceGroup},
		{"application_name", f.Application},
	} {
		if exact.value != nil {
			out.where += " AND " + exact.column + " = ?"
			out.args = append(out.args, *exact.value)
		}
	}
	if f.RoleGroup != nil {
		operator, users := "IN", groups.members(*f.RoleGroup)
		if *f.RoleGroup == "" {
			operator, users = "NOT IN", groups.grouped()
		}
		// An array parameter also works when it is empty.
		out.where += " AND user_name " + operator + " (SELECT arrayJoin(?))"
		out.args = append(out.args, users)
	}
	return out
}

// HistoryScope returns the condition for the archived queries behind a number
// of a report.
func (s *Service) HistoryScope(ctx context.Context, from, to time.Time, f Filter) (string, []any, error) {
	var groups roleGroups
	if f.RoleGroup != nil {
		var err error
		if groups, err = s.roleGroups(ctx); err != nil {
			return "", nil, err
		}
	}
	out := condition(s.clusterID, from, to, f, groups)
	return out.where, out.args, nil
}

// reportQuery reads the table once for the sums per group and the sums per day
// and period, so that they always agree. FINAL counts a row once that was
// written twice and is not merged yet; both copies are in one partition.
func reportQuery(table string, by GroupBy, loc *time.Location, from time.Time, in scope) (string, []any) {
	name := groupColumns[by]
	if by == ByResourceGroup {
		// The writer stores an unknown resource group as empty text.
		name = "nullIf(ifNull(rsgname, ''), '')"
	}
	inner, sums := make([]string, 0, len(metricColumns)), make([]string, 0, len(metricColumns))
	for _, metric := range metricColumns {
		inner = append(inner, metric[1]+" AS m_"+metric[0])
		sums = append(sums, "sum(m_"+metric[0]+") AS "+metric[0])
	}
	query := fmt.Sprintf(`
SELECT toUInt8(1 - grouping(k)) AS by_name, k AS name, d AS date, c AS is_current,
  sumIf(m_queries, is_legacy) AS legacy,
  %s
FROM (
  SELECT toNullable(toString(%s)) AS k, toString(toDate(%s, ?)) AS d, %s >= ? AS c,
    isNull(usage_statements) AS is_legacy,
    %s
  FROM %s FINAL
  WHERE %s
)
GROUP BY GROUPING SETS ((k, c), (d, c))
ORDER BY by_name, queries DESC, name, is_current
LIMIT %d
SETTINGS do_not_merge_across_partitions_select_final = 1, group_by_use_nulls = 0`,
		strings.Join(sums, ", "), name, usageTime, usageTime, strings.Join(inner, ",\n    "), table, in.where,
		2*maxGroups+4*MaxRangeDays)
	return query, append([]any{loc.String(), from}, in.args...)
}

func (r *Report) fill(rows []resultRow, p Params, groups roleGroups) {
	type key struct{ name, kind string }
	index := make(map[key]*Row)
	days := make(map[string]Metrics)
	var listed Row
	put := func(k key, current bool, m Metrics) {
		row := index[k]
		if row == nil {
			row = &Row{Name: k.name, Kind: k.kind}
			index[k] = row
		}
		if current {
			row.Current.add(m)
		} else {
			row.Previous.add(m)
		}
	}
	for i := range rows {
		row := &rows[i]
		switch {
		case row.ByName == 0 && row.IsCurrent:
			r.Total.add(row.Metrics)
			r.LegacyQueries += row.Legacy
			days[row.Date] = row.Metrics
			continue
		case row.ByName == 0:
			r.Previous.add(row.Metrics)
			continue
		case row.IsCurrent:
			listed.Current.add(row.Metrics)
		default:
			listed.Previous.add(row.Metrics)
		}
		switch {
		case row.Name == nil:
			put(key{kind: KindUnknown}, row.IsCurrent, row.Metrics)
		case p.GroupBy != ByRoleGroup:
			put(key{name: *row.Name}, row.IsCurrent, row.Metrics)
		default:
			of := groups[*row.Name]
			for _, group := range of {
				put(key{name: group}, row.IsCurrent, row.Metrics)
			}
			if len(of) == 0 {
				put(key{kind: KindNoGroup}, row.IsCurrent, row.Metrics)
			}
		}
	}
	if rest := r.Total.Queries - listed.Current.Queries; rest > 0 && rest <= r.Total.Queries {
		put(key{kind: KindRest}, true, r.Total.minus(listed.Current))
	}
	if rest := r.Previous.Queries - listed.Previous.Queries; rest > 0 && rest <= r.Previous.Queries {
		put(key{kind: KindRest}, false, r.Previous.minus(listed.Previous))
	}
	r.Rows = make([]Row, 0, len(index))
	for _, row := range index {
		r.Rows = append(r.Rows, *row)
	}
	r.Days = calendar(p.From, p.To, p.Location, days)
}

// minus is only for the rest of a sum. Rounding must not make it negative.
func (m Metrics) minus(o Metrics) Metrics {
	sub := func(a, b uint64) uint64 { return a - min(a, b) }
	return Metrics{
		Queries: sub(m.Queries, o.Queries), RunSeconds: max(0, m.RunSeconds-o.RunSeconds),
		QueueSeconds: max(0, m.QueueSeconds-o.QueueSeconds), CPUSeconds: max(0, m.CPUSeconds-o.CPUSeconds),
		ReadBytes: sub(m.ReadBytes, o.ReadBytes), WriteBytes: sub(m.WriteBytes, o.WriteBytes),
		SpillBytes: sub(m.SpillBytes, o.SpillBytes), Errors: sub(m.Errors, o.Errors), Canceled: sub(m.Canceled, o.Canceled),
	}
}

// calendar returns one entry for each day of the period, also without queries.
func calendar(from, to time.Time, loc *time.Location, days map[string]Metrics) []Day {
	out := make([]Day, 0, len(days))
	f := from.In(loc)
	// Noon exists on every day of every zone.
	for day := time.Date(f.Year(), f.Month(), f.Day(), 12, 0, 0, 0, loc); ; day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		if date > to.Add(-time.Second).In(loc).Format(time.DateOnly) {
			return out
		}
		out = append(out, Day{Date: date, Metrics: days[date]})
	}
}

// Sort orders the rows by a metric of MetricNames, highest first unless
// ascending, or by name for any other text. Rows without a name are last.
func (r *Report) Sort(metric string, ascending bool) {
	byName := !slices.Contains(MetricNames, metric)
	rank := func(row Row) int {
		switch {
		case row.Kind == KindRest:
			return 2
		case row.Kind != "" && byName:
			return 1
		default:
			return 0
		}
	}
	slices.SortFunc(r.Rows, func(a, b Row) int {
		if last := cmp.Compare(rank(a), rank(b)); last != 0 {
			return last
		}
		order := strings.Compare(a.Name, b.Name)
		if !byName {
			byValue := cmp.Compare(a.Current.Value(metric), b.Current.Value(metric))
			if byValue == 0 {
				return order
			}
			order = byValue
		}
		if ascending {
			return order
		}
		return -order
	})
}
