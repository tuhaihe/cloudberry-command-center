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

package resize

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testCluster has a coordinator, a standby and n segment hosts with 2 primaries.
func testCluster(n int, mirrors bool) []Segment {
	seg := func(dbid, content int, role, host string, port int, dir string) Segment {
		return Segment{DBID: dbid, Content: content, Role: role, PreferredRole: role, Mode: "s", Status: "u", Port: port, Hostname: host, Address: host + "-nic", DataDir: dir}
	}
	segments := []Segment{seg(1, -1, "p", "cdw", 5432, "/data/coordinator/gpseg-1"), seg(2, -1, "m", "scdw", 5432, "/data/coordinator/gpseg-1")}
	for c := range 2 * n {
		segments = append(segments, seg(len(segments)+1, c, "p", fmt.Sprintf("sdw%d", c/2+1), 6000+c%2, fmt.Sprintf("/data%d/primary/gpseg%d", c%2+1, c)))
		if mirrors {
			segments = append(segments, seg(len(segments)+1, c, "m", fmt.Sprintf("sdw%d", (c/2+1)%n+1), 7000+c%2, fmt.Sprintf("/data%d/mirror/gpseg%d", c%2+1, c)))
		}
	}
	return segments
}

func TestLayoutNewHosts(t *testing.T) {
	added, err := layout(testCluster(2, true), ExpandRequest{NewHosts: []string{"SDW3 ", "sdw4"}, PerNewHost: 2, Mirroring: "group"}, nil)
	require.NoError(t, err)
	assert.Equal(t, strings.Join([]string{
		"sdw3|sdw3|6000|/data1/primary/gpseg4|11|4|p",
		"sdw4|sdw4|7000|/data1/mirror/gpseg4|12|4|m",
		"sdw3|sdw3|6001|/data2/primary/gpseg5|13|5|p",
		"sdw4|sdw4|7001|/data2/mirror/gpseg5|14|5|m",
		"sdw4|sdw4|6000|/data1/primary/gpseg6|15|6|p",
		"sdw3|sdw3|7000|/data1/mirror/gpseg6|16|6|m",
		"sdw4|sdw4|6001|/data2/primary/gpseg7|17|7|p",
		"sdw3|sdw3|7001|/data2/mirror/gpseg7|18|7|m", "",
	}, "\n"), inputFile(added))
}

func TestLayoutOneNewHostDoesNotMirrorItself(t *testing.T) {
	added, err := layout(testCluster(2, true), ExpandRequest{NewHosts: []string{"sdw3"}, PerNewHost: 2, Mirroring: "spread"}, nil)
	require.NoError(t, err)
	assert.Equal(t, strings.Join([]string{
		"sdw3|sdw3|6000|/data1/primary/gpseg4|11|4|p",
		"sdw1|sdw1-nic|7002|/data1/mirror/gpseg4|12|4|m",
		"sdw3|sdw3|6001|/data2/primary/gpseg5|13|5|p",
		"sdw2|sdw2-nic|7002|/data2/mirror/gpseg5|14|5|m", "",
	}, "\n"), inputFile(added))
}

func TestLayoutPresentHostsSkipsUsedPorts(t *testing.T) {
	added, err := layout(testCluster(2, false), ExpandRequest{PerHost: 1}, map[string][]int{"sdw1": {6002}})
	require.NoError(t, err)
	assert.Equal(t, "sdw1|sdw1-nic|6003|/data1/primary/gpseg4|7|4|p\nsdw2|sdw2-nic|6002|/data1/primary/gpseg5|8|5|p\n", inputFile(added))
}

func TestLayoutSpread(t *testing.T) {
	added, err := layout(testCluster(4, true), ExpandRequest{PerHost: 3, Mirroring: "spread"}, nil)
	require.NoError(t, err)
	host := map[int]string{}
	mirrors := map[string]map[string]bool{}
	for _, s := range added {
		if s.Role == "p" {
			host[s.Content] = s.Hostname
			continue
		}
		primary := host[s.Content]
		assert.NotEqual(t, primary, s.Hostname)
		if mirrors[primary] == nil {
			mirrors[primary] = map[string]bool{}
		}
		mirrors[primary][s.Hostname] = true
	}
	for primary, on := range mirrors {
		assert.Len(t, on, 3, primary)
	}
}

func TestLayoutRefuses(t *testing.T) {
	for want, r := range map[string]ExpandRequest{
		"is not a host name":           {NewHosts: []string{"-oProxyCommand=x"}, PerNewHost: 1},
		"adds 516 segments":            {NewHosts: []string{"a", "b"}, PerNewHost: 256, PerHost: 2},
		"twice":                        {NewHosts: []string{"a", "A"}, PerNewHost: 1},
		"has segments":                 {NewHosts: []string{"sdw1"}, PerNewHost: 1},
		"at least one segment":         {NewHosts: []string{"sdw3"}},
		"add hosts, or":                {},
		"absolute path":                {PerHost: 1, PrimaryDirs: []string{"/data/../etc"}},
		"needs more than 2 hosts":      {PerHost: 2, Mirroring: "spread"},
		"use other directories":        {PerHost: 1, PrimaryDirs: []string{"/d"}, MirrorDirs: []string{"/d"}, NewHosts: []string{"x"}, PerNewHost: 1},
		"is group or spread":           {PerHost: 1, Mirroring: "both"},
		"cannot be negative":           {PerHost: -1},
		"at most 512 segments":         {PerHost: 100000},
		"dots, dashes and underscores": {PerHost: 1, MirrorDirs: []string{"/a|b"}},
	} {
		current := testCluster(2, true)
		if strings.Contains(want, "other directories") {
			// The mirror of the first new segment lands on the same host.
			current = testCluster(1, true)
		}
		_, err := layout(current, r, nil)
		var invalid InvalidError
		require.ErrorAs(t, err, &invalid, want)
		assert.Contains(t, err.Error(), want)
	}
}

func TestLastSegments(t *testing.T) {
	assert.Equal(t, strings.Join([]string{
		"sdw2|sdw2-nic|6000|/data1/primary/gpseg2|7|2|p",
		"sdw1|sdw1-nic|7000|/data1/mirror/gpseg2|8|2|m",
		"sdw2|sdw2-nic|6001|/data2/primary/gpseg3|9|3|p",
		"sdw1|sdw1-nic|7001|/data2/mirror/gpseg3|10|3|m", "",
	}, "\n"), inputFile(lastSegments(testCluster(2, true), 2)))
}
