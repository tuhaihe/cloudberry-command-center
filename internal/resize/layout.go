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

// Package resize adds segments to a running cluster and removes them, with
// gpexpand and gpshrink.
package resize

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/cloudberry-command-center/internal/operations"
)

// Segment is a row of gp_segment_configuration.
type Segment struct {
	DBID          int    `json:"dbid"`
	Content       int    `json:"content"`
	Role          string `json:"role"`
	PreferredRole string `json:"preferredRole"`
	Mode          string `json:"mode"`
	Status        string `json:"status"`
	Port          int    `json:"port"`
	Hostname      string `json:"hostname"`
	Address       string `json:"address"`
	DataDir       string `json:"datadir"`
}

// line is the segment in an input file of gpexpand and gpshrink.
func (s Segment) line() string {
	return strings.Join([]string{s.Hostname, s.Address, strconv.Itoa(s.Port), s.DataDir,
		strconv.Itoa(s.DBID), strconv.Itoa(s.Content), s.PreferredRole}, "|")
}

func inputFile(segments []Segment) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteString(s.line() + "\n")
	}
	return b.String()
}

// ExpandRequest says which segments to add.
type ExpandRequest struct {
	NewHosts []string `json:"newHosts"`
	// PerNewHost is the number of primaries on each new host.
	PerNewHost int `json:"perNewHost"`
	// PerHost is the number of primaries to add on each present segment host.
	PerHost int `json:"perHost"`
	// Mirroring is "group" or "spread". It means nothing without mirrors.
	Mirroring string `json:"mirroring"`
	// The directories that get the data directories; empty for those in use.
	PrimaryDirs []string `json:"primaryDirs"`
	MirrorDirs  []string `json:"mirrorDirs"`
}

const maxNewPrimaries = 512

var (
	hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	dirName  = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
	segName  = regexp.MustCompile(`^(.*?)\d+$`)
)

// InvalidError says what is wrong with a request.
type InvalidError = operations.InvalidError

func (r *ExpandRequest) check() error {
	seen := map[string]bool{}
	for i, host := range r.NewHosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if !hostName.MatchString(host) {
			return InvalidError(fmt.Sprintf("%q is not a host name", host))
		}
		if seen[host] {
			return InvalidError(host + " is in the list twice")
		}
		seen[host] = true
		r.NewHosts[i] = host
	}
	for _, dir := range slices.Concat(r.PrimaryDirs, r.MirrorDirs) {
		if !dirName.MatchString(dir) || path.Clean(dir) != dir {
			return InvalidError(fmt.Sprintf("%q is not an absolute path of letters, digits, dots, dashes and underscores", dir))
		}
	}
	switch {
	case r.PerHost < 0 || r.PerNewHost < 0:
		return InvalidError("the number of segments cannot be negative")
	case len(r.NewHosts) > 0 && r.PerNewHost == 0:
		return InvalidError("a new host needs at least one segment")
	case r.PerHost == 0 && len(r.NewHosts) == 0:
		return InvalidError("add hosts, or segments on the present hosts")
	case r.Mirroring != "" && r.Mirroring != "group" && r.Mirroring != "spread":
		return InvalidError("mirroring is group or spread")
	case r.PerHost > maxNewPrimaries || r.PerNewHost > maxNewPrimaries || len(r.NewHosts) > maxNewPrimaries:
		return InvalidError(fmt.Sprintf("add at most %d segments at a time", maxNewPrimaries))
	}
	return nil
}

// segmentHosts returns the hosts of the primaries and mirrors in the order of their
// first segment.
func segmentHosts(segments []Segment) []string {
	var hosts []string
	for _, s := range segments {
		if s.Content >= 0 && !slices.Contains(hosts, s.Hostname) {
			hosts = append(hosts, s.Hostname)
		}
	}
	return hosts
}

func primaries(segments []Segment) []Segment { return ofRole(segments, "p") }

func ofRole(segments []Segment, role string) []Segment {
	var found []Segment
	for _, s := range segments {
		if s.Content >= 0 && s.PreferredRole == role {
			found = append(found, s)
		}
	}
	slices.SortFunc(found, func(a, b Segment) int { return a.Content - b.Content })
	return found
}

// dirsOf returns the parents of the data directories of one host.
func dirsOf(segments []Segment) []string {
	if len(segments) == 0 {
		return nil
	}
	var dirs []string
	for _, s := range segments {
		if s.Hostname == segments[0].Hostname {
			dirs = append(dirs, path.Dir(s.DataDir))
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(dirs)))
}

// layout places the new segments. usedPorts are the ports in use on a host in
// addition to those of the cluster.
func layout(current []Segment, r ExpandRequest, usedPorts map[string][]int) ([]Segment, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	oldPrimaries, oldMirrors := primaries(current), ofRole(current, "m")
	if len(oldPrimaries) == 0 {
		return nil, InvalidError("the cluster has no segments")
	}
	oldHosts := segmentHosts(current)
	for _, host := range r.NewHosts {
		if slices.ContainsFunc(current, func(s Segment) bool { return strings.EqualFold(s.Hostname, host) && s.Content >= 0 }) {
			return nil, InvalidError(host + " has segments of this cluster already")
		}
	}
	mirrored := len(oldMirrors) > 0
	if len(r.PrimaryDirs) == 0 {
		r.PrimaryDirs = dirsOf(oldPrimaries)
	}
	if len(r.MirrorDirs) == 0 {
		r.MirrorDirs = dirsOf(oldMirrors)
	}
	prefix := "gpseg"
	if m := segName.FindStringSubmatch(path.Base(oldPrimaries[0].DataDir)); m != nil && m[1] != "" {
		prefix = m[1]
	}

	p := placer{taken: map[string]map[int]bool{}, address: map[string]string{}, dirs: map[string]bool{}}
	for host, ports := range usedPorts {
		for _, port := range ports {
			p.take(host, port)
		}
	}
	dbid, content := 0, 0
	for _, s := range current {
		p.take(s.Hostname, s.Port)
		p.dirs[s.Hostname+"|"+s.DataDir] = true
		if s.Content >= 0 {
			p.address[s.Hostname] = s.Address
		}
		dbid, content = max(dbid, s.DBID), max(content, s.Content)
	}
	primaryBase, mirrorBase := lowestPort(oldPrimaries), lowestPort(oldMirrors)

	if n := len(oldHosts)*r.PerHost + len(r.NewHosts)*r.PerNewHost; n > maxNewPrimaries {
		return nil, InvalidError(fmt.Sprintf("this adds %d segments, add at most %d at a time", n, maxNewPrimaries))
	}
	var added []Segment
	// add places n primaries on each of hosts, and their mirrors on ring.
	add := func(hosts []string, n int, ring []string) error {
		for i, host := range hosts {
			for j := range n {
				content++
				dbid++
				s, err := p.place(host, primaryBase, r.PrimaryDirs[j%len(r.PrimaryDirs)], prefix, content)
				if err != nil {
					return err
				}
				s.DBID, s.Role, s.PreferredRole = dbid, "p", "p"
				added = append(added, s)
				if !mirrored {
					continue
				}
				dbid++
				target := mirrorHost(ring, host, i, j, r.Mirroring == "spread")
				if s, err = p.place(target, mirrorBase, r.MirrorDirs[j%len(r.MirrorDirs)], prefix, content); err != nil {
					return err
				}
				s.DBID, s.Role, s.PreferredRole = dbid, "m", "m"
				added = append(added, s)
			}
		}
		return nil
	}
	if mirrored && r.Mirroring == "spread" {
		for _, set := range []struct{ hosts, segments int }{{len(oldHosts), r.PerHost}, {len(r.NewHosts), r.PerNewHost}} {
			if set.hosts > 1 && set.segments >= set.hosts {
				return nil, InvalidError(fmt.Sprintf("spread mirroring of %d segments per host needs more than %d hosts", set.segments, set.segments))
			}
		}
	}
	if err := add(oldHosts, r.PerHost, oldHosts); err != nil {
		return nil, err
	}
	ring := r.NewHosts
	if len(ring) == 1 {
		ring = oldHosts // a host must not mirror itself
	}
	if err := add(r.NewHosts, r.PerNewHost, ring); err != nil {
		return nil, err
	}
	return added, nil
}

// mirrorHost chooses the host of the mirror of segment j of host i.
func mirrorHost(ring []string, host string, i, j int, spread bool) string {
	if !slices.Contains(ring, host) { // one new host
		if !spread {
			return ring[0]
		}
		return ring[j%len(ring)]
	}
	if len(ring) == 1 {
		return host
	}
	if !spread {
		return ring[(i+1)%len(ring)]
	}
	return ring[(i+1+j%(len(ring)-1))%len(ring)]
}

func lowestPort(segments []Segment) int {
	port := 0
	for _, s := range segments {
		if port == 0 || s.Port < port {
			port = s.Port
		}
	}
	return port
}

type placer struct {
	taken   map[string]map[int]bool
	address map[string]string
	dirs    map[string]bool
}

func (p placer) take(host string, port int) {
	if p.taken[host] == nil {
		p.taken[host] = map[int]bool{}
	}
	p.taken[host][port] = true
}

func (p placer) place(host string, port int, dir, prefix string, content int) (Segment, error) {
	for p.taken[host][port] {
		port++
	}
	if port > 65535 {
		return Segment{}, InvalidError("no port is free on " + host)
	}
	p.take(host, port)
	dataDir := path.Join(dir, prefix+strconv.Itoa(content))
	if p.dirs[host+"|"+dataDir] {
		return Segment{}, InvalidError(fmt.Sprintf("%s would be used twice on %s; use other directories for the mirrors", dataDir, host))
	}
	p.dirs[host+"|"+dataDir] = true
	return Segment{Content: content, Mode: "s", Status: "u", Port: port, Hostname: host,
		Address: cmp.Or(p.address[host], host), DataDir: dataDir}, nil
}

// lastSegments returns the primaries and mirrors that go when only target
// primaries stay. gpshrink can remove only those with the highest content.
func lastSegments(current []Segment, target int) []Segment {
	var gone []Segment
	for _, s := range current {
		if s.Content >= target {
			gone = append(gone, s)
		}
	}
	// gpshrink wants each primary before its mirror.
	slices.SortFunc(gone, func(a, b Segment) int {
		return cmp.Or(a.Content-b.Content, strings.Compare(b.PreferredRole, a.PreferredRole))
	})
	return gone
}
