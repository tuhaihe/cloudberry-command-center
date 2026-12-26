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

package backup

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

// facts is the state of the cluster a plan is made for.
type facts struct {
	cluster *gp.BackupCluster
	history []gp.BackupRecord
	// database is what the database has now; nil when it does not exist.
	database *gp.BackupDatabase
	// plugin is the name of the plugin in the chosen configuration file.
	plugin string
}

func (f *facts) segments() int { return len(f.cluster.SegmentDirs) }

// switched names the segments that run on the host of their mirror, or is "".
func (f *facts) switched() string {
	names := make([]string, 0, len(f.cluster.Switched))
	for _, content := range f.cluster.Switched {
		names = append(names, fmt.Sprintf("%d (%s)", content, f.cluster.SegmentHosts[content]))
	}
	return some(names)
}

func (f *facts) record(timestamp string) *gp.BackupRecord {
	for i := range f.history {
		if f.history[i].Timestamp == timestamp {
			return &f.history[i]
		}
	}
	return nil
}

// plan is what a start would do. Nothing runs while it has blockers.
type plan struct {
	program  string
	args     []string
	changes  []string
	warnings []string
	blockers []string
	confirm  string
	// deletes has the backups that a cleanup deletes. The arguments name only
	// the full ones.
	deletes []string
}

func (p *plan) change(format string, args ...any) {
	p.changes = append(p.changes, fmt.Sprintf(format, args...))
}

func (p *plan) warn(format string, args ...any) {
	p.warnings = append(p.warnings, fmt.Sprintf(format, args...))
}

func (p *plan) block(format string, args ...any) {
	p.blockers = append(p.blockers, fmt.Sprintf(format, args...))
}

// some lists the first names, for a message.
func some(names []string) string {
	const shown = 5
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

func planBackup(o *Options, f *facts) *plan {
	p := &plan{program: "gpbackup"}
	if f.database == nil {
		p.block("Database %q does not exist.", o.Database)
		return p
	}
	var missing []string
	for _, schema := range o.Schemas {
		if !slices.Contains(f.database.Schemas, schema) {
			missing = append(missing, schema)
		}
	}
	for _, table := range o.Tables {
		if !slices.Contains(f.database.Relations, gp.BackupRelation(table)) {
			missing = append(missing, table.String())
		}
	}
	if len(missing) > 0 {
		p.block("Not in database %q: %s.", o.Database, some(missing))
	}

	what := fmt.Sprintf("the whole database %q (%s before compression)", o.Database, formatBytes(f.database.SizeBytes))
	switch {
	case len(o.Schemas) > 0:
		what = fmt.Sprintf("%s of database %q: %s", plural(len(o.Schemas), "schema"), o.Database, some(o.Schemas))
	case len(o.Tables) > 0:
		names := make([]string, len(o.Tables))
		for i, table := range o.Tables {
			names[i] = table.String()
		}
		what = fmt.Sprintf("%s of database %q: %s", plural(len(o.Tables), "table"), o.Database, some(names))
		p.warn("A backup of single tables has no schemas, roles or database settings. It can only be restored into a database that already has the schemas.")
	}
	base := ""
	if o.Type == TypeIncremental {
		record := o.findBase(f.history, f.plugin, f.segments())
		if record == nil {
			p.block("There is no earlier backup to continue. An incremental backup needs a successful full backup of the same database and schemas, in the same place, with leaf partition data, the same use of compression and the same number of segments. Take a full backup with leaf partition data first.")
			return p
		}
		base = record.Timestamp
		p.change("Incremental backup of %s. It continues the %s backup %s.", what, record.BackupType, base)
		p.warn("Only append-optimized tables are backed up incrementally. Heap tables are written in full each time. A restore needs all %s of the chain.", plural(len(record.Needs)+2, "backup"))
	} else {
		p.change("Full backup of %s.", what)
	}
	switch {
	case o.PluginConfig != "":
		p.change("The plugin %s stores the files.", f.plugin)
	case o.BackupDir != "":
		p.change("The files go to %s on the coordinator and on every segment host.", o.BackupDir)
	default:
		p.change("The files go into the data directory of the coordinator and of each segment.")
		p.warn("Backups in the data directories are lost together with the disks they should protect against. Choose a directory on other storage.")
	}
	if switched := f.switched(); switched != "" && o.PluginConfig == "" {
		p.warn("These segments run on the host of their mirror, and their files go there: %s. After a rebalance, a restore does not find them, unless all hosts share the directory. Rebalance the cluster first if you can.", switched)
	}
	p.warn("gpbackup holds an ACCESS SHARE lock on each table. Queries and loads go on, but ALTER, DROP and TRUNCATE wait until the backup ends.")
	p.args = o.args(base)
	return p
}

func formatBytes(bytes int64) string {
	value, units := float64(bytes), []string{"B", "KB", "MB", "GB", "TB", "PB"}
	i := 0
	for ; value >= 1024 && i < len(units)-1; i++ {
		value /= 1024
	}
	if i == 0 {
		return fmt.Sprintf("%d B", bytes)
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}

func formatTime(t *time.Time) string {
	if t == nil {
		return "unknown time"
	}
	return t.Format("2006-01-02 15:04 MST")
}
