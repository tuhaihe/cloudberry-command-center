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
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hostReport is what a host says about some directories.
type hostReport struct {
	// Error says why the host does not answer.
	Error string
	// Software is set when the host has the same version directory.
	Software    bool
	Directories map[string]directory
}

type directory struct {
	// Kind is "missing", "empty", "data" (a data directory) or "other".
	Kind string
	// Parent is the nearest directory above that exists.
	Parent   string
	Writable bool
	// Filesystem names the one that the directory is on.
	Filesystem string
	Free       int64
	// Used is the size of the directory, -1 when it takes too long to count.
	Used int64
}

// inspectScript gets GPHOME and the directories on its input, one per line, so
// that no name is ever a part of a command. A login message does not matter,
// because only lines that start with "cc." count.
const inspectScript = `
IFS= read -r home
if [ -x "$home/bin/postgres" ]; then echo "cc.software"; fi
while IFS= read -r dir; do
	kind=missing used=0
	if [ -f "$dir/global/pg_control" ]; then kind=data
	elif [ -d "$dir" ] && [ -z "$(ls -A "$dir" 2>/dev/null)" ]; then kind=empty
	elif [ -e "$dir" ]; then kind=other
	fi
	parent=$dir
	while [ ! -d "$parent" ]; do parent=$(dirname "$parent"); done
	if [ "$parent" = "$dir" ]; then used=$(timeout 10 du -sk "$dir" 2>/dev/null | cut -f1); fi
	if [ -w "$parent" ]; then writable=yes; else writable=no; fi
	printf "cc.dir\t%s\t%s\t%s\t%s\t%s\t%s\n" "$dir" "$kind" "$parent" "$writable" "$(df -Pk "$parent" | awk "NR==2 {print \$1 \"\t\" \$4}")" "${used:--1}"
done`

// inspect asks one host over SSH, like the utilities do.
func inspect(ctx context.Context, host, home string, directories []string) hostReport {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5", "--",
		host, "bash -c '"+inspectScript+"'")
	cmd.Stdin = strings.NewReader(strings.Join(append([]string{home}, directories...), "\n") + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			lines := strings.Split(text, "\n")
			err = errors.New(lines[len(lines)-1])
		}
		return hostReport{Error: err.Error()}
	}
	return parseReport(stdout.String())
}

func parseReport(output string) hostReport {
	report := hostReport{Directories: map[string]directory{}}
	for line := range strings.Lines(output) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		switch {
		case fields[0] == "cc.software":
			report.Software = true
		case fields[0] == "cc.dir" && len(fields) == 8:
			free, _ := strconv.ParseInt(fields[6], 10, 64)
			used, err := strconv.ParseInt(fields[7], 10, 64)
			if err != nil || used < 0 {
				used = -1
			} else {
				used <<= 10
			}
			report.Directories[fields[1]] = directory{
				Kind: fields[2], Parent: fields[3], Writable: fields[4] == "yes", Filesystem: fields[5], Free: free << 10, Used: used,
			}
		}
	}
	return report
}

// inspectAll asks several hosts at the same time.
func (s *Service) inspectAll(ctx context.Context, home string, wanted map[string][]string) map[string]hostReport {
	reports := make(map[string]hostReport, len(wanted))
	slots := make(chan struct{}, 16)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for host, directories := range wanted {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			report := s.inspect(ctx, host, home, directories)
			mu.Lock()
			defer mu.Unlock()
			reports[host] = report
		})
	}
	wg.Wait()
	return reports
}

// space adds up what is needed on each filesystem of the hosts.
type space map[string]*filesystem

type filesystem struct{ needed, free int64 }

func (s space) add(host string, dir directory, size int64) {
	key := fmt.Sprintf("%s (%s)", host, dir.Filesystem)
	if s[key] == nil {
		s[key] = &filesystem{free: dir.Free}
	}
	s[key].needed += max(0, size-dir.Used)
}

// problems names the filesystems that are too small.
func (s space) problems() []string {
	var problems []string
	for _, key := range slices.Sorted(maps.Keys(s)) {
		if fs := s[key]; fs.needed > fs.free {
			problems = append(problems, fmt.Sprintf("Not enough space on %s: about %s is needed, %s is free.", key, bytesText(fs.needed), bytesText(fs.free)))
		}
	}
	return problems
}

func bytesText(n int64) string {
	value, unit := float64(n), 0
	for units := len(units) - 1; value >= 1024 && unit < units; unit++ {
		value /= 1024
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

var units = []string{"B", "KB", "MB", "GB", "TB", "PB"}
