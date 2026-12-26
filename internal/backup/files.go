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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

var timestampPattern = regexp.MustCompile(`^[0-9]{14}$`)

// layout finds the files of a backup the way gprestore does.
type layout struct {
	cluster *gp.BackupCluster
	// dir is the backup directory; empty for the data directories.
	dir string
	// prefix is the name of the segment directories below dir. It is empty
	// when all segments share dir.
	prefix string
}

func findLayout(cluster *gp.BackupCluster, record *gp.BackupRecord) (*layout, error) {
	l := &layout{cluster: cluster, dir: record.BackupDir}
	if l.dir == "" {
		return l, nil
	}
	if _, err := os.Stat(l.path(l.dir, record.Timestamp)); err == nil {
		return l, nil
	}
	found, err := filepath.Glob(filepath.Join(l.dir, "*-1", "backups"))
	if err != nil {
		return nil, err
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("found %d coordinator directories in %s, expected one", len(found), l.dir)
	}
	l.prefix = strings.TrimSuffix(filepath.Base(filepath.Dir(found[0])), "-1")
	return l, nil
}

func (l *layout) path(base, timestamp string) string {
	return filepath.Join(base, "backups", timestamp[:8], timestamp)
}

func (l *layout) forContent(content int, timestamp string) string {
	base := l.dir
	switch {
	case base == "" && content < 0:
		base = l.cluster.DataDirectory
	case base == "":
		base = l.cluster.SegmentDirs[content]
	case l.prefix != "":
		base = filepath.Join(base, fmt.Sprintf("%s%d", l.prefix, content))
	}
	return l.path(base, timestamp)
}

// file is a file of the backup on the coordinator, such as its "report".
func (l *layout) file(timestamp, kind string) string {
	return filepath.Join(l.forContent(-1, timestamp), "gpbackup_"+timestamp+"_"+kind)
}

// Contents is what a backup has.
type Contents struct {
	// Schemas and Tables have the plain names.
	Schemas []string `json:"schemas"`
	Tables  []Table  `json:"tables"`
	// quoted maps a plain schema name to the one in the backup, which
	// gprestore wants.
	quoted map[string]string
	// relations has the views and sequences too, and data the tables with rows
	// in this backup.
	relations []Table
	data      []Table
}

type tocEntry struct {
	Schema     string `yaml:"schema"`
	Name       string `yaml:"name"`
	ObjectType string `yaml:"objecttype"`
}

// maxTOCBytes bounds the memory for reading one table of contents.
const maxTOCBytes = 256 << 20

func readContents(path string) (*Contents, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxTOCBytes {
		return nil, fmt.Errorf("%s is too large to read", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var toc struct {
		Predata []tocEntry `yaml:"predataentries"`
		Data    []tocEntry `yaml:"dataentries"`
	}
	if err = yaml.Unmarshal(data, &toc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c := &Contents{Schemas: []string{}, Tables: []Table{}, quoted: map[string]string{}}
	table := func(entry tocEntry) Table {
		return Table{Schema: gp.UnquoteIdentifier(entry.Schema), Name: gp.UnquoteIdentifier(entry.Name)}
	}
	schema := func(entry tocEntry) {
		plain := gp.UnquoteIdentifier(entry.Schema)
		if _, known := c.quoted[plain]; !known && plain != "" {
			c.quoted[plain] = entry.Schema
			c.Schemas = append(c.Schemas, plain)
		}
	}
	// A table has another entry for each ALTER that belongs to it.
	seen := map[Table]bool{}
	for _, entry := range toc.Predata {
		schema(entry)
		if !slices.Contains([]string{"TABLE", "VIEW", "MATERIALIZED VIEW", "SEQUENCE"}, entry.ObjectType) || seen[table(entry)] {
			continue
		}
		seen[table(entry)] = true
		if entry.ObjectType == "TABLE" {
			c.Tables = append(c.Tables, table(entry))
		}
		c.relations = append(c.relations, table(entry))
	}
	for _, entry := range toc.Data {
		schema(entry)
		c.data = append(c.data, table(entry))
	}
	if len(toc.Predata) == 0 {
		c.Tables = slices.Clone(c.data) // a data-only backup
	}
	slices.Sort(c.Schemas)
	return c, nil
}

// selects reports whether a restore of schemas or tables takes the table.
func selects(schemas []string, tables []Table, table Table) bool {
	switch {
	case len(schemas) > 0:
		return slices.Contains(schemas, table.Schema)
	case len(tables) > 0:
		return slices.Contains(tables, table)
	}
	return true
}

// expectedFiles is the number of files that each segment of the original
// cluster wrote.
func expectedFiles(record *gp.BackupRecord, contents *Contents) int {
	switch {
	case record.BackupType == "metadata-only":
		return 0
	case record.SingleDataFile:
		return 2 // the data and its table of contents
	}
	return len(contents.data)
}

// segmentFiles returns where the files of a backup must be now, and how many.
// When the cluster has fewer segments than the backup, gprestore expects those
// of content c at content c modulo the number of segments.
func (l *layout) segmentFiles(record *gp.BackupRecord, each int) (files []gp.SegmentFiles, expected map[int]int) {
	now, then := len(l.cluster.SegmentDirs), int(record.SegmentCount)
	if then == 0 {
		then = now // not recorded by old versions
	}
	expected = make(map[int]int, now)
	origins := make(map[int][]string, now)
	for content := range then {
		target := content % now
		expected[target] += each
		origins[target] = append(origins[target], fmt.Sprint(content))
	}
	for content := range now {
		if len(origins[content]) == 0 {
			continue
		}
		files = append(files, gp.SegmentFiles{
			Content: content,
			Dir:     l.forContent(content, record.Timestamp),
			Pattern: fmt.Sprintf("^gpbackup_(%s)_%s", strings.Join(origins[content], "|"), record.Timestamp),
		})
	}
	return files, expected
}

func notExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
