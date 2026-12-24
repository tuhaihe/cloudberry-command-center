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
)

type probeConn struct{ queries []string }

func (c *probeConn) Select(_ context.Context, dest any, query string, args ...any) error {
	c.queries = append(c.queries, query)
	switch rows := dest.(type) {
	case *[]probeRow:
		*rows = []probeRow{{Bucket: 60, Runs: 2, Failed: 2}}
	case *[]ProbeFailure:
		*rows = []ProbeFailure{{Error: "boom"}}
	}
	if len(args) != strings.Count(query, "?") {
		panic("wrong number of arguments")
	}
	return nil
}

func TestProbeReport(t *testing.T) {
	conn := &probeConn{}
	to := time.Unix(3600, 0)
	report, err := queryProbeReport(context.Background(), conn, "cc.probe_results_part", "c1", "probe-1", to.Add(-time.Hour), to, time.Minute)
	require.NoError(t, err)
	require.Len(t, report.Points, 1)
	assert.Nil(t, report.Points[0].AverageMs, "a step without an answer has no time")
	assert.EqualValues(t, 2, report.Points[0].Failed)
	assert.Equal(t, time.Unix(60, 0).UTC(), report.Points[0].Time)
	assert.Equal(t, "boom", report.Failures[0].Error)
	for _, query := range conn.queries {
		assert.NotContains(t, query, "probe-1")
	}
}
