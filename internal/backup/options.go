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

// Package backup plans backups and restores with gpbackup, gprestore and
// gpbackman, and runs backups on a schedule. The tools themselves are started
// by package operations.
package backup

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"gopkg.in/yaml.v3"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

func invalid(format string, args ...any) error {
	return operations.InvalidError(fmt.Sprintf(format, args...))
}

const (
	TypeFull        = "full"
	TypeIncremental = "incremental"

	maxJobs    = 64
	maxObjects = 1000
)

// Table names a table without quotes.
type Table struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

func (t Table) String() string { return t.Schema + "." + t.Name }

// argument is the name as both tools take it: with quotes, a dot in a name is
// not taken for the end of the schema.
func (t Table) argument() string { return `"` + t.Schema + `"."` + t.Name + `"` }

// Options says what a backup contains and where it goes.
type Options struct {
	Database string `json:"database"`
	Type     string `json:"type"`
	// Schemas or Tables limit the backup; at most one of them is set.
	Schemas []string `json:"schemas,omitempty"`
	Tables  []Table  `json:"tables,omitempty"`
	// LeafPartitionData writes one file per leaf partition. Only such a backup
	// can be the base of an incremental one.
	LeafPartitionData bool   `json:"leafPartitionData"`
	Compression       string `json:"compression"` // gzip, zstd or none
	CompressionLevel  int    `json:"compressionLevel,omitempty"`
	Jobs              int    `json:"jobs"`
	// BackupDir or PluginConfig is the destination. Without both, gpbackup
	// writes into the data directory of each segment.
	BackupDir string `json:"backupDir,omitempty"`
	// PluginConfig is the path of a file on the coordinator. Its content is
	// never shown, because it can have credentials.
	PluginConfig string `json:"pluginConfig,omitempty"`
	WithStats    bool   `json:"withStats"`
}

// safePath has no character that means something to a shell. gpbackman puts the
// path of a backup into "rm -rf" on the segments without quotes, and gpbackup
// does the same with mkdir.
var safePath = regexp.MustCompile(`^/[A-Za-z0-9_./-]*[A-Za-z0-9_-]$`)

func checkPath(label, value string) error {
	if !safePath.MatchString(value) || path.Clean(value) != value {
		return invalid("%s must be an absolute path of letters, digits and _ . - / only", label)
	}
	return nil
}

func checkName(label, name string) error { return operations.CheckValue(label, name) }

func checkObjects(schemas []string, tables []Table) error {
	if len(schemas) > 0 && len(tables) > 0 {
		return invalid("choose schemas or tables, not both")
	}
	if len(schemas) > maxObjects || len(tables) > maxObjects {
		return invalid("choose at most %d schemas or tables", maxObjects)
	}
	for i, schema := range schemas {
		if err := checkName("a schema", schema); err != nil {
			return err
		}
		if slices.Contains(schemas[:i], schema) {
			return invalid("schema %q is listed twice", schema)
		}
	}
	for i, table := range tables {
		for _, name := range []string{table.Schema, table.Name} {
			if err := checkName("a table", name); err != nil {
				return err
			}
			// The tools split a name at its quotes and cannot handle more.
			if strings.Contains(name, `"`) {
				return invalid("table %s has a double quote in its name; choose its schema instead", table)
			}
		}
		if slices.Contains(tables[:i], table) {
			return invalid("table %s is listed twice", table)
		}
	}
	return nil
}

func checkJobs(jobs *int) error {
	if *jobs == 0 {
		*jobs = 1
	}
	if *jobs < 1 || *jobs > maxJobs {
		return invalid("jobs must be 1 to %d", maxJobs)
	}
	return nil
}

func (o *Options) normalize() error {
	if err := checkName("the database", o.Database); err != nil {
		return err
	}
	if err := checkObjects(o.Schemas, o.Tables); err != nil {
		return err
	}
	switch o.Type {
	case TypeFull:
	case TypeIncremental:
		if len(o.Tables) > 0 {
			// gpbackup compares the lists after it added the partitions, so
			// the base cannot be found reliably from here.
			return invalid("an incremental backup of single tables is not offered; choose schemas or the whole database")
		}
		if strings.Contains(o.Database, "'") {
			return invalid("gpbackup cannot find the base of an incremental backup when the database name has a quote")
		}
		o.LeafPartitionData = true
	default:
		return invalid("the type must be full or incremental")
	}
	highest := map[string]int{"gzip": 9, "zstd": 19}[o.Compression]
	switch {
	case o.Compression == "none":
		o.CompressionLevel = 0
	case highest == 0:
		return invalid("the compression must be gzip, zstd or none")
	default:
		if o.CompressionLevel == 0 {
			o.CompressionLevel = 1
		}
		if o.CompressionLevel < 1 || o.CompressionLevel > highest {
			return invalid("the level of %s must be 1 to %d", o.Compression, highest)
		}
	}
	if err := checkJobs(&o.Jobs); err != nil {
		return err
	}
	switch {
	case o.BackupDir != "" && o.PluginConfig != "":
		return invalid("choose a directory or a plugin, not both")
	case o.BackupDir != "":
		return checkPath("the backup directory", o.BackupDir)
	case o.PluginConfig != "":
		return checkPath("the plugin configuration file", o.PluginConfig)
	}
	return nil
}

// args builds the command line of gpbackup. base is the backup that an
// incremental one continues.
func (o *Options) args(base string) []string {
	args := []string{"--dbname", o.Database}
	if o.Type == TypeIncremental {
		args = append(args, "--incremental", "--from-timestamp", base)
	}
	if o.LeafPartitionData {
		args = append(args, "--leaf-partition-data")
	}
	for _, schema := range o.Schemas {
		args = append(args, "--include-schema", schema)
	}
	for _, table := range o.Tables {
		args = append(args, "--include-table", table.argument())
	}
	if o.Compression == "none" {
		args = append(args, "--no-compression")
	} else {
		args = append(args, "--compression-type", o.Compression, "--compression-level", strconv.Itoa(o.CompressionLevel))
	}
	args = append(args, "--jobs", strconv.Itoa(o.Jobs))
	args = append(args, destination(o.BackupDir, o.PluginConfig)...)
	if o.WithStats {
		args = append(args, "--with-stats")
	}
	return args
}

func destination(backupDir, pluginConfig string) []string {
	switch {
	case backupDir != "":
		return []string{"--backup-dir", backupDir}
	case pluginConfig != "":
		return []string{"--plugin-config", pluginConfig}
	}
	return nil
}

// findBase returns the backup that gpbackup can continue with o, or nil. The
// rules are those of matchesIncrementalFlags in gpbackup, and three more: all
// backups it needs must still exist, it must have metadata and data, and the
// cluster must have the same number of segments.
func (o *Options) findBase(history []gp.BackupRecord, plugin string, segments int) *gp.BackupRecord {
	usable := make(map[string]bool, len(history))
	for i := range history {
		usable[history[i].Timestamp] = history[i].Usable() && int(history[i].SegmentCount) == segments
	}
	var base *gp.BackupRecord
	for i := range history {
		r := &history[i]
		if !usable[r.Timestamp] || r.BackupType != TypeFull && r.BackupType != TypeIncremental ||
			r.Database != o.Database || r.BackupDir != o.BackupDir || pluginName(r.Plugin) != plugin ||
			!r.LeafPartitionData || r.SingleDataFile || r.Compressed != (o.Compression != "none") ||
			len(r.IncludeTables)+len(r.ExcludeSchemas)+len(r.ExcludeTables) > 0 || !sameSet(r.IncludeSchemas, o.Schemas) ||
			slices.ContainsFunc(r.Needs, func(needed string) bool { return !usable[needed] }) {
			continue
		}
		if base == nil || r.Timestamp > base.Timestamp {
			base = r
		}
	}
	return base
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func pluginName(executable string) string {
	if executable == "" {
		return ""
	}
	return path.Base(executable)
}

// readPlugin returns the name of the plugin in a configuration file. gpbackup
// starts that program on every host, so nobody else may be able to change the
// file.
func readPlugin(file string) (string, error) {
	info, err := os.Lstat(file)
	if err != nil {
		if os.IsNotExist(err) {
			return "", invalid("the plugin configuration file %s does not exist on the coordinator", file)
		}
		return "", invalid("the plugin configuration file %s cannot be read", file)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.Mode().IsRegular():
		return "", invalid("the plugin configuration %s is not a regular file", file)
	case info.Mode().Perm()&0o022 != 0:
		return "", invalid("other users can change %s; allow writing to its owner only", file)
	case ok && stat.Uid != 0 && int(stat.Uid) != os.Geteuid():
		return "", invalid("%s must belong to the user that runs Command Center, or to root", file)
	case info.Size() > 1<<20:
		return "", invalid("%s is too large for a plugin configuration", file)
	}
	// Who can write to a directory above can replace the file, unless the
	// directory is sticky like /tmp.
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		parent, statErr := os.Stat(dir)
		if statErr != nil {
			return "", invalid("the plugin configuration file %s cannot be read", file)
		}
		if parent.Mode().Perm()&0o022 != 0 && parent.Mode()&os.ModeSticky == 0 {
			return "", invalid("other users can replace %s, because they can write to %s", file, dir)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", invalid("the plugin configuration file %s cannot be read", file)
	}
	var content struct {
		ExecutablePath string `yaml:"executablepath"`
	}
	// The error of the parser can quote the file, which can have a password.
	if yaml.Unmarshal(data, &content) != nil || content.ExecutablePath == "" {
		return "", invalid("%s has no executablepath, so it is not a plugin configuration", file)
	}
	return filepath.Base(content.ExecutablePath), nil
}
