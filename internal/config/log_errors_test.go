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

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogErrorsConfig(t *testing.T) {
	cfg, err := DefaultConfig()
	require.NoError(t, err)
	assert.False(t, cfg.LogErrors.Enabled)
	assert.False(t, cfg.LogErrors.CaptureStatement)

	path := filepath.Join(t.TempDir(), "cc.yaml")
	read := func(text string) (*Config, error) {
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		return ReadFromFile(path)
	}
	cfg, err = read("log_errors:\n  enabled: true\n  min_level: error\n  retention: 6h\n")
	require.NoError(t, err)
	assert.True(t, cfg.LogErrors.Enabled)
	assert.Equal(t, 6*time.Hour, cfg.LogErrors.Retention)
	assert.Equal(t, 5000, cfg.LogErrors.MaxGroups, "other defaults stay")

	for _, bad := range []string{"min_level: info", "interval: 10ms", "max_read_bytes: 1", "retention: 0s", "max_groups: 0", "max_samples: 101"} {
		_, err = read("log_errors:\n  " + bad + "\n")
		assert.ErrorContains(t, err, "log_errors.", bad)
	}
}
