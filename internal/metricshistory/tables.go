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

package metricshistory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/apache/cloudberry-command-center/internal/gp"
	sink "github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

const (
	// maxPlans and maxPlanBytes bound the plans read from the query history.
	maxPlans     = 500
	maxPlanBytes = 1_000_000

	// minGrowthSeconds is the shortest time between two sizes that gives a
	// growth per day. It is a little less than a day, because a scan does not
	// start at exactly the same time every night.
	minGrowthSeconds = 20 * 60 * 60
)

// StoreTableSizes saves the sizes of one maintenance scan.
func (s *Service) StoreTableSizes(ctx context.Context, scan *gp.DatabaseScan) error {
	if _, _, err := s.connect(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	batch, err := client.PrepareBatch(ctx, fmt.Sprintf(
		"INSERT INTO %s.%s (cluster_id, database_name, schema_name, table_name, collect_time, tables, table_bytes, index_bytes)",
		s.cfg.Database, sink.TableTableSizes))
	if err != nil {
		return fmt.Errorf("prepare table sizes: %w", err)
	}
	at := scan.ScannedAt.UTC()
	for i := range scan.Tables {
		table := &scan.Tables[i]
		err = cmp.Or(err, batch.Append(s.clusterID, scan.Database, table.Schema, table.Table, at,
			uint32(1), uint64(table.TableBytes), uint64(table.IndexBytes)))
	}
	for _, rest := range scan.Rest {
		err = cmp.Or(err, batch.Append(s.clusterID, scan.Database, rest.Schema, "", at,
			uint32(rest.Tables), uint64(rest.TableBytes), uint64(rest.IndexBytes)))
	}
	if err != nil {
		_ = batch.Abort()
		return fmt.Errorf("add table sizes: %w", err)
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("save table sizes: %w", err)
	}
	return nil
}

type planRow struct {
	Database string    `ch:"database_name"`
	Text     string    `ch:"plan"`
	At       time.Time `ch:"at"`
}

// PlanEstimates returns the wrong row estimates of the queries since a time, by
// database.
func (s *Service) PlanEstimates(ctx context.Context, since time.Time) (map[string][]gp.PlanEstimate, error) {
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	return queryPlanEstimates(ctx, c, s.cfg.Database, suffix, s.clusterID, since)
}

func queryPlanEstimates(ctx context.Context, c conn, database, suffix, clusterID string, since time.Time) (map[string][]gp.PlanEstimate, error) {
	var rows []planRow
	if err := c.Select(ctx, &rows, fmt.Sprintf(`SELECT database_name, assumeNotNull(analyze_text) AS plan, collect_time AS at
FROM %s.statements%s
WHERE cluster_id = ? AND collect_time >= ? AND analyze_text != '' AND length(analyze_text) <= %d
ORDER BY collect_time DESC LIMIT %d`, database, suffix, maxPlanBytes, maxPlans), clusterID, since); err != nil {
		return nil, fmt.Errorf("read plans: %w", err)
	}
	found := make(map[string]map[string]*gp.PlanEstimate)
	for _, row := range rows {
		if found[row.Database] == nil {
			found[row.Database] = make(map[string]*gp.PlanEstimate)
		}
		gp.AddPlanEstimates(found[row.Database], row.Text, row.At)
	}
	result := make(map[string][]gp.PlanEstimate, len(found))
	for name, estimates := range found {
		result[name] = gp.WorstEstimates(estimates)
	}
	return result, nil
}

// GrowthQuery selects the tables of a growth report.
type GrowthQuery struct {
	Since    time.Time
	Database string
	Search   string // part of schema.table
	Page     int
	PageSize int
}

// Growth is the change of a size between the first and the last scan.
type Growth struct {
	Database   string    `json:"database" ch:"database_name"`
	Schema     string    `json:"schema,omitempty" ch:"schema_name"`
	Table      string    `json:"table,omitempty" ch:"table_name"`
	FirstAt    time.Time `json:"firstAt" ch:"first_at"`
	LastAt     time.Time `json:"lastAt" ch:"last_at"`
	FirstBytes uint64    `json:"firstBytes" ch:"first_bytes"`
	LastBytes  uint64    `json:"lastBytes" ch:"last_bytes"`
	// BytesPerDay is nil when the scans are less than a day apart.
	BytesPerDay *float64 `json:"bytesPerDay" ch:"bytes_per_day"`
	Total       uint64   `json:"-" ch:"total"`
}

// SizePoint is a size at the time of one scan.
type SizePoint struct {
	Database   string    `json:"database,omitempty" ch:"database_name"`
	Time       time.Time `json:"time" ch:"collect_time"`
	TableBytes uint64    `json:"tableBytes" ch:"table_sum"`
	IndexBytes uint64    `json:"indexBytes" ch:"index_sum"`
}

// GrowthReport has the growth of the databases and one page of tables, the
// fastest growing first.
type GrowthReport struct {
	Databases []Growth    `json:"databases"`
	Points    []SizePoint `json:"points"`
	Items     []Growth    `json:"items"`
	Total     uint64      `json:"total"`
	Page      int         `json:"page"`
	PageSize  int         `json:"pageSize"`
}

// TableGrowth compares the first and the last size since q.Since.
func (s *Service) TableGrowth(ctx context.Context, q GrowthQuery) (*GrowthReport, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	return queryGrowth(ctx, c, s.sizeTable(suffix), s.clusterID, q)
}

func (s *Service) sizeTable(suffix string) string {
	return s.cfg.Database + "." + strings.TrimSuffix(sink.TableTableSizes, "_part") + suffix
}

func queryGrowth(ctx context.Context, c conn, table, clusterID string, q GrowthQuery) (*GrowthReport, error) {
	report := &GrowthReport{
		Databases: make([]Growth, 0), Points: make([]SizePoint, 0), Items: make([]Growth, 0),
		Page: q.Page, PageSize: q.PageSize,
	}
	filter, args := "cluster_id = ? AND collect_time >= ?", []any{clusterID, q.Since}
	if q.Database != "" {
		filter += " AND database_name = ?"
		args = append(args, q.Database)
	}
	if err := c.Select(ctx, &report.Points, fmt.Sprintf(`SELECT database_name, collect_time,
  sum(table_bytes) AS table_sum, sum(index_bytes) AS index_sum
FROM %s WHERE %s GROUP BY database_name, collect_time ORDER BY database_name, collect_time`, table, filter), args...); err != nil {
		return nil, fmt.Errorf("read database sizes: %w", err)
	}
	report.Databases = databaseGrowth(report.Points)

	// Only tables of the newest scan of a database: the others were dropped or
	// are too small to be listed.
	itemFilter, itemArgs := filter+" AND table_name != ''", append([]any{}, args...)
	if q.Search != "" {
		itemFilter += " AND positionCaseInsensitive(concat(schema_name, '.', table_name), ?) > 0"
		itemArgs = append(itemArgs, q.Search)
	}
	itemArgs = append(itemArgs, args...)
	if err := c.Select(ctx, &report.Items, fmt.Sprintf(`SELECT database_name, schema_name, table_name,
  min(collect_time) AS first_at, max(collect_time) AS last_at,
  argMin(table_bytes + index_bytes, collect_time) AS first_bytes,
  argMax(table_bytes + index_bytes, collect_time) AS last_bytes,
  if(dateDiff('second', first_at, last_at) >= %d,
     (toFloat64(last_bytes) - toFloat64(first_bytes)) * 86400 / dateDiff('second', first_at, last_at), NULL) AS bytes_per_day,
  count() OVER () AS total
FROM %s WHERE %s
GROUP BY database_name, schema_name, table_name
HAVING (database_name, last_at) GLOBAL IN (SELECT database_name, max(collect_time) FROM %s WHERE %s GROUP BY database_name)
ORDER BY bytes_per_day DESC NULLS LAST, last_bytes DESC, database_name, schema_name, table_name
LIMIT %d OFFSET %d`, minGrowthSeconds, table, itemFilter, table, filter, q.PageSize, (q.Page-1)*q.PageSize), itemArgs...); err != nil {
		return nil, fmt.Errorf("read table growth: %w", err)
	}
	if len(report.Items) > 0 {
		report.Total = report.Items[0].Total
	}
	return report, nil
}

// databaseGrowth expects the points sorted by database and time.
func databaseGrowth(points []SizePoint) []Growth {
	result := make([]Growth, 0)
	for _, point := range points {
		size := point.TableBytes + point.IndexBytes
		if len(result) == 0 || result[len(result)-1].Database != point.Database {
			result = append(result, Growth{Database: point.Database, FirstAt: point.Time, FirstBytes: size})
		}
		last := &result[len(result)-1]
		last.LastAt, last.LastBytes = point.Time, size
		if seconds := last.LastAt.Sub(last.FirstAt).Seconds(); seconds >= minGrowthSeconds {
			perDay := (float64(last.LastBytes) - float64(last.FirstBytes)) * 86400 / seconds
			last.BytesPerDay = &perDay
		}
	}
	return result
}

// TableHistory returns the sizes of one table, oldest first.
func (s *Service) TableHistory(ctx context.Context, database, schema, table string, since time.Time) ([]SizePoint, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	points := make([]SizePoint, 0)
	if err := c.Select(ctx, &points, fmt.Sprintf(`SELECT collect_time, table_bytes AS table_sum, index_bytes AS index_sum
FROM %s
WHERE cluster_id = ? AND database_name = ? AND schema_name = ? AND table_name = ? AND collect_time >= ?
ORDER BY collect_time`, s.sizeTable(suffix)), s.clusterID, database, schema, table, since); err != nil {
		return nil, fmt.Errorf("read the sizes of a table: %w", err)
	}
	return points, nil
}

// SchemaOutdated says whether err means that a table or column of a later
// migration is missing.
func SchemaOutdated(err error) bool {
	const unknownTable, unknownIdentifier = 60, 47
	var exception *clickhouse.Exception
	return errors.As(err, &exception) && (exception.Code == unknownTable || exception.Code == unknownIdentifier)
}
