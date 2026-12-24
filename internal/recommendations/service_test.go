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

package recommendations

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestServiceCachesSnapshots(t *testing.T) {
	cfg := config.DefaultRecommendationsConfig()
	var loads atomic.Int32
	service := newService(cfg, zap.NewNop().Sugar(), func(_ context.Context, got config.RecommendationsConfig) (*gp.RecommendationSnapshot, error) {
		assert.Equal(t, cfg, got)
		loads.Add(1)
		return &gp.RecommendationSnapshot{GeneratedAt: time.Now()}, nil
	})

	first, err := service.Get(context.Background(), false)
	require.NoError(t, err)
	require.NotNil(t, first.Snapshot)
	assert.False(t, first.FromCache)

	second, err := service.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Same(t, first.Snapshot, second.Snapshot)
	assert.True(t, second.FromCache)

	third, err := service.Get(context.Background(), true)
	require.NoError(t, err)
	assert.False(t, third.FromCache)
	assert.Equal(t, int32(2), loads.Load())
	assert.Equal(t, 50, service.Config().SkewMaxTables)
}
