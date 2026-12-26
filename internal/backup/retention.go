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

// Retention says which backups of a schedule can be deleted.
type Retention struct {
	Enabled bool `json:"enabled"`
	// KeepDays is the age in days at which a backup can go.
	KeepDays int `json:"keepDays,omitempty"`
	// KeepFull is how many of the latest full backups always stay, with their
	// incremental ones.
	KeepFull int `json:"keepFull,omitempty"`
}

func (r *Retention) normalize() error {
	if !r.Enabled {
		*r = Retention{}
		return nil
	}
	if r.KeepDays < 1 || r.KeepDays > 3650 {
		return invalid("backups must be kept for 1 to 3650 days")
	}
	if r.KeepFull < 1 || r.KeepFull > 1000 {
		return invalid("at least 1 full backup must be kept")
	}
	return nil
}

// Chain is a full backup and the incremental ones that need it. It is kept or
// deleted as a whole.
type Chain struct {
	Full         string     `json:"full"`
	Incrementals []string   `json:"incrementals"`
	Database     string     `json:"database"`
	LastAt       *time.Time `json:"lastAt"`
	Delete       bool       `json:"delete"`
	// Reason says why the chain is kept or deleted.
	Reason string `json:"reason"`
	// failed is set when gpbackman could not delete it before.
	failed bool
}

// gone reports whether nothing is left of a backup.
func gone(r *gp.BackupRecord) bool { return r.Deleted }

// planRetention decides about the backups in made, those of one schedule. Others
// are never deleted, and neither is a chain that has one of them.
func planRetention(r Retention, made []string, f *facts, pluginConfig string, now time.Time) []Chain {
	own := make(map[string]bool, len(made))
	for _, timestamp := range made {
		own[timestamp] = true
	}
	history := slices.Clone(f.history)
	slices.SortFunc(history, func(a, b gp.BackupRecord) int { return strings.Compare(b.Timestamp, a.Timestamp) })

	chains := []Chain{}
	// A backup of another database or of other objects does not replace one.
	keptOf := map[string]int{}
	for i := range history {
		full := &history[i]
		if !own[full.Timestamp] || gone(full) || len(full.Needs) > 0 || full.BackupType == TypeIncremental {
			continue
		}
		chain := Chain{Full: full.Timestamp, Incrementals: []string{}, Database: full.Database, LastAt: full.BackupTime}
		blocked := deletionProblem(full, f, pluginConfig)
		chain.failed = full.DateDeleted != ""
		for j := range history {
			member := &history[j]
			if !slices.Contains(member.Needs, full.Timestamp) || gone(member) {
				continue
			}
			chain.Incrementals = append(chain.Incrementals, member.Timestamp)
			chain.failed = chain.failed || member.DateDeleted != ""
			if member.BackupTime != nil && (chain.LastAt == nil || member.BackupTime.After(*chain.LastAt)) {
				chain.LastAt = member.BackupTime
			}
			if blocked == "" && !own[member.Timestamp] {
				blocked = fmt.Sprintf("the incremental backup %s needs it and was not made by this schedule", member.Timestamp)
			}
			if blocked == "" {
				blocked = deletionProblem(member, f, pluginConfig)
			}
		}
		// Only a chain that can be restored counts as one to keep.
		usable := full.Usable()
		contents := fmt.Sprintf("%q", [][]string{{full.Database}, full.IncludeSchemas, full.IncludeTables, full.ExcludeSchemas, full.ExcludeTables})
		kept := keptOf[contents]
		switch {
		case usable && kept < r.KeepFull:
			keptOf[contents]++
			chain.Reason = "one of the latest " + plural(r.KeepFull, "full backup")
			if r.KeepFull == 1 {
				chain.Reason = "the latest full backup"
			}
		case kept < r.KeepFull:
			chain.Reason = "there is no newer full backup that succeeded"
		case blocked != "":
			chain.Reason = blocked
		case chain.LastAt == nil || now.Sub(*chain.LastAt) < time.Duration(r.KeepDays)*24*time.Hour:
			chain.Reason = "its latest backup is not " + plural(r.KeepDays, "day") + " old"
		default:
			chain.Delete = true
			chain.Reason = "older than " + plural(r.KeepDays, "day")
		}
		chains = append(chains, chain)
	}
	return chains
}

// deletionProblem says why gpbackman must not delete a backup.
func deletionProblem(r *gp.BackupRecord, f *facts, pluginConfig string) string {
	cluster := f.cluster
	switch {
	case (r.Plugin == "") != (pluginConfig == "") || r.Plugin != "" && pluginName(r.Plugin) != f.plugin:
		return "it is in the storage that the schedule used before"
	case strings.EqualFold(r.Status, "In Progress"):
		// gpbackman skips it, but would still delete the backup it needs.
		return "backup " + r.Timestamp + " is not finished"
	case strings.EqualFold(r.DateDeleted, "In progress"):
		return "backup " + r.Timestamp + " is being deleted, or its deletion was interrupted"
	case r.BackupType != "metadata-only" && int(r.SegmentCount) != len(cluster.SegmentDirs):
		return fmt.Sprintf("it was made with %d segments and the cluster has %d, so gpbackman would not find all files", r.SegmentCount, len(cluster.SegmentDirs))
	case r.Plugin == "" && len(cluster.Switched) > 0:
		return "segments run on the host of their mirror, so gpbackman would not find all files: " + f.switched()
	}
	paths := []string{r.BackupDir}
	if r.BackupDir == "" {
		paths = []string{cluster.DataDirectory}
		for _, dir := range cluster.SegmentDirs {
			paths = append(paths, dir)
		}
	}
	for _, path := range paths {
		if checkPath("", path) != nil {
			return "its directory has a character that gpbackman does not handle safely"
		}
	}
	return ""
}

// deleteArgs builds the command line that deletes chains. gpbackman needs
// --cascade even when the incremental backups are already gone. It stops at the
// first backup that it cannot delete, so those that failed before come last.
func deleteArgs(historyFile, pluginConfig string, chains []Chain) []string {
	args := []string{"backup-delete", "--history-db", historyFile, "--cascade"}
	if pluginConfig != "" {
		args = append(args, "--plugin-config", pluginConfig)
	}
	for _, failed := range []bool{false, true} {
		for _, chain := range chains {
			if chain.Delete && chain.failed == failed {
				args = append(args, "--timestamp", chain.Full)
			}
		}
	}
	return args
}
