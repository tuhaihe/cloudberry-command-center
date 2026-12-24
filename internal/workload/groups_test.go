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

package workload

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testGroup(name string, cpu int64, roles ...GroupRole) *ResourceGroup {
	return &ResourceGroup{
		Name: name, Concurrency: 20, CPUMaxPercent: cpu, CPUWeight: 100, CPUSet: "-1", MemoryQuotaMB: -1,
		IOLimit: "-1", IOLimits: []IOLimit{}, Fingerprint: "fp-" + name, Roles: roles,
	}
}

func TestFingerprintCoversEverySetting(t *testing.T) {
	seen := map[string]bool{testGroup("etl", 40).fingerprint(nil): true}
	for _, change := range []func(g *ResourceGroup){
		func(g *ResourceGroup) { g.OID++ },
		func(g *ResourceGroup) { g.Name = "x" },
		func(g *ResourceGroup) { g.Concurrency++ },
		func(g *ResourceGroup) { g.CPUMaxPercent++ },
		func(g *ResourceGroup) { g.CPUWeight++ },
		func(g *ResourceGroup) { g.CPUSet = "1" },
		func(g *ResourceGroup) { g.MemoryQuotaMB++ },
		func(g *ResourceGroup) { g.MinCost++ },
		func(g *ResourceGroup) { g.IOLimit = "x" },
	} {
		group := testGroup("etl", 40)
		change(group)
		seen[group.fingerprint(nil)] = true
	}
	seen[testGroup("etl", 40).fingerprint([]Tablespace{{OID: 1, Name: "a"}})] = true
	seen[testGroup("etl", 40).fingerprint([]Tablespace{{OID: 2, Name: "a"}})] = true
	assert.Len(t, seen, 12)
}

func TestParseIOLimit(t *testing.T) {
	number := func(v int64) *int64 { return &v }
	tablespaces := []Tablespace{{1663, "pg_default"}, {17000, "odd-name"}}
	limits, err := parseIOLimit("1663:rbps=max,wbps=50,riops=max,wiops=max;17000:rbps=max,wbps=max,riops=100,wiops=max", tablespaces)
	require.NoError(t, err)
	assert.Equal(t, []IOLimit{{Tablespace: "pg_default", WriteMBps: number(50)}, {Tablespace: "odd-name", ReadIOPS: number(100)}}, limits)
}
