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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCleanAssignmentRules(t *testing.T) {
	cleaned, err := cleanAssignmentRules([]AssignmentRule{{Name: " etl ", Group: "batch", Tags: " app=etl; run=nightly; "}})
	require.NoError(t, err)
	assert.Equal(t, []AssignmentRule{{Name: "etl", Group: "batch", Tags: "app=etl; run=nightly;"}}, cleaned)

	for problem, rules := range map[string][]AssignmentRule{
		"rule 1 has no name":             {{Group: "batch"}},
		"has no resource group":          {{Name: "a"}},
		"two rules with the name":        {{Name: "a", Group: "x"}, {Name: "a", Group: "y"}},
		"is not name=value":              {{Name: "a", Group: "x", Tags: "etl"}},
		"has a control character":        {{Name: "a", Group: "x", Role: "r\tq"}},
		"is longer than 63 bytes":        {{Name: strings.Repeat("a", 64), Group: "x"}},
		"at most 200 rules are possible": make([]AssignmentRule, 201),
	} {
		_, err := cleanAssignmentRules(rules)
		require.ErrorIs(t, err, ErrAssignmentInvalid, problem)
		assert.Contains(t, err.Error(), problem)
	}
}

func TestDescribeAssignmentChange(t *testing.T) {
	a := AssignmentRule{Name: "a", Group: "x", Enabled: true}
	b := AssignmentRule{Name: "b", Group: "y", Enabled: true}
	moved := a
	moved.Group = "z"

	assert.Equal(t, "no change", describeAssignmentChange([]AssignmentRule{a}, []AssignmentRule{a}, true, true))
	assert.Equal(t, `order ["a" "b"] -> ["b" "a"]`, describeAssignmentChange([]AssignmentRule{a, b}, []AssignmentRule{b, a}, true, true))

	text := describeAssignmentChange([]AssignmentRule{a, b}, []AssignmentRule{moved}, true, false)
	assert.Contains(t, text, "all rules enabled: true -> false")
	assert.Contains(t, text, `changed {"name":"a","group":"x"`)
	assert.Contains(t, text, `-> {"name":"a","group":"z"`)
	assert.Contains(t, text, `removed {"name":"b"`)
}
