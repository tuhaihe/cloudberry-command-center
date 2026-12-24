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
	"time"
)

type StorageDatabase struct {
	Name      string `json:"name" db:"database_name"`
	SizeBytes int64  `json:"sizeBytes" db:"size_bytes"`
}

type StorageSchema struct {
	Database   string `json:"database"`
	Schema     string `json:"schema" db:"schema_name"`
	TableBytes int64  `json:"tableBytes" db:"table_bytes"`
	IndexBytes int64  `json:"indexBytes" db:"index_bytes"`
}

type StorageSkewSegment struct {
	SegmentID int   `json:"segmentId" db:"segment_id"`
	RowCount  int64 `json:"rowCount" db:"row_count"`
	SizeBytes int64 `json:"sizeBytes" db:"size_bytes"`
}

type StorageSkew struct {
	Database string `json:"database"`
	Schema   string `json:"schema" db:"schema_name"`
	Table    string `json:"table" db:"table_name"`
	OID      uint32 `json:"oid" db:"oid"`
	// Root is the partitioned table of a partition, otherwise the table itself.
	RootSchema  string               `json:"rootSchema"`
	RootTable   string               `json:"rootTable"`
	RootOID     uint32               `json:"rootOid"`
	Coefficient float64              `json:"coefficient" db:"coefficient"`
	Segments    []StorageSkewSegment `json:"segments"`
}

type StorageWorkfileSegment struct {
	SegmentID int    `json:"segmentId" db:"segment_id"`
	Hostname  string `json:"hostname" db:"hostname"`
	SizeBytes int64  `json:"sizeBytes" db:"size_bytes"`
	NumFiles  int64  `json:"numFiles" db:"num_files"`
}

type StorageWorkfileQuery struct {
	Database  string `json:"database" db:"database_name"`
	PID       int    `json:"pid" db:"pid"`
	SessID    int    `json:"ssid" db:"ssid"`
	Ccnt      int    `json:"ccnt" db:"ccnt"`
	UserName  string `json:"user" db:"user_name"`
	QueryText string `json:"queryText" db:"query_text"`
	SegmentID int    `json:"segmentId" db:"segment_id"`
	SizeBytes int64  `json:"sizeBytes" db:"size_bytes"`
	NumFiles  int64  `json:"numFiles" db:"num_files"`
}

type StorageOverview struct {
	Databases        []StorageDatabase        `json:"databases"`
	WorkfileSegments []StorageWorkfileSegment `json:"workfileSegments"`
	WorkfileQueries  []StorageWorkfileQuery   `json:"workfileQueries"`
	CollectedAt      time.Time                `json:"collectedAt"`

	// FromCache and Stale describe the cached snapshot. A stale snapshot is
	// being refreshed in the background.
	FromCache bool `json:"fromCache"`
	Stale     bool `json:"stale"`
}

const (
	storageCacheTTL    = 2 * time.Minute
	storageLoadTimeout = 5 * time.Minute
)

var storageCache = NewSnapshotCache(storageCacheTTL, storageLoadTimeout, collectStorageOverview)

type storageSegmentSizeRow struct {
	OID       uint32 `db:"oid"`
	SegmentID int    `db:"segment_id"`
	SizeBytes int64  `db:"size_bytes"`
}

const storageDatabaseSizesQ = `
SELECT sodddatname AS database_name, sodddatsize::bigint AS size_bytes
FROM gp_toolkit.gp_size_of_database
ORDER BY sodddatsize DESC`

const storageWorkfileSegmentsQ = `
SELECT w.segid AS segment_id,
       COALESCE(g.hostname, '') AS hostname,
       COALESCE(w.size, 0)::bigint AS size_bytes,
       COALESCE(w.numfiles, 0)::bigint AS num_files
FROM gp_toolkit.gp_workfile_usage_per_segment w
LEFT JOIN gp_segment_configuration g ON g.content = w.segid AND g.role = 'p'
ORDER BY w.size DESC, w.segid`

const storageWorkfileQueriesQ = `
SELECT datname AS database_name,
       pid,
       sess_id AS ssid,
       command_cnt AS ccnt,
       usename AS user_name,
       query AS query_text,
       segid AS segment_id,
       COALESCE(size, 0)::bigint AS size_bytes,
       COALESCE(numfiles, 0)::bigint AS num_files
FROM gp_toolkit.gp_workfile_usage_per_query
ORDER BY size DESC, segid, sess_id, command_cnt
LIMIT 100`

// GetStorageOverview returns the sizes of the databases and the use of spill
// files. The snapshot is cached for a short time and shared by concurrent
// requests. Sizes of tables come from the maintenance scan instead, because
// reading them is too slow for a page view on a large system.
func GetStorageOverview(ctx context.Context, refresh bool) (*StorageOverview, error) {
	cached, err := storageCache.Get(ctx, refresh)
	if err != nil {
		return nil, err
	}
	// Copy the cached struct so per-request fields never change the shared
	// snapshot.
	result := *cached.Value
	result.FromCache = cached.FromCache
	result.Stale = cached.Stale
	return &result, nil
}

func collectStorageOverview(ctx context.Context) (*StorageOverview, error) {
	currentDB, err := currentGPConnection()
	if err != nil {
		return nil, err
	}

	result := &StorageOverview{
		Databases:        make([]StorageDatabase, 0),
		WorkfileSegments: make([]StorageWorkfileSegment, 0),
		WorkfileQueries:  make([]StorageWorkfileQuery, 0),
		CollectedAt:      time.Now(),
	}
	if err = currentDB.ExecQuery(ctx, storageDatabaseSizesQ, &result.Databases); err != nil {
		return nil, fmt.Errorf("query database sizes: %w", err)
	}
	for i := range result.Databases {
		if result.Databases[i].SizeBytes < 0 {
			result.Databases[i].SizeBytes = 0
		}
	}
	if err := currentDB.ExecQuery(ctx, storageWorkfileSegmentsQ, &result.WorkfileSegments); err != nil {
		return nil, fmt.Errorf("query workfile usage per segment: %w", err)
	}
	if err := currentDB.ExecQuery(ctx, storageWorkfileQueriesQ, &result.WorkfileQueries); err != nil {
		return nil, fmt.Errorf("query workfile usage per query: %w", err)
	}
	return result, nil
}
