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
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDatabaseGrowth(t *testing.T) {
	start := time.Date(2026, 5, 1, 1, 0, 0, 0, time.UTC)
	growth := databaseGrowth([]SizePoint{
		{Database: "a", Time: start, TableBytes: 100},
		{Database: "a", Time: start.AddDate(0, 0, 4), TableBytes: 400, IndexBytes: 100},
		{Database: "b", Time: start, TableBytes: 7},
		{Database: "b", Time: start.Add(time.Hour), TableBytes: 9},
	})
	require.Len(t, growth, 2)
	assert.Equal(t, 100.0, *growth[0].BytesPerDay)
	assert.Nil(t, growth[1].BytesPerDay, "an hour says nothing about a day")
	assert.Equal(t, uint64(9), growth[1].LastBytes)
}

type plansConn struct{ rows []planRow }

func (c plansConn) Select(_ context.Context, dest any, _ string, _ ...any) error {
	*dest.(*[]planRow) = c.rows
	return nil
}

func TestQueryPlanEstimates(t *testing.T) {
	plan := "->  Seq Scan on public.t  (cost=0.00..431.00 rows=%d width=8) (actual time=0.1..8.0 rows=%d loops=1)"
	estimates, err := queryPlanEstimates(context.Background(), plansConn{[]planRow{
		{Database: "shop", Text: fmt.Sprintf(plan, 1, 50000)},
		{Database: "other", Text: fmt.Sprintf(plan, 50000, 50000)},
	}}, "db", "_part", "c", time.Now())
	require.NoError(t, err)
	require.Len(t, estimates["shop"], 1)
	assert.Equal(t, "public.t", estimates["shop"][0].Table)
	assert.Empty(t, estimates["other"])
}

func TestSchemaOutdated(t *testing.T) {
	assert.True(t, SchemaOutdated(fmt.Errorf("read: %w", &clickhouse.Exception{Code: 60})))
	assert.False(t, SchemaOutdated(&clickhouse.Exception{Code: 241}))
	assert.False(t, SchemaOutdated(errors.New("timeout")))
	assert.False(t, SchemaOutdated(nil))
}
