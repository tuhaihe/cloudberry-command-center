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
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// BackupCluster is what planning a backup or a restore needs to know about the
// cluster.
type BackupCluster struct {
	// DataDirectory is the one of the coordinator.
	DataDirectory string
	// BinDirectory has the programs of the database, and gpbackup next to them.
	BinDirectory string
	Databases    []string
	// SegmentDirs has the data directory of each acting primary by content id.
	SegmentDirs map[int]string
	// SegmentHosts has the host of each acting primary, and Switched the content
	// ids of those that run on the host of their mirror.
	SegmentHosts map[int]string
	Switched     []int
}

func GetBackupCluster(ctx context.Context) (*BackupCluster, error) {
	conn, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	cluster := &BackupCluster{SegmentDirs: map[int]string{}, SegmentHosts: map[int]string{}}
	if cluster.DataDirectory, err = coordinatorDataDirectory(ctx); err != nil {
		return nil, err
	}
	if err = conn.ExecQuery(ctx, "SELECT datname FROM pg_database ORDER BY datname", &cluster.Databases); err != nil {
		return nil, fmt.Errorf("query database list: %w", err)
	}
	var bin []string
	if err = conn.ExecQuery(ctx, "SELECT setting FROM pg_config WHERE name = 'BINDIR'", &bin); err != nil {
		return nil, fmt.Errorf("query program directory: %w", err)
	}
	if len(bin) == 1 {
		cluster.BinDirectory = bin[0]
	}
	// Not from the cache: a preview must see an expansion or a failover.
	segments, err := GetSegmentConfig(ctx, time.Duration(0))
	if err != nil {
		return nil, fmt.Errorf("query segment configuration: %w", err)
	}
	for _, segment := range segments {
		if segment.Content >= 0 && segment.Role == "p" {
			cluster.SegmentDirs[segment.Content] = segment.Datadir
			cluster.SegmentHosts[segment.Content] = segment.Hostname
			if segment.PreferredRole != segment.Role {
				cluster.Switched = append(cluster.Switched, segment.Content)
			}
		}
	}
	return cluster, nil
}

// BackupRelation is a table, view or sequence. Its names are not quoted.
type BackupRelation struct {
	Schema string `db:"schema_name" json:"schema"`
	Name   string `db:"rel_name" json:"name"`
}

const backupRelationsQuery = `
SELECT n.nspname AS schema_name, c.relname AS rel_name
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f') AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'`

// BackupDatabase lists what a database has now.
type BackupDatabase struct {
	Schemas   []string
	Relations []BackupRelation
	SizeBytes int64
}

func GetBackupDatabase(ctx context.Context, database string) (*BackupDatabase, error) {
	base, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	conn, err := openDatabase(ctx, base, database)
	if err != nil {
		return nil, err
	}
	defer conn.closeTemporary()
	result := &BackupDatabase{}
	if err = queryOnDB(ctx, conn, "SELECT nspname FROM pg_namespace", &result.Schemas); err != nil {
		return nil, fmt.Errorf("query schemas: %w", err)
	}
	if err = queryOnDB(ctx, conn, backupRelationsQuery, &result.Relations); err != nil {
		return nil, fmt.Errorf("query relations: %w", err)
	}
	var size []int64
	if err = queryOnDB(ctx, conn, "SELECT pg_database_size(current_database())", &size); err != nil {
		return nil, fmt.Errorf("query database size: %w", err)
	}
	if len(size) > 0 {
		result.SizeBytes = size[0]
	}
	return result, nil
}

// QuoteIdentifiers returns each name as quote_ident writes it.
func QuoteIdentifiers(ctx context.Context, names []string) (map[string]string, error) {
	conn, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	quoted := make(map[string]string, len(names))
	for _, name := range names {
		var result []string
		if err = conn.ExecQuery(ctx, "SELECT quote_ident("+quoteSQLLiteral(name)+")", &result); err != nil {
			return nil, fmt.Errorf("quote a name: %w", err)
		}
		if len(result) == 1 {
			quoted[name] = result[0]
		}
	}
	return quoted, nil
}

func quoteSQLLiteral(value string) string {
	value = strings.ReplaceAll(value, "'", "''")
	if strings.Contains(value, `\`) {
		return ` E'` + strings.ReplaceAll(value, `\`, `\\`) + "'"
	}
	return "'" + value + "'"
}

// SegmentFiles is a directory on the host of a segment and the files to count
// in it.
type SegmentFiles struct {
	Content int
	Dir     string
	// Pattern is a regular expression for the file names.
	Pattern string
}

// CountSegmentFiles counts matching files on each segment. A missing directory
// counts as 0. It needs a superuser or pg_read_server_files.
func CountSegmentFiles(ctx context.Context, files []SegmentFiles) (map[int]int, error) {
	conn, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Content int `db:"content"`
		Files   int `db:"files"`
	}
	if err = conn.ExecQuery(ctx, segmentFilesQuery(files), &rows); err != nil {
		return nil, fmt.Errorf("count files on the segments: %w", err)
	}
	counts := make(map[int]int, len(rows))
	for _, row := range rows {
		counts[row.Content] = row.Files
	}
	return counts, nil
}

// segmentFilesQuery runs on every segment. The reference to gp_segment_id keeps
// the planner from running the function on the coordinator.
func segmentFilesQuery(files []SegmentFiles) string {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b SegmentFiles) int { return a.Content - b.Content })
	var dir, pattern strings.Builder
	for _, item := range files {
		fmt.Fprintf(&dir, " WHEN %d THEN %s", item.Content, quoteSQLLiteral(item.Dir))
		fmt.Fprintf(&pattern, " WHEN %d THEN %s", item.Content, quoteSQLLiteral(item.Pattern))
	}
	return fmt.Sprintf(`SELECT gp_segment_id AS content,
       (SELECT count(*) FROM pg_ls_dir(CASE gp_segment_id%s END, true, false) AS f
        WHERE f ~ (CASE gp_segment_id%s END)) AS files
FROM gp_dist_random('gp_id')`, dir.String(), pattern.String())
}
