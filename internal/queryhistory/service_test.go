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

package queryhistory

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
)

var testService = &Service{clusterID: "east"}

func TestNewService(t *testing.T) {
	cfg, err := config.DefaultConfig()
	require.NoError(t, err)
	assert.Nil(t, NewService(cfg))

	cfg.ClusterID = "east"
	cfg.Writers.Targets = append(cfg.Writers.Targets, config.WriterTarget{
		Type:     "clickhouse",
		Enabled:  true,
		Addrs:    []string{"clickhouse:9000"},
		Database: "cloudberry_command_center",
	})
	service := NewService(cfg)
	require.NotNil(t, service)
	assert.Equal(t, "clickhouse:9000", service.cfg.Addrs[0])
	assert.Equal(t, "east", service.clusterID)
}

func TestBuildWhereIncludesFilters(t *testing.T) {
	min := 1.5
	max := 60.0
	p := SearchParams{
		From:               time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC),
		To:                 time.Date(2026, 12, 17, 6, 0, 0, 0, time.UTC),
		User:               "ccdemo",
		Database:           "ccdemo",
		Status:             "QUERY_STATUS_DONE",
		StatKind:           "SK_PRECISE",
		QueryText:          "pg_sleep",
		MinDurationSeconds: &min,
		MaxDurationSeconds: &max,
	}
	where, args := testService.buildWhere(p)
	assert.Contains(t, where, "start_time")
	assert.Contains(t, where, "positionCaseInsensitive(user_name")
	assert.Contains(t, where, "positionCaseInsensitive(database_name")
	assert.Contains(t, where, "ifNull(query_status, '') = ?")
	assert.Contains(t, where, "ifNull(stat_kind, '') = ?")
	assert.Contains(t, where, "positionCaseInsensitive(ifNull(query_text")
	assert.Len(t, args, 9)

	where, args = testService.buildWhere(SearchParams{})
	assert.Contains(t, where, "user_name NOT IN")
	assert.Empty(t, args)

	where, _ = testService.buildWhere(SearchParams{ShowSystem: true})
	assert.Empty(t, where)
}

func TestBuildWhereBindsResourceFilters(t *testing.T) {
	seconds, cost := 2.5, 1000.0
	peak, spill, read, write := uint64(1), uint64(2), uint64(3), uint64(4)
	group := "etl' OR 1=1 --"
	where, args := testService.buildWhere(SearchParams{
		ResourceGroup:     group,
		MinCPUSeconds:     &seconds,
		MinPeakMemoryKB:   &peak,
		MinSpillBytes:     &spill,
		MinDiskReadBytes:  &read,
		MinDiskWriteBytes: &write,
		MinPlanCost:       &cost,
		ShowSystem:        true,
	})
	assert.Equal(t, "WHERE positionCaseInsensitive(ifNull(rsgname, ''), ?) > 0"+
		" AND ifNull(total_user_seconds, 0) + ifNull(total_kernel_seconds, 0) >= ?"+
		" AND ifNull(total_vmpeakkb, 0) >= ?"+
		" AND ifNull(total_spill_totalbytes, 0) >= ?"+
		" AND ifNull(total_readbytes, 0) >= ?"+
		" AND ifNull(total_writebytes, 0) >= ?"+
		" AND "+planCostExpression+" >= ?", where)
	assert.Equal(t, []any{group, seconds, peak, spill, read, write, cost}, args)
	assert.NotContains(t, planCostExpression, "?", "the driver would take it for a parameter")

	// A zero is a real bound for the caller, not "no filter".
	zero := uint64(0)
	_, args = testService.buildWhere(SearchParams{MinSpillBytes: &zero})
	assert.Len(t, args, 1)
}

// The expression runs in ClickHouse, which uses the same RE2 syntax as Go.
func TestPlanCostPatternReadsTheRootNode(t *testing.T) {
	pattern := regexp.MustCompile(`'(cost=[^']+)'`).FindStringSubmatch(planCostExpression)
	require.Len(t, pattern, 2)
	match := regexp.MustCompile(pattern[1]).FindStringSubmatch(
		"Gather Motion 3:1  (slice1; segments: 3)  (cost=0.00..431.25 rows=1 width=8)\n" +
			"  ->  Seq Scan on t  (cost=0.00..99999.00 rows=1 width=8)\n")
	require.Len(t, match, 2)
	assert.Equal(t, "431.25", match[1])
}

func TestNormalizeSearchParams(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	p := normalizeSearchParams(SearchParams{PageSize: 1000}, now)
	assert.Equal(t, 1, p.Page)
	assert.Equal(t, maxPageSize, p.PageSize)
	assert.Equal(t, now.Add(-defaultSearchWindow), p.From)
	assert.True(t, p.To.IsZero())

	to := now.Add(-time.Hour)
	p = normalizeSearchParams(SearchParams{To: to}, now)
	assert.True(t, p.From.IsZero(), "an explicit bound turns off the default window")
	assert.Equal(t, to, p.To)
	assert.Equal(t, defaultPageSize, p.PageSize)
}

func TestOwnerIsExactInThisClusterAndReplacesTheUserFilter(t *testing.T) {
	where, args := testService.buildWhere(SearchParams{Owner: "Bob", User: "ali", ShowSystem: true})
	assert.Equal(t, "WHERE cluster_id = ? AND user_name = ?", where)
	assert.Equal(t, []any{"east", "Bob"}, args)

	params := DetailParams{SessID: 1, StatKind: "x"}
	where, args = testService.buildDetailWhere(params)
	assert.NotContains(t, where, "user_name")
	assert.NotContains(t, where, "cluster_id", "others see every cluster in the archive")
	assert.Len(t, args, 7)
	params.Owner = "Bob"
	where, args = testService.buildDetailWhere(params)
	assert.Contains(t, where, " AND cluster_id = ? AND user_name = ?")
	assert.Equal(t, []any{"east", "Bob"}, args[7:])
	assert.Equal(t, len(args), strings.Count(where, "?"))
}
