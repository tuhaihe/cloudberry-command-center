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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

type logErrorConn struct {
	queries []string
	args    [][]any
}

func (c *logErrorConn) Select(_ context.Context, dest any, query string, args ...any) error {
	c.queries, c.args = append(c.queries, query), append(c.args, args)
	if len(args) != strings.Count(query, "?") {
		panic("wrong number of arguments")
	}
	switch rows := dest.(type) {
	case *[]logErrorCountRow:
		*rows = []logErrorCountRow{{Severity: "ERROR", Groups: 30, Records: 90}, {Severity: "FATAL", Groups: 1, Records: 2}}
	case *[]logErrorRow:
		*rows = []logErrorRow{{
			Hostname: "sdw1", Epoch: "a", GroupID: 7, Records: 3, Times: []time.Time{time.Unix(60, 0)}, Messages: []string{"m"}, Hints: []string{""},
			Users: []string{"bob"}, Databases: []string{""}, RemoteHosts: []string{""}, PIDs: []int64{1}, SliceIDs: []int32{0},
			Details: []string{""}, Contexts: []string{""}, Statements: []string{""},
		}}
	}
	return nil
}

func TestQueryLogErrors(t *testing.T) {
	c := &logErrorConn{}
	segment, session := int32(-1), int32(16)
	from := time.Unix(1700000000, 0)
	result, err := queryLogErrors(context.Background(), c, "cc.log_errors_part", "c1", logerrors.Filter{
		Host: "sdw1", SQLState: "22", Scope: logerrors.ScopeQuery, Segment: &segment, SSID: &session, CCNT: &session,
		From: from, To: from.Add(time.Hour), Owner: "bob",
	}, logerrors.Page{Number: 9, Size: 20, Severity: "ERROR"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"ERROR": 90, "FATAL": 2}, result.Counts, "all severities")
	assert.Equal(t, 30, result.Total, "of the severity")
	require.Len(t, result.Groups, 1)
	assert.Equal(t, "a", result.Groups[0].Epoch)
	assert.Equal(t, "m", result.Groups[0].Samples[0].Message)

	want := []any{"c1", "sdw1", "22", segment, session, session, from, from.Add(time.Hour), "bob"}
	require.Len(t, c.queries, 2)
	assert.Equal(t, want, c.args[0])
	assert.Equal(t, append(want, "ERROR"), c.args[1])
	assert.Contains(t, c.queries[1], "LIMIT 20 OFFSET 20", "the last page")
	for _, query := range c.queries {
		assert.Contains(t, query, "FROM cc.log_errors_part FINAL WHERE")
		assert.Contains(t, query, "arrayAll(name -> name = ?, samples.user)")
		assert.NotContains(t, query, "bob")
		assert.NotContains(t, query, "sdw1")
	}
}

func TestQueryLogErrorsWithoutMatch(t *testing.T) {
	c := &logErrorConn{}
	result, err := queryLogErrors(context.Background(), c, "t", "c1", logerrors.Filter{}, logerrors.Page{Number: 1, Size: 20, Severity: "PANIC"})
	require.NoError(t, err)
	assert.Zero(t, result.Total)
	assert.Len(t, c.queries, 1, "no page to read")
}
