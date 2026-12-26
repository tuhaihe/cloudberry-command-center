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

package recovery

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/cloudberry-command-center/internal/operations"
)

// copyProgress matches the lines that gprecoverseg writes for each segment
// while it copies: "sdw1 (dbid 7): 1234/5678 kB (21%), 0/1 tablespace".
const copyProgress = `^\S+ \(dbid (\d+)\): `

func (p *plan) recover(ctx context.Context) error {
	req := p.req
	if len(req.DBIDs) == 0 {
		return operations.InvalidError("Select at least one segment.")
	}
	moving := len(req.NewHosts) > 0
	p.preview.Differential = strings.Contains(p.help(p.home), "--differential")
	mode := []string{}
	switch {
	case moving && req.Mode != ModeFull:
		return operations.InvalidError("Only a full recovery can move segments to another host.")
	case req.Mode == ModeIncremental, req.Mode == ModeFull && moving:
	case req.Mode == ModeFull:
		mode = []string{"-F"}
	case req.Mode == ModeDifferential && p.preview.Differential:
		mode = []string{"--differential"}
	case req.Mode == ModeDifferential:
		return operations.InvalidError("The gprecoverseg of this version has no differential recovery.")
	default:
		return operations.InvalidError("There is no such way to recover a segment.")
	}

	var rows []SegmentPlan
	others := 0
	for _, seg := range p.layout {
		selected := slices.Contains(req.DBIDs, seg.DBID)
		switch {
		case isSegment(seg) && seg.down() && selected:
			rows = append(rows, SegmentPlan{Segment: seg})
		case isSegment(seg) && seg.down():
			others++
		case selected:
			return operations.InvalidError(fmt.Sprintf("Segment %s (dbid %d) is not down any more. Close this and look again.", seg.name(), seg.DBID))
		}
	}
	if len(rows) != len(req.DBIDs) {
		return operations.InvalidError("A selected segment does not exist any more. Close this and look again.")
	}
	failed := p.hosts(func(s Segment) bool { return slices.Contains(req.DBIDs, s.DBID) })
	if moving {
		if err := p.move(rows, failed, others); err != nil {
			return err
		}
	}

	sizes, sizeErr := p.db.Sizes(ctx)
	if sizeErr != nil {
		p.warn("The size of the segments could not be read, so nobody checked if there is enough space.")
	}
	wanted := map[string][]string{}
	for i, row := range rows {
		if size, ok := sizes[row.Content]; ok {
			rows[i].Bytes = &size
		}
		if peer := p.find(row.Content, "p"); peer != nil {
			rows[i].Peer = peer.name()
			wanted[peer.Host] = append(wanted[peer.Host], peer.DataDir)
		}
		host := rows[i].target()
		wanted[host] = append(wanted[host], row.DataDir)
	}
	reports := p.inspectAll(ctx, p.home, wanted)
	needed, impossible := space{}, 0
	for i := range rows {
		rows[i].Problem = p.problem(rows[i], reports)
		if rows[i].Problem != "" {
			impossible++
			continue
		}
		host := rows[i].target()
		dir := reports[host].Directories[rows[i].DataDir]
		if req.Mode != ModeIncremental && rows[i].Bytes != nil && dir.Used >= 0 {
			needed.add(host, dir, *rows[i].Bytes)
		}
		if req.Mode == ModeFull && dir.Kind == "other" {
			p.warn(fmt.Sprintf("%s on %s has files, but is no complete data directory. Its content is overwritten.", rows[i].DataDir, host))
		}
	}
	if impossible > 0 {
		p.block(fmt.Sprintf("%d of %s cannot be recovered this way. The list below says why.", impossible, count(len(rows), "segment", "segments")))
	}
	for _, problem := range needed.problems() {
		p.block(problem)
	}
	p.preview.Segments = rows
	if moving {
		// gprecoverseg -p has no list of segments: it takes all that are down when
		// it starts. Looking at the hosts took some time, so look again.
		again, err := p.db.Segments(ctx)
		if err != nil {
			return err
		}
		if !slices.Equal(layout(again), p.layout) {
			return operations.ErrChanged
		}
	}

	var step operations.Step
	if moving {
		targets := make([]string, len(failed))
		for i, host := range failed {
			targets[i] = req.NewHosts[host]
		}
		step.Args = []string{"-a", "-p", strings.Join(targets, ",")}
		p.change(fmt.Sprintf("Copy %s completely to %s, and use the copies from now on.", count(len(rows), "segment", "segments"), strings.Join(targets, ", ")))
		p.warn("The old data directories stay on " + strings.Join(failed, ", ") + ". Remove them yourself when nobody needs them.")
	} else {
		var file strings.Builder
		for _, row := range rows {
			fmt.Fprintf(&file, "%s|%d|%s\n", row.Address, row.Port, row.DataDir)
		}
		p.spec.Files = map[string]string{"segments.conf": file.String()}
		step.Args = append([]string{"-a", "-i", "{dir}/segments.conf"}, mode...)
		switch req.Mode {
		case ModeIncremental:
			p.change(fmt.Sprintf("Bring %s back and copy only what changed since the failure.", count(len(rows), "segment", "segments")))
		case ModeDifferential:
			p.change(fmt.Sprintf("Bring %s back and copy only the files that differ.", count(len(rows), "segment", "segments")))
		case ModeFull:
			p.change(fmt.Sprintf("Overwrite the data %s with a complete copy of the peer.", count(len(rows), "directory", "directories")))
		}
	}
	p.change("Start the segments as mirrors. They follow their primaries until they are in sync.")
	if req.Mode == ModeFull {
		p.preview.Confirm = strings.Join(failed, ",")
	}
	if others > 0 {
		p.warn(count(others, "other failed segment stays down.", "other failed segments stay down."))
	}
	if slices.ContainsFunc(rows, func(r SegmentPlan) bool { return r.Preferred == "p" }) {
		p.warn("Some of these segments were primaries before. They come back as mirrors. Rebalance the cluster afterwards.")
	}
	p.warn("Queries go on, but the hosts with the data have more work while the segments are copied.")

	step.Title, step.Program, step.Progress = "Recover the segments", "gprecoverseg", copyProgress
	p.spec.Title = "Recover " + count(len(rows), "failed segment", "failed segments")
	p.spec.Target = strings.Join(failed, ", ")
	if moving {
		p.spec.Title = "Move " + count(len(rows), "failed segment", "failed segments")
		for i, host := range failed {
			failed[i] = host + " → " + req.NewHosts[host]
		}
		p.spec.Target = strings.Join(failed, ", ")
	}
	p.spec.Steps = []operations.Step{step}
	p.params.Mode = req.Mode
	for _, row := range rows {
		segment := row.Segment
		segment.Host = row.target()
		p.params.Segments = append(p.params.Segments, segment)
	}
	return nil
}

func (r SegmentPlan) target() string {
	if r.NewHost != "" {
		return r.NewHost
	}
	return r.Host
}

// move assigns the new hosts and ports like gprecoverseg -p does.
func (p *plan) move(rows []SegmentPlan, failed []string, others int) error {
	if others > 0 {
		return operations.InvalidError("gprecoverseg can only move all failed segments at once, and there are more of them. Close this and look again.")
	}
	if !slices.Equal(slices.Sorted(maps.Keys(p.req.NewHosts)), failed) {
		return operations.InvalidError("Name one new host for each failed host.")
	}
	used := map[string]bool{}
	first := 0
	for _, seg := range p.layout {
		used[seg.name()] = true
		if isSegment(seg) && (first == 0 || seg.Port < first) {
			first = seg.Port
		}
	}
	taken := map[string]bool{}
	for _, host := range failed {
		target := p.req.NewHosts[host]
		if err := checkHost(target); err != nil {
			return err
		}
		if taken[target] || slices.Contains(failed, target) {
			return operations.InvalidError("Each failed host needs another host that has no failed segment.")
		}
		taken[target] = true
		for i := range rows {
			if rows[i].Host != host {
				continue
			}
			port := first
			for used[target+":"+strconv.Itoa(port)] {
				port++
			}
			used[target+":"+strconv.Itoa(port)] = true
			rows[i].NewHost, rows[i].NewPort = target, port
		}
	}
	return nil
}

// problem says why a segment cannot be recovered, or "".
func (p *plan) problem(row SegmentPlan, reports map[string]hostReport) string {
	peer := p.find(row.Content, "p")
	switch {
	case peer == nil || peer.down():
		return "its peer is down too, so there is no copy of the data to recover from."
	case reports[peer.Host].Error != "":
		return fmt.Sprintf("its peer host %s does not answer over SSH: %s", peer.Host, reports[peer.Host].Error)
	case reports[peer.Host].Directories[peer.DataDir].Kind != "data":
		return fmt.Sprintf("its peer has no data directory %s on %s.", peer.DataDir, peer.Host)
	case peer.Host == row.NewHost:
		return peer.Host + " has the other copy already. Both would be lost together. Choose another host."
	case !safeDir.MatchString(row.DataDir):
		return "its data directory has characters that the utility cannot handle. Recover it by hand."
	}
	host := row.target()
	report := reports[host]
	dir := report.Directories[row.DataDir]
	switch {
	case report.Error != "" && row.NewHost == "":
		return fmt.Sprintf("host %s does not answer over SSH: %s. Repair the host, or recover to another host.", host, report.Error)
	case report.Error != "":
		return fmt.Sprintf("host %s does not answer over SSH: %s", host, report.Error)
	case !report.Software:
		return fmt.Sprintf("host %s has no database software in %s.", host, p.home)
	case !dir.Writable:
		return fmt.Sprintf("%s on %s cannot be written.", dir.Parent, host)
	case row.NewHost != "" && dir.Kind != "missing" && dir.Kind != "empty":
		return fmt.Sprintf("%s has files on %s. Choose another host.", row.DataDir, host)
	case p.req.Mode != ModeFull && dir.Kind != "data":
		return fmt.Sprintf("its data directory %s is lost. Only a full recovery can bring it back.", row.DataDir)
	}
	return ""
}

func (p *plan) rebalance(ctx context.Context) error {
	var down, behind int
	for _, seg := range p.layout {
		switch {
		case !isSegment(seg):
			continue
		case seg.down():
			down++
		case seg.Role == "m" && seg.Mode != "s":
			behind++
		}
		if seg.Role == "p" && seg.Preferred == "m" {
			row := SegmentPlan{Segment: seg}
			if peer := p.find(seg.Content, "m"); peer != nil {
				row.Peer = peer.name()
			}
			p.preview.Segments = append(p.preview.Segments, row)
			p.params.Segments = append(p.params.Segments, seg)
		}
	}
	if len(p.preview.Segments) == 0 {
		p.block("Every segment has its preferred role already.")
	}
	if down > 0 {
		p.block(count(down, "segment is down.", "segments are down.") + " Recover first.")
	}
	if behind > 0 {
		p.block(count(behind, "mirror is not in sync yet.", "mirrors are not in sync yet.") + " Wait until they are.")
	}
	hosts := p.hosts(isSegment)
	wanted := map[string][]string{}
	for _, host := range hosts {
		wanted[host] = nil
	}
	for _, problem := range unreachable(p.inspectAll(ctx, p.home, wanted), hosts) {
		p.block(problem)
	}
	sessions, err := p.db.Sessions(ctx)
	if err != nil {
		return err
	}
	p.preview.Sessions = sessions

	n := len(p.preview.Segments)
	if n == 0 {
		return nil
	}
	if n == 1 {
		p.change("Stop 1 primary that prefers to be a mirror. The preferred primary takes over.")
	} else {
		p.change(fmt.Sprintf("Stop %d primaries that prefer to be mirrors. The preferred primaries take over.", n))
	}
	p.change("Bring the stopped segments back as mirrors.")
	p.warn("Queries and open transactions that use these segments fail, and temporary tables are lost. Most queries use all segments. Clients stay connected.")
	p.warn("New queries can fail for some seconds, until the other segments have taken over.")
	p.spec.Title = "Rebalance " + count(n, "segment", "segments")
	p.spec.Target = strings.Join(p.hosts(func(s Segment) bool { return isSegment(s) && s.Role == "p" && s.Preferred == "m" }), ", ")
	p.spec.Steps = []operations.Step{{
		Title: "Give the segments their preferred roles back", Program: "gprecoverseg", Args: []string{"-a", "-r"}, Progress: copyProgress,
		NoCancel: "A rebalance cannot be stopped: segments that are switching would stay down.",
	}}
	return nil
}

const standbyNoCancel = "gpinitstandby cannot be stopped: it would leave a half-made standby."

func (p *plan) startStandby(ctx context.Context) error {
	standby := p.find(-1, "m")
	if standby == nil {
		return operations.InvalidError("The cluster has no standby coordinator. Create one.")
	}
	streams, err := p.db.Streams(ctx)
	if err != nil {
		return err
	}
	if streams[-1].running() {
		p.block("The standby coordinator runs and receives changes already.")
	}
	report := p.inspectAll(ctx, p.home, map[string][]string{standby.Host: {standby.DataDir}})[standby.Host]
	switch {
	case report.Error != "":
		p.block(fmt.Sprintf("%s does not answer over SSH: %s. Repair the host, or create the standby on another one.", standby.Host, report.Error))
	case report.Directories[standby.DataDir].Kind != "data":
		p.block(fmt.Sprintf("The data directory %s is lost on %s. Create the standby again.", standby.DataDir, standby.Host))
	}
	p.change("Start the standby coordinator on " + standby.Host + ". It fetches what it missed from the coordinator.")
	p.spec.Title, p.spec.Target = "Start the standby coordinator", standby.Host
	p.spec.Steps = []operations.Step{{Title: "Start the standby", Program: "gpinitstandby", Args: []string{"-a", "-n"}, NoCancel: standbyNoCancel}}
	p.params.Host, p.params.Port = standby.Host, standby.Port
	return nil
}

func (p *plan) createStandby(ctx context.Context) error {
	host, port, dir := p.req.StandbyHost, p.req.StandbyPort, p.req.StandbyDataDir
	if err := checkHost(host); err != nil {
		return err
	}
	if port < 1024 || port > 65535 {
		return operations.InvalidError("The port must be between 1024 and 65535.")
	}
	if !safeDir.MatchString(dir) || path.Clean(dir) != dir {
		return operations.InvalidError("The data directory must be an absolute path with only letters, digits, dots, dashes and underscores.")
	}
	coordinator, old := p.find(-1, "p"), p.find(-1, "m")
	if coordinator == nil {
		return operations.InvalidError("gp_segment_configuration has no coordinator.")
	}
	sameDir := old != nil && old.Host == host && old.DataDir == dir
	for _, seg := range p.layout {
		if seg.Host != host {
			continue
		}
		if seg.Port == port && (old == nil || seg.DBID != old.DBID) {
			p.block(fmt.Sprintf("Port %d on %s is used by the cluster already.", port, host))
		}
		// The directory of the old standby is deleted, with everything in it.
		if strings.HasPrefix(dir, path.Clean(seg.DataDir)+"/") {
			p.block(fmt.Sprintf("%s is inside the data directory %s. Choose a directory outside.", dir, seg.DataDir))
		}
	}

	// gpinitstandby refuses to run when a host does not answer. Say it before
	// the old standby is gone.
	wanted := map[string][]string{}
	needed := p.hosts(isSegment)
	for _, name := range needed {
		wanted[name] = nil
	}
	wanted[coordinator.Host] = append(wanted[coordinator.Host], coordinator.DataDir)
	wanted[host] = append(wanted[host], dir)
	if old != nil && old.Host != host {
		wanted[old.Host] = append(wanted[old.Host], old.DataDir)
	}
	reports := p.inspectAll(ctx, p.home, wanted)
	for _, name := range []string{coordinator.Host, host} {
		if !slices.Contains(needed, name) {
			needed = append(needed, name)
		}
	}
	for _, problem := range unreachable(reports, needed) {
		p.block(problem)
	}
	if target := reports[host]; target.Error == "" {
		info := target.Directories[dir]
		switch {
		case !target.Software:
			p.block(fmt.Sprintf("%s has no database software in %s.", host, p.home))
		case info.Kind != "missing" && !sameDir:
			p.block(fmt.Sprintf("%s exists on %s already. gpinitstandby needs a directory that does not exist.", dir, host))
		case info.Kind == "missing" && info.Parent != path.Dir(dir):
			p.block(fmt.Sprintf("%s does not exist on %s. Create it first.", path.Dir(dir), host))
		case !info.Writable:
			p.block(fmt.Sprintf("%s on %s cannot be written.", info.Parent, host))
		}
		if size := reports[coordinator.Host].Directories[coordinator.DataDir].Used; size >= 0 && info.Used >= 0 {
			disk := space{}
			disk.add(host, info, size)
			for _, problem := range disk.problems() {
				p.block(problem)
			}
		}
	}
	if host == coordinator.Host {
		p.warn("The standby would be on the host of the coordinator. It does not help when that host is lost.")
	}

	p.spec.Title, p.spec.Target = "Create the standby coordinator", host
	if old != nil {
		p.spec.Title = "Create the standby coordinator again"
		p.preview.Confirm = old.Host
		lost := reports[old.Host].Error != ""
		remove := operations.Step{
			Title: "Remove the old standby", Program: "gpinitstandby", Args: []string{"-a", "-r"}, NoCancel: standbyNoCancel,
			// It takes the standby out of the catalog and then fails to stop it.
			ContinueOnError: lost,
		}
		p.spec.Steps = append(p.spec.Steps, remove)
		if lost {
			p.change(fmt.Sprintf("Take the old standby on %s out of the cluster.", old.Host))
			p.warn(fmt.Sprintf("%s does not answer, so its server and its data directory %s stay there. Stop the server and remove the directory when the host is back. "+
				"The first step reports an error because of that.", old.Host, old.DataDir))
		} else {
			p.change(fmt.Sprintf("Stop the old standby on %s and delete its data directory %s.", old.Host, old.DataDir))
		}
		p.warn("There is no standby until the new one is ready.")
	}
	p.change(fmt.Sprintf("Copy the coordinator to %s on %s and start it as the standby on port %d.", dir, host, port))
	p.change("Add rules for the standby to pg_hba.conf, on the coordinator and on the segments if they need them.")
	p.spec.Steps = append(p.spec.Steps, operations.Step{
		Title: "Create the standby", Program: "gpinitstandby", Args: []string{"-a", "-s", host, "-S", dir, "-P", strconv.Itoa(port)}, NoCancel: standbyNoCancel,
	})
	p.params.Host, p.params.Port = host, port
	return nil
}
