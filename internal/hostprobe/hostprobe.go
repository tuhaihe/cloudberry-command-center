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

// Package hostprobe reads facts about a host with a script that changes nothing
// and does not need root.
package hostprobe

import (
	_ "embed"
	"errors"
	"strconv"
	"strings"
)

//go:embed scripts/probe.sh
var script string

// Dir is the state of a directory that somebody wants to use.
type Dir struct {
	Path  string
	State string // "missing", "empty", "used" or "file"
}

// Facts is what the script found on a host.
type Facts struct {
	OSID        string
	OSVersion   string
	Arch        string
	Hostname    string
	CPUs        int
	MemoryKB    int64
	ClockOffset float64 // the time of the host in seconds; the caller subtracts its own
	Machine     string  // tells two names of one host apart from two hosts
	Ports       []int   // that something listens on
	Firewall    string  // "firewalld", "ufw" or ""
	Postgres    int     // running processes
	Dirs        []Dir
}

// Release is the system without the minor version of the RHEL family, like el9 or
// ubuntu22.04.
func (f *Facts) Release() string {
	switch f.OSID {
	case "rocky", "rhel", "almalinux", "ol", "centos":
		major, _, _ := strings.Cut(f.OSVersion, ".")
		return "el" + major
	}
	return f.OSID + f.OSVersion
}

// Script is for bash. It prints the facts, also those of the directories, which
// must not have spaces in their names.
func Script(dirs []string) string {
	return "DIRS='" + strings.ReplaceAll(strings.Join(dirs, " "), "'", `'\''`) + "'\n" + script
}

// Parse reads the output of Script. It skips other lines, such as a login banner.
func Parse(text string) (*Facts, error) {
	f := &Facts{}
	complete := false
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "cc.")), "=")
		if !ok || !strings.HasPrefix(line, "cc.") {
			continue
		}
		number, _ := strconv.ParseInt(value, 10, 64)
		switch key {
		case "os_id":
			f.OSID = value
		case "os_version":
			f.OSVersion = value
		case "arch":
			f.Arch = value
		case "hostname":
			f.Hostname = value
		case "cpus":
			f.CPUs = int(number)
		case "memory":
			f.MemoryKB = number
		case "time":
			f.ClockOffset, _ = strconv.ParseFloat(value, 64)
		case "machine":
			f.Machine = value
		case "ports":
			for _, field := range strings.Fields(value) {
				if port, err := strconv.Atoi(field); err == nil {
					f.Ports = append(f.Ports, port)
				}
			}
		case "firewall":
			f.Firewall = value
		case "postgres":
			f.Postgres = int(number)
		case "dir":
			if path, state, found := strings.Cut(value, "|"); found {
				f.Dirs = append(f.Dirs, Dir{Path: path, State: state})
			}
		case "end":
			complete = true
		}
	}
	if !complete || f.Arch == "" {
		return nil, errors.New("the host sent an incomplete answer")
	}
	return f, nil
}
