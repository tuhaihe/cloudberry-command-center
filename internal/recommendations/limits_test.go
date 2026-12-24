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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
)

func limitsService(t *testing.T, cfg config.RecommendationsConfig) *Service {
	t.Helper()
	return newService(cfg, zap.NewNop().Sugar(), func(_ context.Context, got config.RecommendationsConfig) (*gp.RecommendationSnapshot, error) {
		return &gp.RecommendationSnapshot{Thresholds: got}, nil
	})
}

func TestSetLimits(t *testing.T) {
	cfg := config.DefaultRecommendationsConfig()
	cfg.SettingsFile = filepath.Join(t.TempDir(), "recommendations.json")
	service := limitsService(t, cfg)
	_, err := service.Get(t.Context(), false)
	require.NoError(t, err)

	limits := limitsOf(cfg)
	limits.VacuumBloatPercent = 55
	before, after, err := service.SetLimits(&limits, 0, "alice")
	require.NoError(t, err)
	assert.EqualValues(t, 30, before.VacuumBloatPercent)
	assert.EqualValues(t, 55, after.VacuumBloatPercent)
	result, err := service.Get(t.Context(), false)
	require.NoError(t, err)
	assert.False(t, result.FromCache, "results of the old limits must not be served")
	assert.EqualValues(t, 55, result.Snapshot.Thresholds.VacuumBloatPercent)
	assert.Equal(t, cfg.SkewMaxTables, result.Snapshot.Thresholds.SkewMaxTables)

	_, _, err = service.SetLimits(&limits, 0, "bob")
	assert.ErrorIs(t, err, ErrConflict)
	limits.VacuumBloatPercent = -1
	_, _, err = service.SetLimits(&limits, 1, "bob")
	assert.ErrorIs(t, err, ErrInvalid)

	service = limitsService(t, cfg)
	assert.EqualValues(t, 55, service.Config().VacuumBloatPercent)
	assert.Equal(t, "alice", service.LimitsState().UpdatedBy)
	_, _, err = service.SetLimits(nil, 1, "alice")
	require.NoError(t, err)
	assert.EqualValues(t, 30, service.Config().VacuumBloatPercent)
	assert.False(t, service.LimitsState().Changed)
}

func TestLimitsReadOnly(t *testing.T) {
	cfg := config.DefaultRecommendationsConfig()
	limits := limitsOf(cfg)
	_, _, err := limitsService(t, cfg).SetLimits(&limits, 0, "")
	assert.ErrorIs(t, err, ErrReadOnly)

	cfg.SettingsFile = filepath.Join(t.TempDir(), "recommendations.json")
	require.NoError(t, os.WriteFile(cfg.SettingsFile, []byte("{broken"), 0o600))
	service := limitsService(t, cfg)
	assert.EqualValues(t, 30, service.Config().VacuumBloatPercent)
	_, _, err = service.SetLimits(&limits, 0, "")
	assert.ErrorIs(t, err, ErrReadOnly)
}

func TestGetReturnsStateOfItsLimits(t *testing.T) {
	cfg := config.DefaultRecommendationsConfig()
	cfg.SettingsFile = filepath.Join(t.TempDir(), "recommendations.json")
	limits := limitsOf(cfg)
	limits.VacuumBloatPercent = 55
	started, release := make(chan struct{}, 1), make(chan struct{})
	service := newService(cfg, zap.NewNop().Sugar(), func(_ context.Context, got config.RecommendationsConfig) (*gp.RecommendationSnapshot, error) {
		started <- struct{}{}
		<-release
		return &gp.RecommendationSnapshot{Thresholds: got}, nil
	})
	results := make(chan Result, 1)
	go func() {
		result, _ := service.Get(context.Background(), false)
		results <- result
	}()
	<-started
	_, _, err := service.SetLimits(&limits, 0, "alice")
	require.NoError(t, err)
	close(release)
	result := <-results
	assert.EqualValues(t, 30, result.Snapshot.Thresholds.VacuumBloatPercent)
	assert.Zero(t, result.Limits.Version, "a form filled from this result must not overwrite the change")
}
