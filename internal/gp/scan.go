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

package gp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// DatabaseScan is the result of one maintenance scan of one database.
type DatabaseScan struct {
	Database   string    `json:"database"`
	ScannedAt  time.Time `json:"scannedAt"`
	DurationMs int64     `json:"durationMs"`

	Tables          []TableInfo      `json:"tables"` // the largest tables, largest first
	Rest            []SchemaRest     `json:"rest"`
	Activity        ActivityStatus   `json:"activity"`
	Recommendations []Recommendation `json:"recommendations"`

	// Skew comes from the last scan that counted rows, at SkewCheckedAt.
	Skew          []StorageSkew `json:"skew"`
	SkewCheckedAt *time.Time    `json:"skewCheckedAt,omitempty"`

	// Warnings lists checks that were skipped or are incomplete.
	Warnings []string `json:"warnings,omitempty"`
	// Incomplete is set when the time ended before all checks were done.
	Incomplete bool `json:"-"`
}

// ScanOptions tunes ScanDatabase.
type ScanOptions struct {
	Thresholds config.RecommendationsConfig
	// Quick leaves out the checks that read table data.
	Quick bool
	// Estimates are wrong row estimates from the query history.
	Estimates []PlanEstimate
}

// DatabaseNames lists the databases a scan covers.
func DatabaseNames(ctx context.Context) ([]string, error) {
	conn, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	return databaseNames(ctx, conn)
}

// ScanDatabase collects the sizes, the activity and the maintenance needs of
// the tables of one database. previous is its last result, or nil. When ctx
// ends during the costly checks, the result has what was collected until then.
func ScanDatabase(ctx context.Context, database string, previous *DatabaseScan, opts ScanOptions) (*DatabaseScan, error) {
	base, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	var scan *DatabaseScan
	_, err = forEachNamedDatabase(ctx, base, []string{database}, func(ctx context.Context, _ string, conn *Connection) error {
		var scanErr error
		scan, scanErr = scanDatabase(ctx, conn, database, previous, opts)
		return scanErr
	}, failOnDatabaseError)
	if err != nil {
		return nil, err
	}
	return scan, nil
}

func scanDatabase(ctx context.Context, conn *Connection, database string, previous *DatabaseScan, opts ScanOptions) (*DatabaseScan, error) {
	start := time.Now()
	if _, err := conn.db.ExecContext(ctx, "SET lock_timeout = '"+scanLockTimeout+"'"); err != nil {
		return nil, fmt.Errorf("set lock_timeout: %w", err)
	}
	locked, lockedTables, err := lockedRelations(ctx, conn)
	if err != nil {
		return nil, err
	}
	scan := &DatabaseScan{Database: database, ScannedAt: start, Skew: make([]StorageSkew, 0)}
	if len(locked) > 0 {
		scan.Warnings = append(scan.Warnings,
			fmt.Sprintf("Tables with an exclusive lock on them or on an index were not checked: %d. Their last known sizes are shown.", lockedTables))
	}
	if scan.Tables, scan.Rest, err = collectLargestTables(ctx, conn, locked, scanMaxTables); err != nil {
		return nil, err
	}
	scan.Tables = addLockedTables(scan.Tables, previous, locked)
	if err = collectActivity(ctx, conn, scan, previous); err != nil {
		return nil, err
	}
	if previous != nil && opts.Thresholds.SkewMaxTables > 0 {
		scan.Skew, scan.SkewCheckedAt = previous.Skew, previous.SkewCheckedAt
	}
	findings, err := collectFindings(ctx, conn, scan, locked, opts)
	if err != nil {
		return nil, err
	}
	scan.Recommendations = groupFindings(database, findings)
	scan.DurationMs = time.Since(start).Milliseconds()
	return scan, nil
}

// addLockedTables adds what the previous scan knew about the locked tables,
// and puts the largest table first. Without the locked tables the size of the
// database would drop for one day.
func addLockedTables(tables []TableInfo, previous *DatabaseScan, locked []uint32) []TableInfo {
	if previous != nil {
		for i := range previous.Tables {
			if slices.Contains(locked, previous.Tables[i].OID) {
				tables = append(tables, previous.Tables[i])
			}
		}
	}
	slices.SortStableFunc(tables, func(a, b TableInfo) int { return cmp.Compare(b.SizeBytes(), a.SizeBytes()) })
	return tables
}

// collectFindings runs the checks from cheap to costly. A failed check is a
// warning; the others still give a result.
func collectFindings(ctx context.Context, conn *Connection, scan *DatabaseScan, locked []uint32, opts ScanOptions) ([]finding, error) {
	thresholds := opts.Thresholds
	findings := make([]finding, 0)
	incomplete := false
	run := func(name string, check func() ([]finding, error)) {
		if ctx.Err() != nil {
			incomplete = true
			return
		}
		found, err := check()
		findings = append(findings, found...)
		if ctx.Err() != nil {
			incomplete = true
		} else if err != nil {
			scan.Warnings = append(scan.Warnings, fmt.Sprintf("Check of %s failed: %v", name, err))
		}
	}

	run("dead rows and statistics", func() ([]finding, error) { return checkTables(ctx, conn, locked, thresholds) })
	if thresholds.FreezeMinAge > 0 {
		run("transaction age", func() ([]finding, error) { return checkTransactionAge(ctx, conn, thresholds) })
	}
	if thresholds.IndexBloatPercent > 0 {
		run("index bloat", func() ([]finding, error) { return checkIndexBloat(ctx, conn, locked, thresholds) })
	}
	if len(opts.Estimates) > 0 {
		run("row estimates", func() ([]finding, error) { return checkEstimates(ctx, conn, opts.Estimates) })
	}
	if !opts.Quick && thresholds.VacuumAOInvisiblePercent > 0 && thresholds.AOHiddenMaxTables > 0 {
		run("hidden rows", func() ([]finding, error) { return checkHiddenRows(ctx, conn, locked, thresholds) })
	}
	if thresholds.SkewMaxTables > 0 {
		if !opts.Quick {
			run("data skew", func() ([]finding, error) {
				skew, failed, err := collectDatabaseSkew(ctx, conn, scan.Database, locked, thresholds.SkewMaxTables)
				if err != nil {
					return nil, err
				}
				if failed > 0 {
					scan.Warnings = append(scan.Warnings, fmt.Sprintf("Skew is unknown for %d tables that could not be read.", failed))
				}
				now := time.Now()
				scan.Skew, scan.SkewCheckedAt = skew, &now
				return nil, nil
			})
		}
		if thresholds.SkewMinCoefficient > 0 {
			findings = append(findings, skewFindings(scan.Skew, thresholds)...)
		}
	}

	if incomplete {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		scan.Incomplete = true
		scan.Warnings = append(scan.Warnings, "The time window ended before all checks were done.")
	}
	return findings, nil
}

// SchemaSizes adds up the sizes per schema, largest first.
func (s *DatabaseScan) SchemaSizes() []StorageSchema {
	sizes := make(map[string]*StorageSchema)
	add := func(schema string, tableBytes, indexBytes int64) {
		size := sizes[schema]
		if size == nil {
			size = &StorageSchema{Database: s.Database, Schema: schema}
			sizes[schema] = size
		}
		size.TableBytes += tableBytes
		size.IndexBytes += indexBytes
	}
	for i := range s.Tables {
		add(s.Tables[i].Schema, s.Tables[i].TableBytes, s.Tables[i].IndexBytes)
	}
	for _, rest := range s.Rest {
		add(rest.Schema, rest.TableBytes, rest.IndexBytes)
	}
	result := make([]StorageSchema, 0, len(sizes))
	for _, size := range sizes {
		result = append(result, *size)
	}
	slices.SortFunc(result, func(a, b StorageSchema) int {
		return cmp.Or(cmp.Compare(b.TableBytes+b.IndexBytes, a.TableBytes+a.IndexBytes), cmp.Compare(a.Schema, b.Schema))
	})
	return result
}
