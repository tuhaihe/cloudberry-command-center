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

package gp

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ExtensionProblem is one difference between a host and the coordinator.
type ExtensionProblem struct {
	Host    string `json:"host"`
	Message string `json:"message"`
}

// ExtensionCheck is the result for one extension that is installed in at least
// one database.
type ExtensionCheck struct {
	Name      string
	Databases []string
	// VersionsByHost is the default version in the extension files of each
	// host. It is empty where the files are missing.
	VersionsByHost map[string]string
	Problems       []ExtensionProblem
}

// ExtensionConsistency compares the extensions of the coordinator with the
// hosts that run an acting primary segment.
type ExtensionConsistency struct {
	CheckedAt  time.Time
	Hosts      []string
	Extensions []ExtensionCheck
	// Failures lists the databases that could not be compared.
	Failures []DatabaseError
}

type extensionVersionRow struct {
	SegmentID int    `db:"segment_id"`
	Name      string `db:"name"`
	Version   string `db:"version"`
}

const (
	coordinatorExtensionFilesQ = `
SELECT -1 AS segment_id, name::text AS name, COALESCE(default_version, '') AS version
FROM pg_available_extensions`

	// segmentExtensionFilesQ makes the segments read their own extension
	// directory: pg_available_extensions() runs where the rows of gp_id are.
	segmentExtensionFilesQ = `
SELECT segment_id, name::text AS name, COALESCE(version, '') AS version
FROM (
  SELECT gp_execution_segment() AS segment_id,
         (pg_available_extensions()).name AS name,
         (pg_available_extensions()).default_version AS version
  FROM gp_dist_random('gp_id')
  WHERE gp_segment_id IN (%s)
) files`

	extensionCatalogQ = `
SELECT -1 AS segment_id, extname::text AS name, extversion AS version FROM pg_extension
UNION ALL
SELECT gp_segment_id AS segment_id, extname::text AS name, extversion AS version FROM gp_dist_random('pg_extension')`
)

// CheckExtensionConsistency reads the extension files of every host with an
// acting primary segment and the extension catalog of every segment. The
// result is not cached, so it always shows the present state.
func CheckExtensionConsistency(ctx context.Context) (*ExtensionConsistency, error) {
	currentDB, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	segments := make([]configAdvisorSegmentRow, 0)
	if err = currentDB.ExecQuery(ctx, configAdvisorSegmentsQ, &segments); err != nil {
		return nil, fmt.Errorf("query segments: %w", err)
	}
	hosts := primaryHosts(segments)

	files := make([]extensionVersionRow, 0)
	if err = currentDB.ExecQuery(ctx, coordinatorExtensionFilesQ, &files); err != nil {
		return nil, fmt.Errorf("query extension files on the coordinator: %w", err)
	}
	if contents := oneSegmentPerHost(hosts); len(contents) > 0 {
		rows := make([]extensionVersionRow, 0)
		if err = currentDB.ExecQuery(ctx, fmt.Sprintf(segmentExtensionFilesQ, strings.Join(contents, ", ")), &rows); err != nil {
			return nil, fmt.Errorf("query extension files on the segment hosts: %w", err)
		}
		files = append(files, rows...)
	}

	catalogs := make(map[string][]extensionVersionRow)
	failures, err := forEachDatabase(ctx, func(ctx context.Context, database string, conn *Connection) error {
		rows := make([]extensionVersionRow, 0)
		queryErr := queryOnDB(ctx, conn, extensionCatalogQ, &rows)
		if queryErr == nil {
			catalogs[database] = rows
		}
		return queryErr
	}, skipFailedDatabases)
	if err != nil {
		return nil, fmt.Errorf("query extension catalogs: %w", err)
	}

	result := compareExtensions(hosts, files, catalogs)
	result.Failures = failures
	result.CheckedAt = time.Now()
	return result, nil
}

// primaryHosts maps the content of the coordinator and of each acting primary
// to its host.
func primaryHosts(segments []configAdvisorSegmentRow) map[int]string {
	hosts := make(map[int]string)
	for _, segment := range segments {
		if segment.Role == "p" {
			hosts[segment.Content] = segment.Hostname
		}
	}
	return hosts
}

// oneSegmentPerHost picks the segments that read the extension files, as all
// segments of a host see the same files.
func oneSegmentPerHost(hosts map[int]string) []string {
	seen := make(map[string]bool)
	contents := make([]string, 0)
	for _, content := range sortedContents(hosts) {
		if content < 0 || seen[hosts[content]] {
			continue
		}
		seen[hosts[content]] = true
		contents = append(contents, strconv.Itoa(content))
	}
	return contents
}

func sortedContents(hosts map[int]string) []int {
	contents := make([]int, 0, len(hosts))
	for content := range hosts {
		contents = append(contents, content)
	}
	sort.Ints(contents)
	return contents
}

func versionsBySegment(rows []extensionVersionRow) map[int]map[string]string {
	versions := make(map[int]map[string]string)
	for _, row := range rows {
		if versions[row.SegmentID] == nil {
			versions[row.SegmentID] = make(map[string]string)
		}
		versions[row.SegmentID][row.Name] = row.Version
	}
	return versions
}

func compareExtensions(hosts map[int]string, files []extensionVersionRow, catalogs map[string][]extensionVersionRow) *ExtensionConsistency {
	checks := make(map[string]*ExtensionCheck)
	reported := make(map[string]bool)
	report := func(check *ExtensionCheck, host, message string) {
		// Several segments of a host have the same problem; say it once.
		key := check.Name + "\x00" + host + "\x00" + message
		if !reported[key] {
			reported[key] = true
			check.Problems = append(check.Problems, ExtensionProblem{Host: host, Message: message})
		}
	}
	contents := sortedContents(hosts)

	databases := make([]string, 0, len(catalogs))
	for database := range catalogs {
		databases = append(databases, database)
	}
	sort.Strings(databases)
	for _, database := range databases {
		catalog := versionsBySegment(catalogs[database])
		names := make(map[string]bool)
		for _, row := range catalogs[database] {
			names[row.Name] = true
		}
		for name := range names {
			check := checks[name]
			if check == nil {
				check = &ExtensionCheck{Name: name, VersionsByHost: make(map[string]string)}
				checks[name] = check
			}
			check.Databases = append(check.Databases, database)
			expected, onCoordinator := catalog[-1][name]
			for _, content := range contents {
				version, ok := catalog[content][name]
				switch {
				case !ok:
					report(check, hosts[content], fmt.Sprintf("not in the catalog of database %s", database))
				case onCoordinator && version != expected:
					report(check, hosts[content], fmt.Sprintf("version %s in the catalog of database %s, the coordinator has %s", version, database, expected))
				}
			}
		}
	}

	available := versionsBySegment(files)
	hostNames := make([]string, 0)
	seenHosts := make(map[string]bool)
	for _, content := range contents {
		host := hosts[content]
		// Only the first segment of a host has read the files, see oneSegmentPerHost.
		if seenHosts[host] {
			continue
		}
		seenHosts[host] = true
		hostNames = append(hostNames, host)
		for name, check := range checks {
			version, ok := available[content][name]
			check.VersionsByHost[host] = version
			expected, onCoordinator := available[-1][name]
			switch {
			case !ok:
				report(check, host, "extension files are missing")
			case onCoordinator && version != expected:
				report(check, host, fmt.Sprintf("extension files have version %s, the coordinator has %s", version, expected))
			}
		}
	}
	sort.Strings(hostNames)

	result := &ExtensionConsistency{Hosts: hostNames, Extensions: make([]ExtensionCheck, 0, len(checks))}
	for _, check := range checks {
		result.Extensions = append(result.Extensions, *check)
	}
	sort.Slice(result.Extensions, func(i, j int) bool { return result.Extensions[i].Name < result.Extensions[j].Name })
	return result
}
