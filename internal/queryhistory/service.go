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

// Package queryhistory reads finished query telemetry from the ClickHouse
// archive (cloudberry_command_center.statements_part / statements).
package queryhistory

import (
	"context"
	"errors"
	"fmt"
	"regexp/syntax"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

var (
	ErrNotFound = errors.New("historical query not found")
	// ErrInvalidPattern has a text that is made for the user.
	ErrInvalidPattern = errors.New("invalid regular expression")
	ErrSearchTimeout  = errors.New("the search took too long; use a shorter time range or more filters")
)

// patternTimeout is the time limit of a search with a regular expression.
var patternTimeout = 15 * time.Second

const (
	defaultPageSize = 50
	maxPageSize     = 200

	// defaultSearchWindow bounds a search that gives no time range, so an API
	// call without from/to does not scan the whole archive (180 days by TTL).
	defaultSearchWindow = 24 * time.Hour

	// These limits bound the work of one regular expression. ClickHouse checks
	// its time limit only after about 8000 rows. A pattern with a large compiled
	// form, such as (.*[0-9].{100}){5}, needs a minute for that many texts.
	maxPatternLength = 500
	maxPatternSize   = 250

	// applicationMargin widens the time range in which the session samples are
	// searched: a session is sampled at an interval, not at the query start.
	applicationMargin = time.Hour

	// The error text has no column of its own.
	errorExpression = "JSONExtractString(ifNull(_rest, ''), 'message')"

	durationExpression = "dateDiff('millisecond', ifNull(start_time, collect_time), ifNull(end_time, collect_time)) / 1000.0"

	cpuExpression = "ifNull(total_user_seconds, 0) + ifNull(total_kernel_seconds, 0)"

	// The planner's estimate is archived only inside the plan text; the first
	// line has the total for the whole plan, as in "(cost=0.00..431.00 ...".
	// total_totalcost is not a cost: it is execution time, summed over all
	// processes of the query.
	planCostExpression = "toFloat64OrZero(extract(ifNull(plan_text, ''), 'cost=[0-9.]+[.][.]([0-9.]+)'))"

	// A system user query is hidden from history by default, matching the
	// Sessions page behaviour. Callers can opt in with ShowSystem.
	systemUserFilter = "user_name NOT IN ('gpadmin', 'repl', 'monitor')"
)

// Service reads the ClickHouse archive using the same connection settings as
// the enabled ClickHouse writer target. A nil Service means no archive target
// is configured.
type Service struct {
	cfg       config.ClickhouseConfig
	clusterID string

	// mu guards conn and table. The ClickHouse driver keeps its own pool and
	// is safe for concurrent use, so one client serves all requests.
	mu        sync.Mutex
	conn      driver.Conn
	table     string
	tableTime time.Time
}

// tableRecheckInterval is how often a standalone statements table is checked
// again, in case the clustered schema is deployed later.
const tableRecheckInterval = 5 * time.Minute

// NewService returns a history reader for the first enabled ClickHouse writer
// target, or nil when no such target is configured.
func NewService(cfg *config.Config) *Service {
	if cfg == nil || cfg.Writers == nil {
		return nil
	}
	for i := range cfg.Writers.Targets {
		target := &cfg.Writers.Targets[i]
		if target.Enabled && target.Type == "clickhouse" {
			chCfg := target.ClickhouseConfig()
			return &Service{cfg: chCfg, clusterID: cfg.ClusterID}
		}
	}
	return nil
}

// SearchParams filters the archived statements table. Zero values mean no
// filter; time bounds are inclusive.
type SearchParams struct {
	From      time.Time
	To        time.Time
	User      string
	Database  string
	Status    string
	StatKind  string
	QueryText string
	// QueryPattern is an RE2 regular expression; see ValidatePattern.
	QueryPattern string
	// Application matches the application name of the session. The archive has
	// it only in the session samples, so short sessions are never found.
	Application        string
	ErrorText          string
	MinDurationSeconds *float64
	MaxDurationSeconds *float64
	ResourceGroup      string
	MinCPUSeconds      *float64
	MinPeakMemoryKB    *uint64
	MinSpillBytes      *uint64
	MinDiskReadBytes   *uint64
	MinDiskWriteBytes  *uint64
	MinPlanCost        *float64
	ShowSystem         bool
	// Owner limits the result to one user of this cluster, compared exactly.
	// User is then ignored: it matches a part of the name.
	Owner string
	// Scope is an extra condition with its arguments, see usage.HistoryScope.
	// It has its own time range.
	Scope     string
	ScopeArgs []any
	Page      int
	PageSize  int
}

// QuerySummary is one row in the historical query list. QueryID and PlanID are
// strings because ClickHouse stores them as UInt64 and JavaScript cannot
// safely represent all 64-bit integers.
type QuerySummary struct {
	ClusterID    string `json:"clusterId" ch:"cluster_id"`
	Hostname     string `json:"hostname" ch:"hostname"`
	SessID       uint64 `json:"ssid" ch:"sess_id"`
	TmID         uint64 `json:"tmId" ch:"tm_id"`
	Ccnt         uint64 `json:"ccnt" ch:"ccnt"`
	QueryID      string `json:"queryId" ch:"query_id"`
	PlanID       string `json:"planId" ch:"plan_id"`
	UserName     string `json:"user" ch:"user_name"`
	DatabaseName string `json:"database" ch:"database_name"`
	RsgName      string `json:"rsgName" ch:"rsgname"`
	StatKind     string `json:"statKind" ch:"stat_kind"`
	// AggKey tells aggregated rows apart that differ only in resource group or
	// application.
	AggKey               string    `json:"aggKey" ch:"agg_key"`
	QueryStatus          string    `json:"queryStatus" ch:"query_status"`
	StartTime            time.Time `json:"startTime" ch:"start_time"`
	EndTime              time.Time `json:"endTime" ch:"end_time"`
	CollectTime          time.Time `json:"collectTime" ch:"collect_time"`
	Completed            bool      `json:"completed" ch:"completed"`
	QueryText            string    `json:"queryText" ch:"query_text"`
	QuerySlices          uint64    `json:"querySlices" ch:"query_slices"`
	Calls                int64     `json:"calls" ch:"calls"`
	DurationSeconds      float64   `json:"durationSeconds" ch:"duration_seconds"`
	TotalRunningSeconds  float64   `json:"totalRunningSeconds" ch:"total_running_seconds"`
	TotalRss             uint64    `json:"totalRss" ch:"total_rss"`
	TotalSpillTotalBytes uint64    `json:"totalSpillTotalBytes" ch:"total_spill_totalbytes"`
	TotalNtuples         uint64    `json:"totalNtuples" ch:"total_ntuples"`
	TotalNloops          uint64    `json:"totalNloops" ch:"total_nloops"`
	ErrorMessage         string    `json:"errorMessage" ch:"error_message"`
}

// QueryDetail extends a summary with its plan payload and more metrics.
type QueryDetail struct {
	QuerySummary
	// OtherCluster is set when another cluster, which shares the archive, ran
	// the query.
	OtherCluster           bool    `json:"otherCluster"`
	PlanText               string  `json:"planText" ch:"plan_text"`
	PlanJSON               string  `json:"planJson" ch:"plan_json"`
	AnalyzeJSON            string  `json:"analyzeJson" ch:"analyze_json"`
	TemplateQueryText      string  `json:"templateQueryText" ch:"template_query_text"`
	TotalUserSeconds       float64 `json:"totalUserSeconds" ch:"total_user_seconds"`
	TotalKernelSeconds     float64 `json:"totalKernelSeconds" ch:"total_kernel_seconds"`
	TotalVsize             uint64  `json:"totalVsize" ch:"total_vsize"`
	TotalVmPeakKb          uint64  `json:"totalVmPeakKb" ch:"total_vmpeakkb"`
	TotalReadBytes         uint64  `json:"totalReadBytes" ch:"total_readbytes"`
	TotalWriteBytes        uint64  `json:"totalWriteBytes" ch:"total_writebytes"`
	TotalTupleCount        uint64  `json:"totalTupleCount" ch:"total_tuplecount"`
	TotalFirstTuple        float64 `json:"totalFirstTuple" ch:"total_firsttuple"`
	TotalStartup           float64 `json:"totalStartup" ch:"total_startup"`
	TotalSpillFileCount    uint64  `json:"totalSpillFileCount" ch:"total_spill_filecount"`
	TotalSharedBlksHit     uint64  `json:"totalSharedBlksHit" ch:"total_shared_blks_hit"`
	TotalSharedBlksRead    uint64  `json:"totalSharedBlksRead" ch:"total_shared_blks_read"`
	TotalTempBlksRead      uint64  `json:"totalTempBlksRead" ch:"total_temp_blks_read"`
	TotalTempBlksWritten   uint64  `json:"totalTempBlksWritten" ch:"total_temp_blks_written"`
	TotalBlkReadTime       float64 `json:"totalBlkReadTime" ch:"total_blk_read_time"`
	TotalBlkWriteTime      float64 `json:"totalBlkWriteTime" ch:"total_blk_write_time"`
	MinTime                float64 `json:"minTime" ch:"min_time"`
	MaxTime                float64 `json:"maxTime" ch:"max_time"`
	MeanTime               float64 `json:"meanTime" ch:"mean_time"`
	StddevTime             float64 `json:"stddevTime" ch:"stddev_time"`
	TotalTime              float64 `json:"totalTime" ch:"total_time"`
	TotalSentTotalBytes    uint64  `json:"totalSentTotalBytes" ch:"total_sent_totalbytes"`
	TotalReceiveTotalBytes uint64  `json:"totalReceiveTotalBytes" ch:"total_receive_totalbytes"`
	TotalStartupTime       float64 `json:"totalStartupTime" ch:"total_startup_time"`
	TotalTotalCost         float64 `json:"totalTotalCost" ch:"total_totalcost"`
}

type SearchResult struct {
	Queries  []QuerySummary
	Total    uint64
	Page     int
	PageSize int
}

type DetailParams struct {
	SessID      uint64
	TmID        uint64
	Ccnt        uint64
	CollectTime time.Time
	QueryID     string
	PlanID      string
	StatKind    string
	AggKey      string
	// Owner limits the lookup to one user, as in SearchParams.
	Owner string
}

type countRow struct {
	Total uint64 `ch:"total"`
}

// summarySelectColumns selects only the fields needed by the list view.
const summarySelectColumns = `
  cluster_id,
  hostname,
  sess_id,
  tm_id,
  ccnt,
  toString(query_id) AS query_id,
  toString(plan_id) AS plan_id,
  user_name,
  database_name,
  ifNull(rsgname, '') AS rsgname,
  ifNull(stat_kind, '') AS stat_kind,
  toString(agg_key) AS agg_key,
  ifNull(query_status, '') AS query_status,
  ifNull(start_time, collect_time) AS start_time,
  ifNull(end_time, collect_time) AS end_time,
  collect_time,
  ifNull(completed, false) AS completed,
  ifNull(query_text, '') AS query_text,
  ifNull(query_slices, 0) AS query_slices,
  ifNull(calls, 0) AS calls,
  ifNull(total_running_seconds, 0) AS total_running_seconds,
  ifNull(total_rss, 0) AS total_rss,
  ifNull(total_spill_totalbytes, 0) AS total_spill_totalbytes,
  ifNull(total_ntuples, 0) AS total_ntuples,
  ifNull(total_nloops, 0) AS total_nloops,
  ` + errorExpression + ` AS error_message,
  ` + durationExpression + ` AS duration_seconds`

const detailSelectColumns = `
  ifNull(plan_text, '') AS plan_text,
  ifNull(plan_json, '') AS plan_json,
  ifNull(analyze_json, '') AS analyze_json,
  ifNull(template_query_text, '') AS template_query_text,
  ifNull(total_user_seconds, 0) AS total_user_seconds,
  ifNull(total_kernel_seconds, 0) AS total_kernel_seconds,
  toUInt64(ifNull(total_vsize, 0)) AS total_vsize,
  toUInt64(ifNull(total_vmpeakkb, 0)) AS total_vmpeakkb,
  toUInt64(ifNull(total_readbytes, 0)) AS total_readbytes,
  toUInt64(ifNull(total_writebytes, 0)) AS total_writebytes,
  toUInt64(ifNull(total_tuplecount, 0)) AS total_tuplecount,
  ifNull(total_firsttuple, 0) AS total_firsttuple,
  ifNull(total_startup, 0) AS total_startup,
  toUInt64(ifNull(total_spill_filecount, 0)) AS total_spill_filecount,
  toUInt64(ifNull(total_shared_blks_hit, 0)) AS total_shared_blks_hit,
  toUInt64(ifNull(total_shared_blks_read, 0)) AS total_shared_blks_read,
  toUInt64(ifNull(total_temp_blks_read, 0)) AS total_temp_blks_read,
  toUInt64(ifNull(total_temp_blks_written, 0)) AS total_temp_blks_written,
  ifNull(total_blk_read_time, 0) AS total_blk_read_time,
  ifNull(total_blk_write_time, 0) AS total_blk_write_time,
  ifNull(min_time, 0) AS min_time,
  ifNull(max_time, 0) AS max_time,
  ifNull(mean_time, 0) AS mean_time,
  ifNull(stddev_time, 0) AS stddev_time,
  ifNull(total_time, 0) AS total_time,
  toUInt64(ifNull(total_sent_totalbytes, 0)) AS total_sent_totalbytes,
  toUInt64(ifNull(total_receive_totalbytes, 0)) AS total_receive_totalbytes,
  ifNull(total_startup_time, 0) AS total_startup_time,
  ifNull(total_totalcost, 0) AS total_totalcost`

// connect returns the shared ClickHouse client and the statements table,
// opening the client on first use. A failed open is not cached, so the next
// request tries again.
func (s *Service) connect(ctx context.Context) (driver.Conn, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		cfg := s.cfg
		conn, err := clickhouse.NewClient(ctx, &cfg)
		if err != nil {
			return nil, "", fmt.Errorf("open clickhouse: %w", err)
		}
		s.conn = conn
	}
	final := s.table == s.cfg.Database+".statements"
	if s.table == "" || (!final && time.Since(s.tableTime) > tableRecheckInterval) {
		table, err := clickhouse.StatementsTable(ctx, s.conn, s.cfg.Database)
		if err != nil {
			return nil, "", fmt.Errorf("resolve statements table: %w", err)
		}
		s.table = table
		s.tableTime = time.Now()
	}
	return s.conn, s.table, nil
}

// Close releases the shared ClickHouse client.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return nil
	}
	err := s.conn.Close()
	s.conn = nil
	s.table = ""
	s.tableTime = time.Time{}
	return err
}

// ValidatePattern checks a regular expression before it is sent to ClickHouse.
// Go and ClickHouse use the same RE2 syntax.
func ValidatePattern(pattern string) error {
	if len(pattern) > maxPatternLength {
		return fmt.Errorf("%w: it has %d bytes, the limit is %d", ErrInvalidPattern, len(pattern), maxPatternLength)
	}
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidPattern, strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	program, err := syntax.Compile(parsed.Simplify())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidPattern, err)
	}
	size := len(program.Inst)
	for _, inst := range program.Inst {
		// A class such as \pL is one instruction here and many in ClickHouse.
		size += len(inst.Rune) / 16
	}
	if size > maxPatternSize {
		return fmt.Errorf("%w: it is too complex; use fewer or smaller repeat counts", ErrInvalidPattern)
	}
	return nil
}

// searchContext limits the time of a search with a regular expression. The
// driver also passes the deadline to ClickHouse as max_execution_time.
func searchContext(ctx context.Context, p SearchParams) (context.Context, context.CancelFunc) {
	if p.QueryPattern == "" {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, patternTimeout)
}

const (
	codeTimeoutExceeded     = 159
	codeCannotCompileRegexp = 427
)

// searchError replaces errors that the user can do something about.
func searchError(ctx context.Context, action string, err error) error {
	var exception *proto.Exception
	switch {
	// Not errors.Is(err, ...): a failed dial is also a deadline error.
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(context.Cause(ctx), ErrSearchTimeout):
		return ErrSearchTimeout
	case errors.As(err, &exception) && exception.Code == codeTimeoutExceeded:
		return ErrSearchTimeout
	case errors.As(err, &exception) && exception.Code == codeCannotCompileRegexp:
		return fmt.Errorf("%w: ClickHouse does not accept it", ErrInvalidPattern)
	}
	return fmt.Errorf("%s: %w", action, err)
}

// buildWhere returns the filter for the given statements table. Only a request
// with an owner is limited to this cluster: clusters can share an archive, and
// the same name is another user there. Other requests keep the rows of every
// cluster, also those written before cluster_id was changed.
func (s *Service) buildWhere(table string, p SearchParams) (string, []any) {
	clauses := make([]string, 0, 10)
	args := make([]any, 0, 10)

	if !p.From.IsZero() {
		clauses = append(clauses, "ifNull(start_time, collect_time) >= ?")
		args = append(args, p.From)
	}
	if !p.To.IsZero() {
		clauses = append(clauses, "ifNull(start_time, collect_time) <= ?")
		args = append(args, p.To)
	}
	if p.Owner != "" {
		clauses = append(clauses, "cluster_id = ?", "user_name = ?")
		args = append(args, s.clusterID, p.Owner)
	} else if p.User != "" {
		clauses = append(clauses, "positionCaseInsensitive(user_name, ?) > 0")
		args = append(args, p.User)
	}
	if p.Database != "" {
		clauses = append(clauses, "positionCaseInsensitive(database_name, ?) > 0")
		args = append(args, p.Database)
	}
	if p.Status != "" {
		clauses = append(clauses, "ifNull(query_status, '') = ?")
		args = append(args, p.Status)
	}
	if p.StatKind != "" {
		clauses = append(clauses, "ifNull(stat_kind, '') = ?")
		args = append(args, p.StatKind)
	}
	if p.QueryText != "" {
		clauses = append(clauses, "positionCaseInsensitive(ifNull(query_text, ''), ?) > 0")
		args = append(args, p.QueryText)
	}
	if p.QueryPattern != "" {
		clauses = append(clauses, "match(ifNull(query_text, ''), ?)")
		args = append(args, p.QueryPattern)
	}
	if p.ErrorText != "" {
		clauses = append(clauses, "positionCaseInsensitive("+errorExpression+", ?) > 0")
		args = append(args, p.ErrorText)
	}
	if p.Application != "" {
		sessions := strings.Replace(table, ".statements", ".sessions", 1)
		filter := "positionCaseInsensitive(ifNull(application_name, ''), ?) > 0"
		args = append(args, p.Application)
		if !p.From.IsZero() {
			filter += " AND collect_time >= ?"
			args = append(args, p.From.Add(-applicationMargin))
		}
		if !p.To.IsZero() {
			filter += " AND collect_time <= ?"
			args = append(args, p.To.Add(applicationMargin))
		}
		// GLOBAL is needed when both tables are distributed.
		clauses = append(clauses, "(cluster_id, tm_id, sess_id) GLOBAL IN"+
			" (SELECT cluster_id, tm_id, sess_id FROM "+sessions+" WHERE "+filter+")")
	}
	if p.MinDurationSeconds != nil {
		clauses = append(clauses, durationExpression+" >= ?")
		args = append(args, *p.MinDurationSeconds)
	}
	if p.MaxDurationSeconds != nil {
		clauses = append(clauses, durationExpression+" <= ?")
		args = append(args, *p.MaxDurationSeconds)
	}
	if p.ResourceGroup != "" {
		clauses = append(clauses, "positionCaseInsensitive(ifNull(rsgname, ''), ?) > 0")
		args = append(args, p.ResourceGroup)
	}
	if p.MinCPUSeconds != nil {
		clauses = append(clauses, cpuExpression+" >= ?")
		args = append(args, *p.MinCPUSeconds)
	}
	for _, minimum := range []struct {
		column string
		value  *uint64
	}{
		{"total_vmpeakkb", p.MinPeakMemoryKB},
		{"total_spill_totalbytes", p.MinSpillBytes},
		{"total_readbytes", p.MinDiskReadBytes},
		{"total_writebytes", p.MinDiskWriteBytes},
	} {
		if minimum.value != nil {
			clauses = append(clauses, "ifNull("+minimum.column+", 0) >= ?")
			args = append(args, *minimum.value)
		}
	}
	if p.MinPlanCost != nil {
		clauses = append(clauses, planCostExpression+" >= ?")
		args = append(args, *p.MinPlanCost)
	}
	if !p.ShowSystem {
		clauses = append(clauses, systemUserFilter)
	}
	if p.Scope != "" {
		clauses = append(clauses, p.Scope)
		args = append(args, p.ScopeArgs...)
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// normalizeSearchParams clamps the page values and applies the default time
// window when p gives neither bound.
func normalizeSearchParams(p SearchParams, now time.Time) SearchParams {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PageSize <= 0 {
		p.PageSize = defaultPageSize
	}
	if p.PageSize > maxPageSize {
		p.PageSize = maxPageSize
	}
	if p.From.IsZero() && p.To.IsZero() && p.Scope == "" {
		p.From = now.Add(-defaultSearchWindow)
	}
	return p
}

// source returns the FROM operand. FINAL counts a row once that was written
// twice. It is slow, so only the rows behind a usage number, which must agree
// with that number, use it.
func source(table string, p SearchParams) string {
	if p.Scope != "" {
		return table + " FINAL"
	}
	return table
}

const orderNewestFirst = " ORDER BY ifNull(start_time, collect_time) DESC, collect_time DESC, sess_id DESC, ccnt DESC"

// Search returns a page of archived queries matching p.
func (s *Service) Search(ctx context.Context, p SearchParams) (*SearchResult, error) {
	p = normalizeSearchParams(p, time.Now())
	page, pageSize := p.Page, p.PageSize

	conn, table, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	where, args := s.buildWhere(table, p)
	ctx, cancel := searchContext(ctx, p)
	defer cancel()

	var countRows []countRow
	if err := conn.Select(ctx, &countRows,
		fmt.Sprintf("SELECT count() AS total FROM %s %s", source(table, p), where), args...); err != nil {
		return nil, searchError(ctx, "count statements", err)
	}
	total := uint64(0)
	if len(countRows) > 0 {
		total = countRows[0].Total
	}

	result := &SearchResult{Queries: make([]QuerySummary, 0), Total: total, Page: page, PageSize: pageSize}
	if total == 0 {
		return result, nil
	}

	query := fmt.Sprintf("SELECT %s FROM %s %s%s LIMIT ? OFFSET ?",
		summarySelectColumns, source(table, p), where, orderNewestFirst)
	listArgs := make([]any, 0, len(args)+2)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, pageSize, (page-1)*pageSize)
	if err := conn.Select(ctx, &result.Queries, query, listArgs...); err != nil {
		return nil, searchError(ctx, "select statements", err)
	}
	return result, nil
}

// Detail returns one archived query identified by its session/query identity
// and archive collection timestamp.
func (s *Service) Detail(ctx context.Context, p DetailParams) (*QueryDetail, error) {
	conn, table, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}

	where, args := s.buildDetailWhere(p)
	query := fmt.Sprintf("SELECT %s, %s FROM %s %s LIMIT 1", summarySelectColumns, detailSelectColumns, table, where)
	rows := make([]QueryDetail, 0, 1)
	if err := conn.Select(ctx, &rows, query, args...); err != nil {
		return nil, fmt.Errorf("select query detail: %w", err)
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	rows[0].OtherCluster = rows[0].ClusterID != s.clusterID
	return &rows[0], nil
}

func (s *Service) buildDetailWhere(p DetailParams) (string, []any) {
	where := `WHERE sess_id = ? AND tm_id = ? AND ccnt = ? AND collect_time = ? AND toString(query_id) = ? AND toString(plan_id) = ?`
	args := []any{p.SessID, p.TmID, p.Ccnt, p.CollectTime, p.QueryID, p.PlanID}
	if p.StatKind != "" {
		where += " AND ifNull(stat_kind, '') = ?"
		args = append(args, p.StatKind)
	}
	if p.AggKey != "" {
		where += " AND toString(agg_key) = ?"
		args = append(args, p.AggKey)
	}
	if p.Owner != "" {
		where += " AND cluster_id = ? AND user_name = ?"
		args = append(args, s.clusterID, p.Owner)
	}
	return where, args
}
