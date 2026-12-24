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

package grpc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

var hostOSProcValues = map[string]string{
	"kernel.shmall":                "/proc/sys/kernel/shmall",
	"kernel.shmmax":                "/proc/sys/kernel/shmmax",
	"kernel.shmmni":                "/proc/sys/kernel/shmmni",
	"vm.overcommit_memory":         "/proc/sys/vm/overcommit_memory",
	"vm.overcommit_ratio":          "/proc/sys/vm/overcommit_ratio",
	"vm.min_free_kbytes":           "/proc/sys/vm/min_free_kbytes",
	"vm.dirty_ratio":               "/proc/sys/vm/dirty_ratio",
	"vm.dirty_background_ratio":    "/proc/sys/vm/dirty_background_ratio",
	"vm.dirty_bytes":               "/proc/sys/vm/dirty_bytes",
	"vm.dirty_background_bytes":    "/proc/sys/vm/dirty_background_bytes",
	"net.ipv4.ip_local_port_range": "/proc/sys/net/ipv4/ip_local_port_range",
	"net.ipv4.ipfrag_high_thresh":  "/proc/sys/net/ipv4/ipfrag_high_thresh",
	"net.ipv4.ipfrag_low_thresh":   "/proc/sys/net/ipv4/ipfrag_low_thresh",
	"net.ipv4.ipfrag_time":         "/proc/sys/net/ipv4/ipfrag_time",
	"net.core.rmem_max":            "/proc/sys/net/core/rmem_max",
	"net.core.wmem_max":            "/proc/sys/net/core/wmem_max",
}

func readOSValue(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.Join(strings.Fields(string(data)), " "), true
}

func parseBracketValue(value string) string {
	start := strings.Index(value, "[")
	end := strings.Index(value, "]")
	if start >= 0 && end > start {
		return strings.TrimSpace(value[start+1 : end])
	}
	return strings.TrimSpace(value)
}

func parseConfigValues(path string) map[string]string {
	result := make(map[string]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return result
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if index := strings.Index(line, "#"); index >= 0 {
			line = strings.TrimSpace(line[:index])
		}
		if index := strings.IndexAny(line, "= \t"); index > 0 {
			key := strings.TrimSpace(line[:index])
			value := strings.TrimSpace(strings.TrimLeft(line[index:], "= \t"))
			if value != "" {
				result[key] = value
			}
		}
	}
	return result
}

// collectHostOSConfig reads kernel, limit and disk settings. It is costly
// (it scans /proc), so GetHostStat caches the result; see hostOSConfigTTL.
func collectHostOSConfig(ctx context.Context) map[string]string {
	values := make(map[string]string)
	for key, path := range hostOSProcValues {
		if value, ok := readOSValue(path); ok {
			values[key] = value
		}
	}
	values["page_size"] = strconv.Itoa(os.Getpagesize())

	if value, ok := readOSValue("/sys/kernel/mm/transparent_hugepage/enabled"); ok {
		values["transparent_hugepage.enabled"] = parseBracketValue(value)
	}

	if value, ok := readOSValue("/sys/fs/selinux/enforce"); ok {
		switch value {
		case "1":
			values["selinux"] = "enforcing"
		case "0":
			values["selinux"] = "permissive"
		}
	} else if selinuxConfig := parseConfigValues("/etc/selinux/config"); selinuxConfig["SELINUX"] != "" {
		values["selinux"] = strings.ToLower(selinuxConfig["SELINUX"])
	}

	logind := parseConfigValues("/etc/systemd/logind.conf")
	if value := logind["RemoveIPC"]; value != "" {
		values["removeipc"] = strings.ToLower(value)
	}
	sshd := parseConfigValues("/etc/ssh/sshd_config")
	if value := sshd["MaxStartups"]; value != "" {
		values["sshd.maxstartups"] = value
	}
	if value := sshd["MaxSessions"]; value != "" {
		values["sshd.maxsessions"] = value
	}
	if _, err := os.Stat("/run/systemd/timesync/synchronized"); err == nil || kernelClockSynchronized() {
		values["ntp.synchronized"] = "true"
	}

	collectPostgresLimitValues(ctx, values)
	collectDiskTuningValues(values)
	return values
}

func collectPostgresLimitValues(ctx context.Context, values map[string]string) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	count := 0
	for i, entry := range entries {
		if i%256 == 0 && ctx.Err() != nil {
			break
		}
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		comm, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != "postgres" {
			continue
		}
		if mergeProcessLimits(entry.Name(), values) {
			count++
		}
	}
	if count > 0 {
		values[gp.PostgresProcessesKey] = strconv.Itoa(count)
	}
}

var processLimitPrefixes = map[string]string{
	"nofile": "Max open files",
	"nproc":  "Max processes",
	"core":   "Max core file size",
}

// mergeProcessLimits lowers the limits in values to those of one process.
func mergeProcessLimits(pid string, values map[string]string) bool {
	data, err := os.ReadFile(filepath.Join("/proc", pid, "limits"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		for key, prefix := range processLimitPrefixes {
			rest, ok := strings.CutPrefix(line, prefix)
			fields := strings.Fields(rest)
			if !ok || len(fields) < 2 {
				continue
			}
			soft, hard := "limits."+key+".soft", "limits."+key+".hard"
			values[soft] = minLimitValue(values[soft], fields[0])
			values[hard] = minLimitValue(values[hard], fields[1])
		}
	}
	return true
}

// CollectLocalHost reads the settings and the memory of this host for a check
// without a running agent. Without a postgres process it takes the limits of
// the calling shell. The own limits are no use: Go raises the open file limit
// when a program starts.
func CollectLocalHost(ctx context.Context) (*storage.HostOSInfo, *storage.HostMemoryInfo, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	memory := readHostMemoryInfo()
	if memory.TotalBytes == 0 {
		return nil, nil, errors.New("cannot read /proc/meminfo; the check needs Linux")
	}
	values := collectHostOSConfig(ctx)
	if values[gp.PostgresProcessesKey] == "" {
		mergeProcessLimits(strconv.Itoa(os.Getppid()), values)
	}
	return &storage.HostOSInfo{Hostname: hostname, Values: values},
		&storage.HostMemoryInfo{
			Hostname:         hostname,
			MemoryTotalBytes: memory.TotalBytes,
			SwapTotalBytes:   memory.SwapTotalBytes,
		}, nil
}

func minLimitValue(existing, candidate string) string {
	if existing == "" {
		return candidate
	}
	if existing == "unlimited" {
		return candidate
	}
	if candidate == "unlimited" {
		return existing
	}
	existingValue, errExisting := strconv.ParseInt(existing, 10, 64)
	candidateValue, errCandidate := strconv.ParseInt(candidate, 10, 64)
	if errExisting != nil || errCandidate != nil {
		return existing
	}
	if candidateValue < existingValue {
		return candidate
	}
	return existing
}

func blockDeviceNames(device string) []string {
	if !strings.HasPrefix(device, "/dev/") {
		return nil
	}
	// /dev/mapper/<name> is a link to the dm-<n> device that /sys lists.
	if resolved, err := filepath.EvalSymlinks(device); err == nil {
		device = resolved
	}
	base := filepath.Base(device)
	names := []string{base}
	if index := strings.LastIndex(base, "p"); index > 0 {
		suffix := base[index+1:]
		if suffix != "" && strings.Trim(suffix, "0123456789") == "" {
			names = append(names, base[:index])
		}
	}
	trimmed := strings.TrimRight(base, "0123456789")
	if trimmed != "" && trimmed != base && !strings.HasSuffix(trimmed, "p") {
		names = append(names, trimmed)
	}
	return names
}

// isNetworkFilesystemType finds mounts that are no local disk but can hold a
// data directory. Without them the directory would seem to be on the parent.
func isNetworkFilesystemType(fsType string) bool {
	switch fsType {
	case "nfs", "nfs4", "cifs", "ceph", "lustre", "gpfs", "glusterfs":
		return true
	}
	return strings.HasPrefix(fsType, "fuse.")
}

func collectDiskTuningValues(values map[string]string) {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return
	}
	for _, mount := range parseHostMounts(string(data)) {
		if !isDiskFilesystemType(mount.FSType) && !isNetworkFilesystemType(mount.FSType) {
			continue
		}
		prefix := "disk." + mount.MountPoint + "."
		values[prefix+"fs_type"] = mount.FSType
		values[prefix+"options"] = mount.Options
		if !strings.HasPrefix(mount.Device, "/dev/") {
			continue
		}
		for _, name := range blockDeviceNames(mount.Device) {
			queuePath := filepath.Join("/sys/class/block", name, "queue")
			scheduler, schedulerOK := readOSValue(filepath.Join(queuePath, "scheduler"))
			readAhead, readAheadOK := readOSValue(filepath.Join(queuePath, "read_ahead_kb"))
			rotational, rotationalOK := readOSValue(filepath.Join(queuePath, "rotational"))
			if !schedulerOK && !readAheadOK && !rotationalOK {
				continue
			}
			if schedulerOK {
				values[prefix+"scheduler"] = parseBracketValue(scheduler)
			}
			if readAheadOK {
				values[prefix+"read_ahead_kb"] = readAhead
			}
			if rotationalOK {
				values[prefix+"rotational"] = rotational
			}
			break
		}
	}
}
