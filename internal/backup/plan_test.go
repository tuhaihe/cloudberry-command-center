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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

func record(timestamp string, change ...func(*gp.BackupRecord)) gp.BackupRecord {
	at, _ := time.Parse("20060102150405", timestamp)
	r := gp.BackupRecord{
		Timestamp: timestamp, BackupTime: &at, Status: "Success", Database: "sales", BackupType: TypeFull,
		Compressed: true, CompressionType: "gzip", LeafPartitionData: true, SegmentCount: 2, BackupDir: "/backup",
	}
	for _, f := range change {
		f(&r)
	}
	return r
}

func incremental(needs ...string) func(*gp.BackupRecord) {
	return func(r *gp.BackupRecord) { r.BackupType, r.Needs = TypeIncremental, needs }
}

func testCluster() *gp.BackupCluster {
	return &gp.BackupCluster{
		DataDirectory: "/data/cdw/gpseg-1", Databases: []string{"postgres", "sales"},
		SegmentDirs:  map[int]string{0: "/data/s0/gpseg0", 1: "/data/s1/gpseg1"},
		SegmentHosts: map[int]string{0: "sdw1", 1: "sdw2"},
	}
}

func options(change ...func(*Options)) Options {
	o := Options{Database: "sales", Type: TypeFull, Compression: "gzip", BackupDir: "/backup"}
	for _, f := range change {
		f(&o)
	}
	return o
}

func TestOptionsRefused(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"no database":           func(o *Options) { o.Database = "" },
		"option as database":    func(o *Options) { o.Database = "--data-only" },
		"option as schema":      func(o *Options) { o.Schemas = []string{"-x"} },
		"schemas and tables":    func(o *Options) { o.Schemas, o.Tables = []string{"a"}, []Table{{"a", "b"}} },
		"quote in table":        func(o *Options) { o.Tables = []Table{{"a", `b"."c`}} },
		"line break":            func(o *Options) { o.Schemas = []string{"a\nb"} },
		"unknown type":          func(o *Options) { o.Type = "differential" },
		"incremental tables":    func(o *Options) { o.Type, o.Tables = TypeIncremental, []Table{{"a", "b"}} },
		"compression":           func(o *Options) { o.Compression = "lz4" },
		"level of gzip":         func(o *Options) { o.CompressionLevel = 10 },
		"jobs":                  func(o *Options) { o.Jobs = -1 },
		"relative directory":    func(o *Options) { o.BackupDir = "backup" },
		"root directory":        func(o *Options) { o.BackupDir = "/" },
		"space in directory":    func(o *Options) { o.BackupDir = "/data /x" },
		"parent directory":      func(o *Options) { o.BackupDir = "/data/../etc" },
		"command in directory":  func(o *Options) { o.BackupDir = "/data;reboot" },
		"directory and plugin":  func(o *Options) { o.PluginConfig = "/etc/s3.yaml" },
		"space in plugin file":  func(o *Options) { o.BackupDir, o.PluginConfig = "", "/etc/s 3.yaml" },
		"slash at the end":      func(o *Options) { o.BackupDir = "/backup/" },
		"two tables of a name":  func(o *Options) { o.Tables = []Table{{"a", "b"}, {"a", "b"}} },
		"quote and incremental": func(o *Options) { o.Type, o.Database = TypeIncremental, "it's" },
	} {
		t.Run(name, func(t *testing.T) {
			o := options(change)
			var invalid operations.InvalidError
			assert.ErrorAs(t, o.normalize(), &invalid)
		})
	}
}

func TestBackupArguments(t *testing.T) {
	o := options(func(o *Options) {
		o.Tables, o.Compression, o.CompressionLevel, o.Jobs, o.WithStats = []Table{{"Odd.Name", "T,1"}}, "zstd", 3, 4, true
	})
	require.NoError(t, o.normalize())
	assert.Equal(t, []string{
		"--dbname", "sales", "--include-table", `"Odd.Name"."T,1"`, "--compression-type", "zstd", "--compression-level", "3",
		"--jobs", "4", "--backup-dir", "/backup", "--with-stats",
	}, o.args(""))

	o = options(func(o *Options) {
		o.Type, o.Schemas, o.Compression, o.BackupDir, o.PluginConfig = TypeIncremental, []string{"app"}, "none", "", "/etc/s3.yaml"
	})
	require.NoError(t, o.normalize())
	assert.Equal(t, []string{
		"--dbname", "sales", "--incremental", "--from-timestamp", "20260101000000", "--leaf-partition-data", "--include-schema", "app",
		"--no-compression", "--jobs", "1", "--plugin-config", "/etc/s3.yaml",
	}, o.args("20260101000000"))
}

func TestFindBase(t *testing.T) {
	const full, first, second = "20260101000000", "20260102000000", "20260103000000"
	chain := func(change ...func(*gp.BackupRecord)) []gp.BackupRecord {
		return []gp.BackupRecord{record(second, append([]func(*gp.BackupRecord){incremental(full, first)}, change...)...), record(first, incremental(full)), record(full)}
	}
	o := options(func(o *Options) { o.Type = TypeIncremental })
	require.NoError(t, o.normalize())
	find := func(history []gp.BackupRecord) string {
		if base := o.findBase(history, "", 2); base != nil {
			return base.Timestamp
		}
		return ""
	}
	assert.Equal(t, second, find(chain()))
	for name, change := range map[string]func(*gp.BackupRecord){
		"failed":             func(r *gp.BackupRecord) { r.Status = "Failure" },
		"deleted":            func(r *gp.BackupRecord) { r.DateDeleted = "20260104000000" },
		"deletion failed":    func(r *gp.BackupRecord) { r.DateDeleted = "Local Delete Failed" },
		"other database":     func(r *gp.BackupRecord) { r.Database = "hr" },
		"other directory":    func(r *gp.BackupRecord) { r.BackupDir = "/other" },
		"plugin":             func(r *gp.BackupRecord) { r.Plugin = "/bin/gpbackup_s3_plugin" },
		"no leaf data":       func(r *gp.BackupRecord) { r.LeafPartitionData = false },
		"one data file":      func(r *gp.BackupRecord) { r.SingleDataFile = true },
		"not compressed":     func(r *gp.BackupRecord) { r.Compressed = false },
		"some schemas":       func(r *gp.BackupRecord) { r.IncludeSchemas = []string{"app"} },
		"without tables":     func(r *gp.BackupRecord) { r.ExcludeTables = []string{"app.x"} },
		"metadata only":      func(r *gp.BackupRecord) { r.BackupType = "metadata-only" },
		"other cluster size": func(r *gp.BackupRecord) { r.SegmentCount = 4 },
	} {
		assert.Equal(t, first, find(chain(change)), name)
	}
	broken := chain()
	broken[1].DateDeleted = "20260104000000"
	assert.Equal(t, full, find(broken), "a backup whose chain has a gap cannot be continued")
}

func TestPlanBackup(t *testing.T) {
	f := &facts{cluster: testCluster(), database: &gp.BackupDatabase{Schemas: []string{"app"}, Relations: []gp.BackupRelation{{Schema: "app", Name: "t"}}, SizeBytes: 2048}}
	o := options(func(o *Options) { o.Type = TypeIncremental })
	require.NoError(t, o.normalize())
	p := planBackup(&o, f)
	require.Len(t, p.blockers, 1)
	assert.Contains(t, p.blockers[0], "no earlier backup")
	assert.Empty(t, p.args, "nothing to run")

	f.history = []gp.BackupRecord{record("20260101000000")}
	p = planBackup(&o, f)
	assert.Empty(t, p.blockers)
	assert.Contains(t, p.args, "20260101000000")
	assert.NotContains(t, strings.Join(p.warnings, " "), "mirror")

	f.cluster.Switched = []int{0}
	assert.Contains(t, strings.Join(planBackup(&o, f).warnings, " "), "files go there: 0 (sdw1)")

	o = options(func(o *Options) { o.Tables = []Table{{"app", "t"}, {"app", "gone"}} })
	require.NoError(t, o.normalize())
	assert.Contains(t, planBackup(&o, f).blockers[0], "app.gone")
	f.database = nil
	assert.Contains(t, planBackup(&o, f).blockers[0], "does not exist")
}

func TestReadPlugin(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s3.yaml")
	_, err := readPlugin(file)
	assert.ErrorContains(t, err, "does not exist")

	require.NoError(t, os.WriteFile(file, []byte("executablepath: $GPHOME/bin/gpbackup_s3_plugin\noptions:\n  aws_secret_access_key: hidden\n"), 0o600))
	name, err := readPlugin(file)
	require.NoError(t, err)
	assert.Equal(t, "gpbackup_s3_plugin", name)

	require.NoError(t, os.Chmod(file, 0o666))
	_, err = readPlugin(file)
	assert.ErrorContains(t, err, "other users can change")

	require.NoError(t, os.Chmod(file, 0o600))
	require.NoError(t, os.Chmod(filepath.Dir(file), 0o777))
	_, err = readPlugin(file)
	assert.ErrorContains(t, err, "other users can replace")
	require.NoError(t, os.Chmod(filepath.Dir(file), 0o755))

	require.NoError(t, os.WriteFile(file, []byte("password: [hidden"), 0o600))
	_, err = readPlugin(file)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hidden")

	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(file, link))
	_, err = readPlugin(link)
	assert.ErrorContains(t, err, "not a regular file")
}

const testTOC = `
globalentries:
- {schema: "", name: sales, objecttype: DATABASE}
predataentries:
- {schema: app, name: app, objecttype: SCHEMA}
- {schema: '"Odd.Name"', name: '"T,1"', objecttype: TABLE}
- {schema: app, name: t, objecttype: TABLE}
- {schema: app, name: t, objecttype: TABLE}
- {schema: app, name: v, objecttype: VIEW}
dataentries:
- {schema: app, name: t}
`

func TestReadContents(t *testing.T) {
	file := filepath.Join(t.TempDir(), "toc.yaml")
	require.NoError(t, os.WriteFile(file, []byte(testTOC), 0o600))
	c, err := readContents(file)
	require.NoError(t, err)
	assert.Equal(t, []string{"Odd.Name", "app"}, c.Schemas)
	assert.Equal(t, `"Odd.Name"`, c.quoted["Odd.Name"])
	assert.Equal(t, []Table{{"Odd.Name", "T,1"}, {"app", "t"}}, c.Tables)
	assert.Equal(t, []Table{{"app", "t"}}, c.data)
	assert.Contains(t, c.relations, Table{"app", "v"})
}

func TestLayout(t *testing.T) {
	const timestamp = "20260101000000"
	r := record(timestamp)
	r.BackupDir = t.TempDir()
	_, err := findLayout(testCluster(), &r)
	assert.ErrorContains(t, err, "expected one")

	require.NoError(t, os.MkdirAll(filepath.Join(r.BackupDir, "gpseg-1", "backups"), 0o755))
	l, err := findLayout(testCluster(), &r)
	require.NoError(t, err)
	assert.Equal(t, r.BackupDir+"/gpseg-1/backups/20260101/20260101000000/gpbackup_20260101000000_report", l.file(timestamp, "report"))
	assert.Equal(t, r.BackupDir+"/gpseg1/backups/20260101/20260101000000", l.forContent(1, timestamp))

	require.NoError(t, os.MkdirAll(filepath.Join(r.BackupDir, "backups", "20260101", timestamp), 0o755))
	l, err = findLayout(testCluster(), &r)
	require.NoError(t, err)
	assert.Equal(t, r.BackupDir+"/backups/20260101/20260101000000", l.forContent(1, timestamp), "one directory for all segments")

	r.BackupDir = ""
	l, err = findLayout(testCluster(), &r)
	require.NoError(t, err)
	assert.Equal(t, "/data/s1/gpseg1/backups/20260101/20260101000000", l.forContent(1, timestamp))

	// 5 segments then, 2 now: contents 0, 2 and 4 are at segment 0.
	r.SegmentCount = 5
	files, expected := l.segmentFiles(&r, 3)
	assert.Equal(t, map[int]int{0: 9, 1: 6}, expected)
	assert.Equal(t, "^gpbackup_(0|2|4)_20260101000000", files[0].Pattern)
}

func restoreFixture() (*RestoreOptions, *restoreFacts) {
	f := &restoreFacts{
		facts: facts{cluster: testCluster(), history: []gp.BackupRecord{record("20260101000000")}},
		contents: &Contents{
			Schemas: []string{"app", "Odd"}, quoted: map[string]string{"app": "app", "Odd": `"Odd"`},
			Tables: []Table{{"app", "t"}, {"Odd", "u"}}, relations: []Table{{"app", "t"}, {"app", "v"}, {"Odd", "u"}},
		},
		data: []Table{{"app", "t"}, {"Odd", "u"}},
	}
	return &RestoreOptions{Timestamp: "20260101000000", Database: "sales_copy"}, f
}

func TestPlanRestoreIntoNewDatabase(t *testing.T) {
	o, f := restoreFixture()
	o.Schemas, o.Jobs, o.Analyze = []string{"Odd"}, 4, true
	require.NoError(t, o.normalize())
	p := planRestore(o, f)
	assert.Empty(t, p.blockers)
	assert.Empty(t, p.confirm)
	assert.Equal(t, []string{
		"--timestamp", "20260101000000", "--backup-dir", "/backup", "--redirect-db", "sales_copy", "--create-db",
		"--include-schema", `"Odd"`, "--jobs", "4", "--run-analyze",
	}, p.args)
}

func TestPlanRestoreIntoExistingDatabase(t *testing.T) {
	o, f := restoreFixture()
	o.Database = "sales"
	f.database = &gp.BackupDatabase{Schemas: []string{"app"}, Relations: []gp.BackupRelation{{Schema: "app", Name: "v"}}}
	require.NoError(t, o.normalize())
	p := planRestore(o, f)
	assert.Equal(t, "sales", p.confirm)
	require.Len(t, p.blockers, 1)
	assert.Contains(t, p.blockers[0], "app.v")

	o.Tables = []Table{{"app", "t"}}
	p = planRestore(o, f)
	assert.Empty(t, p.blockers, "only the chosen table counts")
	assert.NotContains(t, p.args, "--truncate-table")

	o.ReplaceRows = true
	p = planRestore(o, f)
	require.Len(t, p.blockers, 1)
	assert.Contains(t, p.blockers[0], "app.t", "a table must exist to replace its rows")

	f.database.Relations = append(f.database.Relations, gp.BackupRelation{Schema: "app", Name: "t"})
	p = planRestore(o, f)
	assert.Empty(t, p.blockers)
	assert.Contains(t, p.args, "--truncate-table")
	assert.Contains(t, p.args, "--data-only")
	assert.NotEmpty(t, p.warnings)
}

func TestPlanRestoreBlockers(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*RestoreOptions, *restoreFacts)
		want   string
	}{
		"unknown backup":  {func(o *RestoreOptions, _ *restoreFacts) { o.Timestamp = "20250101000000" }, "has no backup"},
		"failed backup":   {func(_ *RestoreOptions, f *restoreFacts) { f.history[0].Status = "Failure" }, "did not succeed"},
		"deleted":         {func(_ *RestoreOptions, f *restoreFacts) { f.history[0].DateDeleted = "Local Delete Failed" }, "deleted"},
		"chain":           {func(_ *RestoreOptions, f *restoreFacts) { incremental("20251231000000")(&f.history[0]) }, "20251231000000 is needed"},
		"missing files":   {func(_ *RestoreOptions, f *restoreFacts) { f.problems = []string{"segment 1"} }, "segment 1"},
		"not in backup":   {func(o *RestoreOptions, _ *restoreFacts) { o.Tables = []Table{{"app", "x"}} }, "app.x"},
		"no plugin file":  {func(_ *RestoreOptions, f *restoreFacts) { f.history[0].Plugin = "/bin/s3" }, "Choose its configuration"},
		"needless plugin": {func(o *RestoreOptions, _ *restoreFacts) { o.PluginConfig = "/etc/s3.yaml" }, "without a plugin"},
		"other plugin": {func(o *RestoreOptions, f *restoreFacts) {
			f.history[0].Plugin, f.plugin, o.PluginConfig = "/bin/s3", "dd", "/etc/dd.yaml"
		}, "is for the plugin dd"},
		"tables only": {func(_ *RestoreOptions, f *restoreFacts) { f.history[0].IncludeTables = []string{"app.t"} }, "Create database"},
		"schema with a dot": {func(o *RestoreOptions, f *restoreFacts) {
			odd := Table{"a.b", "t"}
			o.Tables, f.contents.Tables = []Table{odd}, append(f.contents.Tables, odd)
		}, "Choose the whole schema"},
		"rows of a new database": {func(o *RestoreOptions, _ *restoreFacts) { o.ReplaceRows = true }, "no rows to replace"},
		"single file and jobs":   {func(o *RestoreOptions, f *restoreFacts) { o.Jobs, f.history[0].SingleDataFile = 2, true }, "1 job"},
	} {
		t.Run(name, func(t *testing.T) {
			o, f := restoreFixture()
			test.change(o, f)
			require.NoError(t, o.normalize())
			p := planRestore(o, f)
			require.NotEmpty(t, p.blockers)
			assert.Contains(t, p.blockers[0], test.want)
		})
	}
	o, f := restoreFixture()
	f.elsewhere, f.problems = true, []string{"segment 1 (sdw2)"}
	assert.NotContains(t, planRestore(o, f).blockers[1], "rebalance the cluster")
	f.cluster.Switched = []int{1}
	assert.Contains(t, planRestore(o, f).blockers[1], "rebalance the cluster")

	o, f = restoreFixture()
	f.history[0].SegmentCount = 4
	require.NoError(t, o.normalize())
	assert.Contains(t, planRestore(o, f).args, "--resize-cluster")

	o.Database = "template1"
	assert.Error(t, o.normalize())
}
