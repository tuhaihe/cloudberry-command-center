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
	"strconv"
	"strings"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

// RestoreOptions says what to restore and where to.
type RestoreOptions struct {
	Timestamp string `json:"timestamp"`
	// Database is the target. It is created when it does not exist.
	Database string `json:"database"`
	// ReplaceRows empties the tables in an existing database and loads the
	// rows of the backup. Without it the restore creates the objects.
	ReplaceRows  bool     `json:"replaceRows"`
	Schemas      []string `json:"schemas,omitempty"`
	Tables       []Table  `json:"tables,omitempty"`
	Jobs         int      `json:"jobs"`
	PluginConfig string   `json:"pluginConfig,omitempty"`
	Analyze      bool     `json:"analyze"`
}

func (o *RestoreOptions) normalize() error {
	if !timestampPattern.MatchString(o.Timestamp) {
		return invalid("the backup id must have 14 digits")
	}
	if err := checkName("the target database", o.Database); err != nil {
		return err
	}
	if slices.Contains([]string{"postgres", "template0", "template1"}, o.Database) {
		return invalid("a restore into the system database %s is not allowed", o.Database)
	}
	if err := checkObjects(o.Schemas, o.Tables); err != nil {
		return err
	}
	if o.PluginConfig != "" {
		if err := checkPath("the plugin configuration file", o.PluginConfig); err != nil {
			return err
		}
	}
	return checkJobs(&o.Jobs)
}

// restoreFacts is what is known about the backup and its files.
type restoreFacts struct {
	facts
	// contents has the table of contents of the backup; nil when it cannot be
	// read, which is normal for a backup of a plugin.
	contents *Contents
	// data has the tables with rows in the backup and those it is built on.
	data []Table
	// problems are files that are missing, and unchecked says why the files
	// could not be checked.
	problems []string
	// elsewhere is set when files of a segment are missing.
	elsewhere bool
	unchecked string
	// quoted has the schema names as quote_ident writes them.
	quoted map[string]string
}

func planRestore(o *RestoreOptions, f *restoreFacts) *plan {
	p := &plan{program: "gprestore"}
	record := f.record(o.Timestamp)
	if record == nil {
		p.block("The backup history has no backup %s.", o.Timestamp)
		return p
	}
	exists := slices.Contains(f.cluster.Databases, o.Database)
	p.args = []string{"--timestamp", o.Timestamp}
	p.args = append(p.args, destination(record.BackupDir, o.PluginConfig)...)
	p.args = append(p.args, "--redirect-db", o.Database)

	checkSource(p, o, f, record)
	checkSelection(p, o, f)

	from := fmt.Sprintf("backup %s of database %q, taken %s", record.Timestamp, record.Database, formatTime(record.BackupTime))
	what := "Everything"
	switch {
	case len(o.Schemas) > 0:
		what = plural(len(o.Schemas), "schema") + " (" + some(o.Schemas) + ")"
	case len(o.Tables) > 0:
		names := make([]string, len(o.Tables))
		for i, table := range o.Tables {
			names[i] = table.String()
		}
		what = plural(len(o.Tables), "table") + " (" + some(names) + ")"
	}
	switch {
	case !exists && o.ReplaceRows:
		p.block("Database %q does not exist, so there are no rows to replace.", o.Database)
	case !exists:
		p.change("Database %q is created. %s from %s goes into it.", o.Database, what, from)
		if len(record.IncludeTables) > 0 || record.BackupType == "data-only" {
			p.block("This backup has only tables or only data, so gprestore cannot create the database from it. Create database %q and its schemas first.", o.Database)
		}
		p.args = append(p.args, "--create-db")
	default:
		p.confirm = o.Database
		if o.ReplaceRows {
			p.change("The tables in database %q are emptied and get the rows from %s. Restored: %s.", o.Database, from, what)
			p.warn("All rows that these tables have now are deleted. This cannot be undone. If the restore fails half way, some tables are empty or half full.")
			p.warn("Queries on a table wait while it is restored, and running queries can hold up the restore.")
			p.args = append(p.args, "--data-only", "--truncate-table")
		} else {
			p.change("%s from %s is created in the existing database %q.", what, from, o.Database)
			p.warn("Database %q is changed while others may use it. If the restore fails half way, the objects that it created stay.", o.Database)
			p.warn("Functions, types and other objects are not checked here. The restore stops at the first one that already exists.")
		}
		checkTarget(p, o, f, record)
	}

	for _, schema := range o.Schemas {
		p.args = append(p.args, "--include-schema", f.quotedSchema(schema))
	}
	for _, table := range o.Tables {
		p.args = append(p.args, "--include-table", table.argument())
	}
	if o.Jobs > 1 {
		if record.SingleDataFile {
			p.block("A backup with a single data file can only be restored with 1 job.")
		}
		p.args = append(p.args, "--jobs", strconv.Itoa(o.Jobs))
	}
	switch segments := int(record.SegmentCount); {
	case segments == f.segments():
	case segments == 0:
		p.warn("The backup does not say how many segments it was made with. If it was not %d, the restore fails.", f.segments())
	default:
		p.args = append(p.args, "--resize-cluster")
		p.change("The backup was made with %s and the cluster has %d now, so the rows are distributed again (--resize-cluster).", plural(segments, "segment"), f.segments())
		p.warn("A restore to another number of segments is slower, because every row moves.")
	}
	if o.Analyze {
		p.args = append(p.args, "--run-analyze")
	}
	return p
}

func (f *restoreFacts) quotedSchema(schema string) string {
	if f.contents != nil && f.contents.quoted[schema] != "" {
		return f.contents.quoted[schema]
	}
	return f.quoted[schema]
}

// checkSource looks at the backup itself.
func checkSource(p *plan, o *RestoreOptions, f *restoreFacts, record *gp.BackupRecord) {
	for _, timestamp := range append(slices.Clone(record.Needs), record.Timestamp) {
		needed := f.record(timestamp)
		switch {
		case needed == nil:
			p.block("Backup %s is needed and is not in the history.", timestamp)
		case needed.DateDeleted != "":
			p.block("Backup %s was deleted, at least in part.", timestamp)
		case !needed.Usable():
			p.block("Backup %s did not succeed (status %q).", timestamp, needed.Status)
		}
	}
	switch {
	case record.Plugin != "" && o.PluginConfig == "":
		p.block("The plugin %s stored this backup. Choose its configuration file.", pluginName(record.Plugin))
	case record.Plugin == "" && o.PluginConfig != "":
		p.block("This backup was made without a plugin. Remove the plugin configuration file.")
	case record.Plugin != "" && pluginName(record.Plugin) != f.plugin:
		p.block("The configuration file is for the plugin %s, but %s stored this backup.", f.plugin, pluginName(record.Plugin))
	case record.Plugin != "":
		p.warn("The files are in the storage of the plugin and could not be checked from here.")
	}
	if len(f.problems) > 0 {
		p.block("Files of the backup are missing: %s.", some(f.problems))
	}
	if f.elsewhere {
		advice := "copy the files to the host that is named here"
		if len(f.cluster.Switched) > 0 {
			advice = "rebalance the cluster, or " + advice
		}
		p.block("gprestore reads the files of a segment on the host where its primary runs now. If the segment ran on the host of its mirror then or does now, the files are on the other host: %s.", advice)
	}
	if f.unchecked != "" {
		p.warn("The files on the segments could not be checked: %s. gprestore checks them only after it has created the tables.", f.unchecked)
	}
}

// checkSelection looks for the chosen objects in the backup.
func checkSelection(p *plan, o *RestoreOptions, f *restoreFacts) {
	if f.contents == nil {
		return
	}
	var missing []string
	for _, schema := range o.Schemas {
		if f.contents.quoted[schema] == "" {
			missing = append(missing, schema)
		}
	}
	for _, table := range o.Tables {
		if !slices.Contains(f.contents.Tables, table) {
			missing = append(missing, table.String())
		}
	}
	if len(missing) > 0 {
		p.block("Not in the backup: %s.", some(missing))
	}
	// gprestore 2.2.0 takes the text before the first dot as the schema, and so
	// does not create such a schema for a single table.
	for _, table := range o.Tables {
		if !o.ReplaceRows && strings.Contains(table.Schema, ".") &&
			(f.database == nil || !slices.Contains(f.database.Schemas, table.Schema)) {
			p.block("gprestore cannot create the schema %q for a single table, because the name has a dot. Choose the whole schema.", table.Schema)
			break
		}
	}
}

// checkTarget compares the backup with what an existing database has.
func checkTarget(p *plan, o *RestoreOptions, f *restoreFacts, record *gp.BackupRecord) {
	switch {
	case o.ReplaceRows && record.BackupType == "metadata-only":
		p.block("This backup has no rows, so it cannot replace any.")
		return
	case !o.ReplaceRows && record.BackupType == "data-only":
		p.block("This backup has only rows. Choose to replace the rows of existing tables.")
		return
	case f.contents == nil || f.database == nil:
		p.warn("What database %q has now could not be compared with the backup.", o.Database)
		return
	}
	present := make(map[Table]bool, len(f.database.Relations))
	for _, relation := range f.database.Relations {
		present[Table(relation)] = true
	}
	var wrong []string
	if o.ReplaceRows {
		for _, table := range f.data {
			// With single tables, gprestore adds their partitions itself.
			if selects(o.Schemas, o.Tables, table) && !present[table] {
				wrong = append(wrong, table.String())
			}
		}
		if len(wrong) > 0 {
			p.block("These tables are not in database %q, so their rows cannot be replaced: %s.", o.Database, some(wrong))
		}
		return
	}
	for _, relation := range f.contents.relations {
		if selects(o.Schemas, o.Tables, relation) && present[relation] {
			wrong = append(wrong, relation.String())
		}
	}
	if len(wrong) > 0 {
		p.block("Already in database %q: %s. Restore into a new database, choose other objects, or replace the rows.", o.Database, some(wrong))
	}
	if len(record.IncludeTables) == 0 {
		return
	}
	var schemas []string
	for _, relation := range f.contents.relations {
		if selects(o.Schemas, o.Tables, relation) && !slices.Contains(f.database.Schemas, relation.Schema) && !slices.Contains(schemas, relation.Schema) {
			schemas = append(schemas, relation.Schema)
		}
	}
	if len(schemas) > 0 {
		p.block("The backup has only tables. Create these schemas in database %q first: %s.", o.Database, some(schemas))
	}
}
