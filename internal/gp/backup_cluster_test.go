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
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackupHistoryDetails(t *testing.T) {
	path := makeBackupHistoryFixture(t)
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	for _, statement := range []string{
		`UPDATE backups SET database_name = '"Sales ""DB"', date_deleted = 'Local Delete Failed' WHERE timestamp = '20260101010000'`,
		`UPDATE backups SET date_deleted = '20260104010000' WHERE timestamp = '20260102010000'`,
		`UPDATE backups SET date_deleted = '', leaf_partition_data = 1 WHERE timestamp = '20260103010000'`,
		`CREATE TABLE include_schemas (timestamp TEXT, name TEXT)`,
		`INSERT INTO include_schemas VALUES ('20260103010000', 'b'), ('20260103010000', 'a')`,
		`CREATE TABLE restore_plans (timestamp TEXT, restore_plan_timestamp TEXT)`,
		`INSERT INTO restore_plans VALUES ('20260103010000', '20260103010000'), ('20260103010000', '20260101010000'),
			('20260101010000', '20260101010000')`,
	} {
		_, err = db.Exec(statement)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())

	records, err := loadBackupHistory(t.Context(), path)
	require.NoError(t, err)
	incremental, deleted, half := records[0], records[1], records[2]
	assert.Equal(t, []string{"a", "b"}, incremental.IncludeSchemas)
	assert.Equal(t, []string{"20260101010000"}, incremental.Needs, "without itself")
	assert.True(t, incremental.LeafPartitionData)
	assert.True(t, incremental.Filtered())
	assert.True(t, deleted.Deleted)
	assert.Equal(t, `Sales "DB`, half.Database)
	assert.False(t, half.Deleted, "a failed deletion leaves files behind")
	assert.False(t, half.Usable())
	assert.Empty(t, half.Needs)
}

func TestSegmentFilesQuery(t *testing.T) {
	query := segmentFilesQuery([]SegmentFiles{{Content: 1, Dir: "/b'x/1", Pattern: "^p1"}, {Content: 0, Dir: "/b/0", Pattern: `^p\0`}})
	assert.Contains(t, query, `CASE gp_segment_id WHEN 0 THEN '/b/0' WHEN 1 THEN '/b''x/1' END`)
	assert.Contains(t, query, `WHEN 0 THEN  E'^p\\0' WHEN 1 THEN '^p1' END`)
}
