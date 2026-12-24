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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func limitsService(t *testing.T, cfg config.RecommendationsConfig) *Service {
	t.Helper()
	service, err := NewService(cfg, nil, zap.NewNop().Sugar())
	require.NoError(t, err)
	return service
}

func TestSetLimits(t *testing.T) {
	cfg := config.DefaultRecommendationsConfig()
	cfg.StateFile = filepath.Join(t.TempDir(), "recommendations.json")
	service := limitsService(t, cfg)

	limits := limitsOf(cfg)
	limits.VacuumBloatPercent = 55
	before, after, err := service.SetLimits(&limits, 0, "alice")
	require.NoError(t, err)
	assert.EqualValues(t, 30, before.VacuumBloatPercent)
	assert.EqualValues(t, 55, after.VacuumBloatPercent)
	assert.Equal(t, cfg.SkewMaxTables, service.Config().SkewMaxTables)

	_, _, err = service.SetLimits(&limits, 0, "bob")
	assert.ErrorIs(t, err, ErrConflict)
	invalid := limits
	invalid.VacuumBloatPercent = -1
	_, _, err = service.SetLimits(&invalid, 1, "bob")
	assert.ErrorIs(t, err, ErrInvalidLimits)

	// The schedule is in the same file and has its own version.
	_, err = service.SetSchedule(Schedule{Enabled: true, Start: "02:00", End: "03:00"}, 0)
	require.NoError(t, err)

	service = limitsService(t, cfg)
	used, state := service.Limits()
	assert.EqualValues(t, 55, used.VacuumBloatPercent)
	assert.True(t, state.Changed)
	assert.Equal(t, "alice", state.UpdatedBy)
	assert.Equal(t, "02:00", service.Status().Schedule.Start)
	_, _, err = service.SetLimits(nil, 1, "alice")
	require.NoError(t, err)
	used, state = service.Limits()
	assert.EqualValues(t, 30, used.VacuumBloatPercent)
	assert.False(t, state.Changed)
}

func TestLimitsNeedAStateFile(t *testing.T) {
	cfg := config.DefaultRecommendationsConfig()
	limits := limitsOf(cfg)
	_, _, err := limitsService(t, cfg).SetLimits(&limits, 0, "")
	assert.ErrorIs(t, err, ErrNoStateFile)

	cfg.StateFile = filepath.Join(t.TempDir(), "recommendations.json")
	require.NoError(t, os.WriteFile(cfg.StateFile, []byte(`{"format":1,"limits":{"version":1,"limits":{"vacuumBloatPercent":-5}}}`), 0o600))
	_, err = NewService(cfg, nil, zap.NewNop().Sugar())
	assert.ErrorIs(t, err, ErrInvalidLimits)
}
