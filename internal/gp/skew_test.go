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
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSkewCoefficient(t *testing.T) {
	segments := func(rows ...int64) []StorageSkewSegment {
		result := make([]StorageSkewSegment, len(rows))
		for i, count := range rows {
			result[i] = StorageSkewSegment{SegmentID: i, RowCount: count}
		}
		return result
	}
	assert.Equal(t, 0.0, skewCoefficient(nil))
	assert.Equal(t, 0.0, skewCoefficient(segments(100)))
	assert.Equal(t, 0.0, skewCoefficient(segments(0, 0, 0)))
	assert.Equal(t, 0.0, skewCoefficient(segments(10, 10, 10, 10)))
	// mean 50, sample stddev sqrt(((0-50)^2 + (100-50)^2) / 1) = 70.71
	assert.InDelta(t, 141.42, skewCoefficient(segments(0, 100)), 0.01)
	assert.False(t, math.IsNaN(skewCoefficient(segments(-1, 1))))
}

func TestSkewSegmentSizesAndOrder(t *testing.T) {
	tables := []StorageSkew{
		{OID: 1, Coefficient: 5, Segments: []StorageSkewSegment{{SegmentID: 0}}},
		{OID: 2, Coefficient: 90, Segments: []StorageSkewSegment{{SegmentID: 0}, {SegmentID: 1}}},
	}
	mergeSkewSegmentSizes(tables, []storageSegmentSizeRow{{OID: 2, SegmentID: 1, SizeBytes: 4096}})
	sortSkew(tables)
	assert.Equal(t, uint32(2), tables[0].OID)
	assert.Equal(t, int64(0), tables[0].Segments[0].SizeBytes)
	assert.Equal(t, int64(4096), tables[0].Segments[1].SizeBytes)
}
