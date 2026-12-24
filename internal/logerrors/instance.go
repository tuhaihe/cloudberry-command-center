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

package logerrors

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// instance is one database instance on this host and the place where its log
// is read.
type instance struct {
	DataDir string
	DBID    int32
	Content int32
	Pos     position
	Skipped int64
	Bad     int64 // malformed records

	settings map[string]string
	loc      *time.Location
	started  int64 // start of the postmaster in Unix seconds, 0 if it is not running
	parser   parser
	opened   bool // parser is at Pos
	backlog  int64
	confErr  error // why the settings cannot be read
	err      error // why the log cannot be read
}

// findDataDirs returns the data directories of the postmasters that run on
// this host. Only a postmaster has -D: its children rewrite their title.
func findDataDirs(procRoot string) ([]string, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procRoot, entry.Name(), "cmdline"))
		if err != nil {
			continue // the process has ended
		}
		args := strings.Split(string(raw), "\x00")
		if name := filepath.Base(args[0]); name != "postgres" && name != "postmaster" {
			continue
		}
		for i, arg := range args {
			dir, ok := strings.CutPrefix(arg, "-D")
			if !ok {
				continue
			}
			if dir == "" && i+1 < len(args) {
				dir = args[i+1]
			}
			if filepath.IsAbs(dir) {
				dirs = append(dirs, filepath.Clean(dir))
			}
			break
		}
	}
	return dirs, nil
}

// open opens a regular file. Any local user can run a process that looks like a
// database, so a FIFO or a device in its directory must not block the agent.
func open(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// readSmall reads a configuration or status file of an instance.
func readSmall(path string) ([]byte, error) {
	f, _, err := open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

var settingLine = regexp.MustCompile(`(?m)^\s*(gp_contentid|gp_dbid|log_timezone|log_directory|log_filename)\s*(?:=|\s)\s*(?:'([^']*)'|([^\s#']+))`)

// readSettings reads the few settings needed here. The agent on a segment host
// has no database connection. Later files override earlier ones, as in the
// server.
func readSettings(dataDir string) (map[string]string, error) {
	settings := make(map[string]string)
	for _, name := range []string{"postgresql.conf", "internal.auto.conf", "postgresql.auto.conf"} {
		raw, err := readSmall(filepath.Join(dataDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, m := range settingLine.FindAllSubmatch(raw, -1) {
			settings[string(m[1])] = string(m[2]) + string(m[3])
		}
	}
	return settings, nil
}

// refresh reads the settings of the instance again. It returns false when the
// directory is not a Cloudberry instance (any more).
func (in *instance) refresh() bool {
	if _, err := os.Stat(in.DataDir); errors.Is(err, fs.ErrNotExist) {
		return false
	}
	settings, err := readSettings(in.DataDir)
	in.confErr = accessError(err)
	if err != nil {
		return true
	}
	content, err := strconv.Atoi(settings["gp_contentid"])
	if err != nil {
		return false // a plain PostgreSQL server
	}
	in.Content = int32(content)
	if dbid, err := strconv.Atoi(settings["gp_dbid"]); err == nil {
		in.DBID = int32(dbid)
	}
	in.settings = settings
	in.loc = time.Local
	if name := settings["log_timezone"]; name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			in.loc = loc
		}
	}
	return true
}

// readStart reads the start time of the postmaster. Session numbers start again
// with it, so it is part of the key of a query.
func (in *instance) readStart() {
	in.started = 0
	raw, err := readSmall(filepath.Join(in.DataDir, "postmaster.pid"))
	if err != nil {
		return
	}
	if lines := bytes.SplitN(raw, []byte("\n"), 4); len(lines) == 4 {
		in.started, _ = strconv.ParseInt(string(bytes.TrimSpace(lines[2])), 10, 64)
	}
}

// activeLog returns the CSV file that the server writes now, or "" when the
// server does not say. The label is not checked: Cloudberry lists its CSV file
// as "stderr".
func (in *instance) activeLog() string {
	raw, err := readSmall(filepath.Join(in.DataDir, "current_logfiles"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if _, path, ok := strings.Cut(line, " "); ok && strings.HasSuffix(path, ".csv") {
			return in.abs(path)
		}
	}
	return ""
}

func (in *instance) abs(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(in.DataDir, path)
}

// logDir returns the log directory: from the active file, else from the
// settings, else the default of the server (pg_log before version 7).
func (in *instance) logDir(active string) string {
	if active != "" {
		return filepath.Dir(active)
	}
	if dir := in.settings["log_directory"]; dir != "" {
		return in.abs(dir)
	}
	if _, err := os.Stat(in.abs("log")); errors.Is(err, fs.ErrNotExist) {
		return in.abs("pg_log")
	}
	return in.abs("log")
}

// logPrefix is the fixed start of the log file names. Other CSV files in the
// directory must not be taken for a newer log.
func (in *instance) logPrefix() string {
	if name := in.settings["log_filename"]; name != "" {
		prefix, _, _ := strings.Cut(name, "%")
		return prefix
	}
	return "gpdb-"
}

// accessError adds what to do about a permission problem.
func accessError(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w: run the agent as the operating system user of the database", err)
	}
	return err
}
