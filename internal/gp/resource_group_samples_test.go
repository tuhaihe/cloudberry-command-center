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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResourceGroupSamples(t *testing.T) {
	hosts := map[int32]string{-1: "cdw", 0: "sdw1", 1: "sdw1", 2: "sdw2"}
	samples, err := resourceGroupSamples([]resourceGroupStatusRow{{
		GroupName: "etl", NumRunning: 3, NumQueueing: 1,
		CPUUsage:    `{"-1":1.00, "0":10.00, "1":20.00, "2":40.00, "9":99.00}`,
		MemoryUsage: `{"-1":100.00, "0":200.00, "1":400.00}`,
	}, {GroupName: "idle", CPUUsage: "{}", MemoryUsage: "{}"}}, hosts)
	require.NoError(t, err)
	require.Len(t, samples, 5)

	assert.Equal(t, "", samples[0].Hostname)
	assert.Equal(t, int64(3), *samples[0].NumRunning)
	assert.Equal(t, int64(1), *samples[0].NumQueueing)
	assert.Nil(t, samples[0].CPUUsage)

	assert.Equal(t, "cdw", samples[1].Hostname)
	assert.Equal(t, "sdw1", samples[2].Hostname)
	assert.Equal(t, 15.0, *samples[2].CPUUsage)
	assert.Equal(t, 300.0, *samples[2].MemoryUsageMB)
	assert.Nil(t, samples[2].NumRunning)
	assert.Equal(t, 40.0, *samples[3].CPUUsage)
	assert.Nil(t, samples[3].MemoryUsageMB, "a host without a value stays unknown")
	assert.Equal(t, "idle", samples[4].GroupName)

	_, err = resourceGroupSamples([]resourceGroupStatusRow{{CPUUsage: "not json", MemoryUsage: "{}"}}, hosts)
	assert.Error(t, err)
}
