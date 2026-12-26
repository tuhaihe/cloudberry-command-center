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
	"errors"
	"path/filepath"
)

// ClusterOperationsConfig controls if admins can run the utilities of the
// cluster, such as gprecoverseg, in the UI. Previews always work.
type ClusterOperationsConfig struct {
	Enabled bool `config:"enabled" yaml:"enabled" json:"enabled"`
	// StateDir keeps the state and the log of each operation.
	StateDir string `config:"state_dir" yaml:"state_dir" json:"stateDir"`
}

func (cfg ClusterOperationsConfig) validate(authEnabled bool) error {
	switch {
	case !cfg.Enabled:
		return nil
	case !authEnabled:
		return errors.New("cluster_operations.enabled needs auth.enabled: true, otherwise everyone could change the cluster")
	case !filepath.IsAbs(cfg.StateDir):
		return errors.New("cluster_operations.state_dir must be an absolute path, the state and the logs of the operations are kept there")
	}
	return nil
}
