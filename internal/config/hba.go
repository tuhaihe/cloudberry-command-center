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

// HBAEditorConfig controls changes to pg_hba.conf in the UI. Admins can always
// view the file.
type HBAEditorConfig struct {
	Enabled bool `config:"enabled" yaml:"enabled" json:"enabled"`
	// HistoryDir keeps the file as it was before each change.
	HistoryDir string `config:"history_dir" yaml:"history_dir" json:"historyDir"`
}

func (cfg HBAEditorConfig) validate(authEnabled bool) error {
	switch {
	case !cfg.Enabled:
		return nil
	case !authEnabled:
		return errors.New("hba_editor.enabled needs auth.enabled: true, otherwise everyone could change who may connect")
	case !filepath.IsAbs(cfg.HistoryDir):
		return errors.New("hba_editor.history_dir must be an absolute path, the old versions of pg_hba.conf are kept there")
	}
	return nil
}
