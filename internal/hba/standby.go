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

package hba

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// standbyLocation is where the standby coordinator keeps its file. Host is
// empty when the cluster has no standby.
type standbyLocation struct {
	Host, DataDir                                        string
	CoordinatorHost, CoordinatorDataDir, CoordinatorFile string
}

// file is the path on the standby. A file outside the data directory has the
// same path on both hosts.
func (l standbyLocation) file() string {
	if rel, err := filepath.Rel(l.CoordinatorDataDir, l.CoordinatorFile); err == nil && filepath.IsLocal(rel) {
		return filepath.Join(l.DataDir, rel)
	}
	return l.CoordinatorFile
}

// Standby compares the file of the standby coordinator, which needs the same
// rules after a failover.
type Standby struct {
	Configured bool   `json:"configured"`
	Host       string `json:"host,omitempty"`
	Path       string `json:"path,omitempty"`
	DataDir    string `json:"dataDir,omitempty"`
	// SameRules ignores comments and blank lines.
	SameRules bool   `json:"sameRules"`
	Diff      string `json:"diff,omitempty"`
	// Error is set when the file of the standby could not be read.
	Error string `json:"error,omitempty"`
}

// CompareStandby reads the file of the standby. It never changes it.
func (s *Service) CompareStandby(ctx context.Context) (Standby, error) {
	srv, err := s.connect(ctx)
	if err != nil {
		return Standby{}, err
	}
	defer srv.Close()
	location, err := srv.Standby(ctx)
	if err != nil || location.Host == "" {
		return Standby{}, err
	}
	state, err := srv.State(ctx)
	if err != nil {
		return Standby{}, err
	}
	standby := Standby{Configured: true, Host: location.Host, Path: location.file(), DataDir: location.DataDir}
	var content string
	if location.Host == location.CoordinatorHost {
		var data []byte
		data, err = os.ReadFile(standby.Path)
		content = string(data)
	} else {
		content, err = s.readRemote(ctx, location.Host, standby.Path)
	}
	if err != nil {
		s.log.Warnf("hba: read %s on the standby coordinator: %v", standby.Path, err)
		standby.Error = err.Error()
		return standby, nil
	}
	standby.SameRules = slices.Equal(ruleKeys(state.Content), ruleKeys(content))
	standby.Diff = diff(content, state.Content, "standby", "coordinator")
	return standby, nil
}

// ruleKeys returns the rules without comments and spacing.
func ruleKeys(content string) []string {
	var keys []string
	for _, rule := range parse(content) {
		keys = append(keys, fmt.Sprintf("%s|%q|%q|%s|%s|%q|%s", rule.Type, rule.Databases, rule.Users, rule.Address, rule.Method, rule.Options, rule.Error))
	}
	return keys
}

// readOverSSH reads a file like the cluster tools do: with the keys of the user
// Command Center runs as, and without asking for anything.
func readOverSSH(ctx context.Context, host, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	command := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "--", host, "cat -- "+quoted)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			err = errors.New(text)
		}
		return "", fmt.Errorf("ssh to %s: %w", host, err)
	}
	return stdout.String(), nil
}
