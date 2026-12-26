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

package resize

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/cloudberry-command-center/internal/hostprobe"
)

//go:embed scripts/host.sh
var hostScript string

const hostTime = 40 * time.Second

// runScript runs a script for bash on a host, like the utilities do: with the
// keys of the user Command Center runs as, and without asking for anything.
type runScript func(ctx context.Context, host, script string) (string, error)

func runOverSSH(ctx context.Context, host, script string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, hostTime)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "--", host, "bash -s")
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(script), &stdout, &stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errors.New("it did not answer in time")
		}
		if lines := strings.Split(strings.TrimSpace(stderr.String()), "\n"); lines[len(lines)-1] != "" {
			return "", errors.New(lines[len(lines)-1])
		}
		return "", err
	}
	return stdout.String(), nil
}

// hostFacts is what the scripts found on a host.
type hostFacts struct {
	*hostprobe.Facts
	Version      string
	Files        []string // libraries and control files of extensions
	NoTools      []string
	UnknownHosts []string
	Reaches      bool // the coordinator
	NoLocales    []string
	Settings     map[string]string
	Agent        bool
	Home         string
	ReadOnly     []string
	// FileSystems are those of the asked directories and of Home.
	FileSystems map[string]fileSystem
	DataKB      int64
}

type fileSystem struct {
	Mount  string
	FreeKB int64
}

func parseHost(text string) (*hostFacts, error) {
	facts, err := hostprobe.Parse(text)
	if err != nil {
		return nil, err
	}
	f := &hostFacts{Facts: facts, Settings: map[string]string{}, FileSystems: map[string]fileSystem{}}
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "cc.x_")), "=")
		if !ok || !strings.HasPrefix(line, "cc.x_") {
			continue
		}
		parts := strings.Split(value, "|")
		switch key {
		case "version":
			f.Version = value
		case "files":
			f.Files = strings.Fields(value)
		case "no_tool":
			f.NoTools = append(f.NoTools, value)
		case "unknown_host":
			f.UnknownHosts = append(f.UnknownHosts, value)
		case "reaches":
			f.Reaches = true
		case "no_locale":
			f.NoLocales = append(f.NoLocales, value)
		case "setting":
			if len(parts) == 2 {
				f.Settings[parts[0]] = parts[1]
			}
		case "agent":
			f.Agent = true
		case "home":
			f.Home = value
		case "read_only":
			f.ReadOnly = append(f.ReadOnly, value)
		case "fs":
			if len(parts) == 3 {
				free, _ := strconv.ParseInt(parts[2], 10, 64)
				f.FileSystems[parts[0]] = fileSystem{parts[1], free}
			}
		case "data_kb":
			f.DataKB, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	return f, nil
}

// probeHosts reads the state of the hosts. dirs are the directories to look at.
// Hosts that do not answer are in the second map.
func (s *Service) probeHosts(ctx context.Context, c *cluster, hosts []string, dirs map[string][]string) (map[string]*hostFacts, map[string]string) {
	coordinator := c.coordinator()
	names := slices.Clone(hosts)
	for _, segment := range c.Segments {
		names = append(names, segment.Address)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	facts, failed := map[string]*hostFacts{}, map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	for _, host := range hosts {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			data := ""
			if host == coordinator.Hostname {
				data = coordinator.DataDir
			}
			script := ""
			for _, v := range [][2]string{
				{"GPHOME", strings.TrimSuffix(c.BinDir, "/bin")}, {"NAMES", strings.Join(names, " ")},
				{"COORDINATOR", fmt.Sprintf("%s %d", coordinator.Address, coordinator.Port)},
				{"LOCALES", strings.Join(c.Locales, " ")}, {"DIRS", strings.Join(dirs[host], " ")}, {"DATA", data},
			} {
				script += v[0] + "='" + strings.ReplaceAll(v[1], "'", `'\''`) + "'\n"
			}
			start := time.Now()
			text, err := s.run(ctx, host, script+hostScript+hostprobe.Script(dirs[host]))
			var found *hostFacts
			if err == nil {
				found, err = parseHost(text)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed[host] = err.Error()
				return
			}
			found.ClockOffset -= float64(start.UnixMilli()) / 1000
			facts[host] = found
		})
	}
	wg.Wait()
	return facts, failed
}

// Finding is one result of the checks. An error blocks the start.
type Finding struct {
	Level string   `json:"level"` // "error" or "warning"
	Hosts []string `json:"hosts"`
	Text  string   `json:"text"`
	Fix   string   `json:"fix"`
}

// findings collects the results of the checks. The same problem on several hosts
// is one finding.
type findings []Finding

func (f *findings) add(level, host, text, fix string) {
	for i := range *f {
		if one := &(*f)[i]; one.Level == level && one.Text == text {
			one.Hosts = append(one.Hosts, host)
			return
		}
	}
	*f = append(*f, Finding{Level: level, Hosts: []string{host}, Text: text, Fix: fix})
}

func (f findings) errors() bool {
	return slices.ContainsFunc(f, func(one Finding) bool { return one.Level == "error" })
}

func (f *findings) unreachable(failed map[string]string, owner string) {
	for _, host := range slices.Sorted(maps.Keys(failed)) {
		f.add("error", host, "Command Center cannot sign in: "+failed[host],
			fmt.Sprintf("SSH as %s must work from the coordinator host without a password.", owner))
	}
}

const (
	maxClockOffset = 5 // seconds
	maxNames       = 8
)

// checkNewHost compares a new host with the coordinator and with a present
// segment host.
func checkNewHost(host string, facts map[string]*hostFacts, coordinator, present string, out *findings) {
	f, first := facts[host], facts[coordinator]
	fail := func(text, fix string) { out.add("error", host, text, fix) }
	warn := func(text, fix string) { out.add("warning", host, text, fix) }
	for _, other := range slices.Sorted(maps.Keys(facts)) {
		if other != host && facts[other].Machine == f.Machine && facts[other].Hostname == f.Hostname {
			fail("This is the same machine as "+other+".", "Remove one of the two names.")
		}
	}
	if short, _, _ := strings.Cut(f.Hostname, "."); !strings.EqualFold(short, strings.Split(host, ".")[0]) {
		warn(fmt.Sprintf("The host calls itself %s.", f.Hostname), "Use the name that the hostname command shows, as for the other hosts.")
	}
	if first != nil && (f.Release() != first.Release() || f.Arch != first.Arch) {
		fail(fmt.Sprintf("Runs %s on %s, but the coordinator runs %s on %s.", f.Release(), f.Arch, first.Release(), first.Arch),
			"All hosts need the same system and architecture.")
	}
	switch {
	case f.Version == "":
		fail("Cloudberry is not installed in the same directory as on the coordinator.",
			"Install the same package.")
	case first != nil && f.Version != first.Version:
		fail(fmt.Sprintf("Has %s, but the coordinator has %s.", f.Version, first.Version), "Install the same version.")
	case first != nil:
		var missing []string
		for _, name := range first.Files {
			if !slices.Contains(f.Files, name) {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			text := strings.Join(missing[:min(len(missing), maxNames)], ", ")
			if len(missing) > maxNames {
				text += fmt.Sprintf(" and %d more", len(missing)-maxNames)
			}
			fail("Misses files of extensions or libraries: "+text+".", "Install the same extensions as on the coordinator.")
		}
	}
	if len(f.NoTools) > 0 {
		fail("Misses commands: "+strings.Join(f.NoTools, ", ")+".", "Install them first.")
	}
	if len(f.UnknownHosts) > 0 {
		fail("Does not know these hosts: "+some(f.UnknownHosts)+".", "Add them to /etc/hosts or DNS.")
	}
	if !f.Reaches {
		fail("Cannot reach the port of the coordinator.", "Check the network and the firewall.")
	}
	if len(f.NoLocales) > 0 {
		fail("Misses locales of the databases: "+strings.Join(f.NoLocales, ", ")+".", "Install the language packs.")
	}
	if math.Abs(f.ClockOffset) > maxClockOffset {
		warn("The clock differs from the one of the coordinator by more than 5 seconds.", "Turn time synchronization on.")
	}
	if f.Firewall != "" {
		warn(f.Firewall+" is active.", "It must let the hosts of the cluster reach each other on all ports.")
	}
	if f.Postgres > 0 {
		warn("Runs another PostgreSQL or Cloudberry server.", "They will share memory, which can make queries fail.")
	}
	if !f.Agent {
		warn("The Command Center agent does not run.",
			"The cluster works without it, but this host will have no metrics. Install the agent with the configuration of another segment host.")
	}
	if old := facts[present]; old != nil {
		var different []string
		for _, name := range slices.Sorted(maps.Keys(old.Settings)) {
			if old.Settings[name] != f.Settings[name] {
				different = append(different, fmt.Sprintf("%s is %s instead of %s", name, f.Settings[name], old.Settings[name]))
			}
		}
		if len(different) > 0 {
			warn("System settings differ from "+present+": "+strings.Join(different, "; ")+".", "Use the same settings on all segment hosts.")
		}
		if f.CPUs < old.CPUs || float64(f.MemoryKB) < 0.9*float64(old.MemoryKB) {
			warn(fmt.Sprintf("Is smaller than %s: %d CPUs and %.0f GB of memory instead of %d and %.0f GB.", present,
				f.CPUs, float64(f.MemoryKB)/(1<<20), old.CPUs, float64(old.MemoryKB)/(1<<20)), "The slowest host sets the speed of a query.")
		}
	}
}

// checkPlace looks at the directory of a new segment.
func checkPlace(s Segment, f *hostFacts, out *findings) {
	for _, dir := range f.Dirs {
		if dir.Path != s.DataDir {
			continue
		}
		switch dir.State {
		case "used":
			// A rollback would delete it.
			out.add("error", s.Hostname, s.DataDir+" is not empty.",
				"It may be left from segments that were removed. Look at it, and move it away or delete it yourself.")
		case "file":
			out.add("error", s.Hostname, s.DataDir+" is not a directory.", "Choose another directory.")
		}
	}
	if slices.Contains(f.ReadOnly, s.DataDir) {
		out.add("error", s.Hostname, "The directory for "+s.DataDir+" cannot be created.", "Create its parent directory for the owner of the database.")
	}
}

// Space is what an operation needs on one file system.
type Space struct {
	Host  string `json:"host"`
	Mount string `json:"mount"`
	Need  int64  `json:"need"` // bytes
	Free  int64  `json:"free"`
}

type spaces []Space

func (s *spaces) add(host, dir string, need int64, f *hostFacts) {
	if f == nil {
		return
	}
	fs, ok := f.FileSystems[dir]
	if !ok {
		return
	}
	for i := range *s {
		if one := &(*s)[i]; one.Host == host && one.Mount == fs.Mount {
			one.Need += need
			return
		}
	}
	*s = append(*s, Space{Host: host, Mount: fs.Mount, Need: need, Free: fs.FreeKB << 10})
}

func (s spaces) check(out *findings) {
	for _, one := range s {
		if one.Need > one.Free {
			out.add("error", one.Host, fmt.Sprintf("Not enough free space on %s: %s needed, %s free.", one.Mount, size(one.Need), size(one.Free)),
				"Free some space or choose another directory.")
		}
	}
}

func size(bytes int64) string {
	value, unit := float64(bytes), "B"
	for _, next := range []string{"KB", "MB", "GB", "TB", "PB"} {
		if value < 1024 {
			break
		}
		value, unit = value/1024, next
	}
	if value >= 100 || unit == "B" {
		return fmt.Sprintf("%.0f %s", value, unit)
	}
	return fmt.Sprintf("%.1f %s", value, unit)
}
