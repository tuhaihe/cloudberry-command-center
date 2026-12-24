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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// Exit codes of --check-host. 2 is also what pflag uses for a wrong flag.
const (
	hostCheckOK       = 0
	hostCheckWarnings = 1 // at least one warning, or a setting that could not be read
	hostCheckNotRun   = 2
	hostCheckCritical = 3
)

type hostCheckFlags struct {
	run      bool
	json     bool
	dataDirs []string
}

func registerHostCheckFlags(set *pflag.FlagSet, f *hostCheckFlags) {
	set.BoolVar(&f.run, "check-host", false,
		"check the OS settings of this host for Cloudberry and exit (no database, config file or agent required)")
	set.StringArrayVar(&f.dataDirs, "data-dir", nil,
		"with --check-host, a planned data directory whose disk is checked too; may be repeated")
	set.BoolVar(&f.json, "json", false, "with --check-host, print the result as JSON")
}

type collectHostFunc func(context.Context) (*storage.HostOSInfo, *storage.HostMemoryInfo, error)

// runHostCheck prints the report and returns the exit code.
func runHostCheck(ctx context.Context, f hostCheckFlags, collect collectHostFunc, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintf(stderr, "check-host: %v\n", err)
		return hostCheckNotRun
	}
	dataDirs := make([]string, 0, len(f.dataDirs))
	for _, dir := range f.dataDirs {
		if !filepath.IsAbs(dir) {
			return fail(fmt.Errorf("--data-dir %q must be an absolute path", dir))
		}
		resolved, err := resolvePlannedDir(filepath.Clean(dir))
		if err != nil {
			return fail(err)
		}
		dataDirs = append(dataDirs, resolved)
	}
	info, memory, err := collect(ctx)
	if err != nil {
		return fail(err)
	}
	report := gp.CheckHost(info, memory, dataDirs)
	if f.json {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(report)
	} else {
		_, err = io.WriteString(stdout, formatHostCheck(report))
	}
	if err != nil {
		return fail(err)
	}
	switch {
	case report.Summary.Critical > 0:
		return hostCheckCritical
	case report.Summary.Warning > 0 || report.Summary.Unknown > 0:
		return hostCheckWarnings
	default:
		return hostCheckOK
	}
}

// resolvePlannedDir follows the links of the part of an absolute path that
// exists already. The rest is where the directory will be created.
func resolvePlannedDir(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if !errors.Is(err, fs.ErrNotExist) || dir == "/" {
		return resolved, err
	}
	parent, err := resolvePlannedDir(filepath.Dir(dir))
	return filepath.Join(parent, filepath.Base(dir)), err
}

func formatHostCheck(report *gp.HostCheckReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Host check for %s\n\n", report.Hostname)
	for _, check := range report.Checks {
		// The summary text counts hosts; the detail has the values of this one.
		current := "not set, or not readable by this user"
		if len(check.Details) > 0 {
			current = check.Details[0].Value
		} else if check.Severity == "ok" {
			current = check.Current
		}
		fmt.Fprintf(&b, "%-10s%s: %s\n", strings.ToUpper(check.Severity), check.Title, current)
		if check.Severity == "ok" {
			continue
		}
		fmt.Fprintf(&b, "%-10sRecommended: %s\n%-10s%s\n", "", check.Recommended, "", check.Reason)
		if check.Fix != "" {
			fmt.Fprintf(&b, "%-10sFix:\n", "")
			for _, line := range strings.Split(check.Fix, "\n") {
				fmt.Fprintf(&b, "%-12s%s\n", "", line)
			}
		}
	}
	for _, skipped := range report.Skipped {
		fmt.Fprintf(&b, "%-10s%s: %s\n", "SKIPPED", skipped.Title, skipped.Reason)
	}
	s := report.Summary
	fmt.Fprintf(&b, "\n%d critical, %d warning, %d unknown, %d info, %d ok, %d skipped\n",
		s.Critical, s.Warning, s.Unknown, s.Info, s.OK, len(report.Skipped))
	return b.String()
}
