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

// Package metricshistory reads host and cluster metrics from the ClickHouse
// tables of migration 0003.
package metricshistory

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

const (
	MaxRangeDays = 31
	MaxRange     = MaxRangeDays * 24 * time.Hour

	queryTimeout         = 10 * time.Second
	tableRecheckInterval = 5 * time.Minute
)

// Point holds the average and the maximum of each metric in one step. Metrics
// without a value in that step are missing.
type Point struct {
	Metrics storage.MetricValues `json:"metrics"`
	Max     storage.MetricValues `json:"max"`
}

type HostPoint struct {
	HostName string `json:"hostName"`
	Point
}

// Frame is one step of a report. Its time is the start of the step.
type Frame struct {
	Time    time.Time   `json:"time"`
	Cluster Point       `json:"cluster"`
	Hosts   []HostPoint `json:"hosts"`
}

type Report struct {
	GeneratedAt time.Time `json:"generatedAt"`
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	Frames      []*Frame  `json:"frames"`
	HostNames   []string  `json:"hostNames"`
	StepSeconds float64   `json:"stepSeconds"`
}

// Params selects the data. Without Host the report has no host series, which
// keeps the size of a report independent of the number of hosts.
type Params struct {
	From, To     time.Time
	Step         time.Duration
	Host         string
	SegmentsOnly bool
}

type conn interface {
	Select(ctx context.Context, dest any, query string, args ...any) error
}

// Service reads the metric history of one cluster with the settings of the
// first enabled ClickHouse writer target.
type Service struct {
	cfg       config.ClickhouseConfig
	clusterID string
	// minStep is two refresh intervals, so that every step has a sample even
	// when a refresh comes a little late.
	minStep time.Duration

	mu        sync.Mutex
	client    driver.Conn
	suffix    string
	tableTime time.Time
}

// NewService returns nil when no ClickHouse writer target is enabled.
func NewService(cfg *config.Config) *Service {
	if cfg == nil || cfg.Writers == nil {
		return nil
	}
	for i := range cfg.Writers.Targets {
		target := &cfg.Writers.Targets[i]
		if target.Enabled && target.Type == "clickhouse" {
			return &Service{
				cfg:       target.ClickhouseConfig(),
				clusterID: cfg.ClusterID,
				minStep:   2 * cfg.ProcfsRefreshInterval,
			}
		}
	}
	return nil
}

// Close releases the ClickHouse client.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return nil
	}
	err := s.client.Close()
	s.client = nil
	s.tableTime = time.Time{}
	return err
}

// connect returns the shared client and the table name suffix: "" for the
// Distributed tables of a clustered schema, "_part" otherwise.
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
	if s.tableTime.IsZero() || time.Since(s.tableTime) > tableRecheckInterval {
		suffix, err := tableSuffix(ctx, s.client, s.cfg.Database)
		if err != nil {
			return nil, "", err
		}
		s.suffix, s.tableTime = suffix, time.Now()
	}
	return s.client, s.suffix, nil
}

type tableCountRow struct {
	Count uint64 `ch:"c"`
}

func tableSuffix(ctx context.Context, c conn, database string) (string, error) {
	var rows []tableCountRow
	if err := c.Select(ctx, &rows,
		"SELECT count() AS c FROM system.tables WHERE database = ? AND name = 'host_metrics'", database); err != nil {
		return "", fmt.Errorf("find metric tables: %w", err)
	}
	if len(rows) > 0 && rows[0].Count > 0 {
		return "", nil
	}
	return "_part", nil
}

var steps = []time.Duration{
	15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute,
	15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour,
}

// PickStep returns the shortest step that is not below minimum or requested
// and gives at most storage.MaxTrendPoints points for the range.
func PickStep(length, minimum, requested time.Duration) time.Duration {
	// The range can start inside a step, which adds one point.
	lowest := max(minimum, requested, length/(storage.MaxTrendPoints-1))
	for _, step := range steps {
		if step >= lowest {
			return step
		}
	}
	return time.Duration(math.Ceil(lowest.Seconds())) * time.Second
}

// GetTrend returns the metrics between From and To.
func (s *Service) GetTrend(ctx context.Context, p Params) (*Report, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	p.Step = PickStep(p.To.Sub(p.From), s.minStep, p.Step)
	return queryTrend(ctx, c, s.cfg.Database, suffix, s.clusterID, p)
}

type bucketRow struct {
	Bucket  int64      `ch:"bucket"`
	Average []*float64 `ch:"average"`
	Maximum []*float64 `ch:"maximum"`
}

func newReport(p Params) *Report {
	return &Report{
		GeneratedAt: time.Now(), From: p.From, To: p.To,
		Frames: make([]*Frame, 0), HostNames: make([]string, 0), StepSeconds: p.Step.Seconds(),
	}
}

// frameSet has the frames of a report by the start of their step.
type frameSet map[int64]*Frame

func (f frameSet) at(bucket int64) *Frame {
	frame, ok := f[bucket]
	if !ok {
		frame = &Frame{
			Time:    time.Unix(bucket, 0).UTC(),
			Cluster: Point{Metrics: storage.MetricValues{}, Max: storage.MetricValues{}},
			Hosts:   make([]HostPoint, 0),
		}
		f[bucket] = frame
	}
	return frame
}

func (f frameSet) sorted(p Params) []*Frame {
	frames := make([]*Frame, 0, len(f))
	seconds := int64(p.Step / time.Second)
	for bucket := p.From.Unix() / seconds * seconds; bucket <= p.To.Unix(); bucket += seconds {
		if frame, ok := f[bucket]; ok {
			frames = append(frames, frame)
		}
	}
	return frames
}

func queryTrend(ctx context.Context, c conn, database, suffix, clusterID string, p Params) (*Report, error) {
	report := newReport(p)
	frames := make(frameSet)
	seconds := int64(p.Step / time.Second)
	hostTable := database + ".host_metrics" + suffix
	clusterTable := database + ".cluster_metrics" + suffix

	var rows []bucketRow
	sumDefs := clusterDefs()
	if err := c.Select(ctx, &rows, clusterFromHostsSQL(hostTable, seconds, sumDefs, p.SegmentsOnly), clusterID, p.From, p.To); err != nil {
		return nil, fmt.Errorf("read host metrics: %w", err)
	}
	for _, row := range rows {
		frames.at(row.Bucket).Cluster.add(sumDefs, row)
	}

	rows = nil
	if err := c.Select(ctx, &rows, bucketSQL(clusterTable, seconds, storage.ClusterCounts, ""), clusterID, p.From, p.To); err != nil {
		return nil, fmt.Errorf("read cluster metrics: %w", err)
	}
	for _, row := range rows {
		frames.at(row.Bucket).Cluster.add(storage.ClusterCounts, row)
	}

	if p.Host != "" {
		report.HostNames = append(report.HostNames, p.Host)
		rows = nil
		if err := c.Select(ctx, &rows, bucketSQL(hostTable, seconds, storage.HostMetrics, " AND hostname = ?"),
			clusterID, p.From, p.To, p.Host); err != nil {
			return nil, fmt.Errorf("read metrics of one host: %w", err)
		}
		for _, row := range rows {
			point := HostPoint{HostName: p.Host, Point: Point{Metrics: storage.MetricValues{}, Max: storage.MetricValues{}}}
			point.add(storage.HostMetrics, row)
			frame := frames.at(row.Bucket)
			frame.Hosts = append(frame.Hosts, point)
		}
	}

	report.Frames = frames.sorted(p)
	return report, nil
}

func (p *Point) add(defs []storage.MetricDef, row bucketRow) {
	for i, def := range defs {
		if i < len(row.Average) && row.Average[i] != nil {
			p.Metrics[def.Name] = *row.Average[i]
		}
		if i < len(row.Maximum) && row.Maximum[i] != nil {
			p.Max[def.Name] = *row.Maximum[i]
		}
	}
}

// Resource groups are measured every 30 seconds, see resgroupSampleInterval in
// package coordinator.
const minGroupStep = time.Minute

// The metrics of a resource group. The stored CPU usage is in percent of a host.
var (
	groupCounts = []storage.MetricDef{
		{Name: storage.MetricRunning, Column: "toFloat64(num_running)"},
		{Name: storage.MetricQueued, Column: "toFloat64(num_queueing)"},
	}
	groupUsage = []storage.MetricDef{
		{Name: storage.MetricCPUUsage, Column: "cpu_usage / 100"},
		{Name: storage.MetricMemoryUsed, Column: "memory_usage_mb * 1048576"},
	}
)

// GetGroupTrend reads the usage of one resource group. The cluster values of
// CPU and memory are the average over all hosts and the highest host. Host and
// SegmentsOnly in p are not used.
func (s *Service) GetGroupTrend(ctx context.Context, group string, p Params) (*Report, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	p.Step = PickStep(p.To.Sub(p.From), max(s.minStep, minGroupStep), p.Step)
	return queryGroupTrend(ctx, c, s.cfg.Database+".resgroup_metrics"+suffix, s.clusterID, group, p)
}

func queryGroupTrend(ctx context.Context, c conn, table, clusterID, group string, p Params) (*Report, error) {
	report := newReport(p)
	frames := make(frameSet)
	for _, part := range []struct {
		defs   []storage.MetricDef
		filter string
	}{
		{groupCounts, " AND group_name = ? AND hostname = ''"},
		{groupUsage, " AND group_name = ? AND hostname != ''"},
	} {
		var rows []bucketRow
		query := bucketSQL(table, int64(p.Step/time.Second), part.defs, part.filter)
		if err := c.Select(ctx, &rows, query, clusterID, p.From, p.To, group); err != nil {
			return nil, fmt.Errorf("read resource group metrics: %w", err)
		}
		for _, row := range rows {
			frames.at(row.Bucket).Cluster.add(part.defs, row)
		}
	}
	report.Frames = frames.sorted(p)
	return report, nil
}

func clusterDefs() []storage.MetricDef {
	defs := make([]storage.MetricDef, 0, len(storage.HostMetrics))
	for _, def := range storage.HostMetrics {
		if !def.HostOnly {
			defs = append(defs, def)
		}
	}
	return defs
}

const timeFilter = "cluster_id = ? AND collect_time >= ? AND collect_time <= ?"

// aggregates returns the average and maximum of the columns as two arrays, in
// the order of defs.
func aggregates(defs []storage.MetricDef) string {
	averages, maxima := make([]string, len(defs)), make([]string, len(defs))
	for i, def := range defs {
		averages[i] = "avg(" + def.Column + ")"
		maxima[i] = "max(" + def.Column + ")"
	}
	return "[" + strings.Join(averages, ", ") + "] AS average, [" + strings.Join(maxima, ", ") + "] AS maximum"
}

func bucketExpr(column string, seconds int64) string {
	return fmt.Sprintf("toInt64(intDiv(toUnixTimestamp(toDateTime(%s)), %d) * %d) AS bucket", column, seconds, seconds)
}

func bucketSQL(table string, seconds int64, defs []storage.MetricDef, filter string) string {
	return fmt.Sprintf("SELECT %s, %s FROM %s WHERE %s%s GROUP BY bucket ORDER BY bucket",
		bucketExpr("collect_time", seconds), aggregates(defs), table, timeFilter, filter)
}

// clusterFromHostsSQL first combines the hosts of each sample and then the
// samples of each step, so the maximum is the highest cluster value and not the
// sum of maxima reached at different times. As in the live trend, a sum is NULL
// while one host has no value.
func clusterFromHostsSQL(table string, seconds int64, defs []storage.MetricDef, segmentsOnly bool) string {
	perSample := make([]string, len(defs))
	outer := make([]storage.MetricDef, len(defs))
	for i, def := range defs {
		// The aliases differ from the columns: ClickHouse would otherwise use
		// the alias inside the aggregates next to it.
		alias := "v_" + def.Column
		outer[i] = storage.MetricDef{Column: alias}
		if def.Sum {
			perSample[i] = fmt.Sprintf("if(count(%[1]s) = count(), sum(%[1]s), NULL) AS %[2]s", def.Column, alias)
		} else {
			perSample[i] = fmt.Sprintf("avg(%s) AS %s", def.Column, alias)
		}
	}
	filter := timeFilter
	if segmentsOnly {
		filter += " AND segment_count > 0"
	}
	return fmt.Sprintf(
		"SELECT %s, %s FROM (SELECT collect_time AS sample_time, %s FROM %s WHERE %s GROUP BY collect_time) GROUP BY bucket ORDER BY bucket",
		bucketExpr("sample_time", seconds), aggregates(outer), strings.Join(perSample, ", "), table, filter)
}
