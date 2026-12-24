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

// Data storage checks: filesystem type and mount options, read-ahead and
// I/O scheduler.

package gp

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func osFilesystemCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		mounts := hostDataMounts(host)
		if len(mounts) == 0 {
			unknown++
			continue
		}
		hostOK := true
		values := make([]string, 0, len(mounts))
		for _, mount := range mounts {
			fs := host.Values["disk."+mount+".fs_type"]
			options := host.Values["disk."+mount+".options"]
			opts := splitOptions(options)
			ok := fs == "xfs" && opts["noatime"] && opts["inode64"]
			if !ok {
				hostOK = false
			}
			values = append(values, fmt.Sprintf("%s fs=%s options=%s", mount, fs, options))
		}
		if !hostOK {
			failed++
		}
		details = append(details, ConfigAdvisorDetail{Label: host.Hostname, Value: strings.Join(values, "; ")})
	}
	check := ConfigAdvisorCheck{
		ID: "os.filesystem", Setting: "data directory filesystem",
		Title: "Data directory filesystem", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts not using xfs with noatime,inode64", failed, len(hosts)),
		Recommended: "xfs with noatime and inode64 (rw,nodev,noatime,inode64)",
		Reason:      "XFS is the recommended filesystem for Cloudberry data directories.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "Edit /etc/fstab to use xfs with rw,nodev,noatime,inode64, then remount or reboot."
	}
	return check
}

func hostDataMounts(host *osAdvisorHost) []string {
	mounts := make(map[string]struct{})
	for _, dataDir := range host.DataDirs {
		best := ""
		for key := range host.Values {
			if !strings.HasPrefix(key, "disk.") || !strings.HasSuffix(key, ".fs_type") {
				continue
			}
			mount := strings.TrimSuffix(strings.TrimPrefix(key, "disk."), ".fs_type")
			if dataDir == mount || strings.HasPrefix(dataDir, strings.TrimSuffix(mount, "/")+"/") {
				if len(mount) > len(best) {
					best = mount
				}
			}
		}
		if best != "" {
			mounts[best] = struct{}{}
		}
	}
	result := make([]string, 0, len(mounts))
	for mount := range mounts {
		result = append(result, mount)
	}
	sort.Strings(result)
	return result
}

func splitOptions(options string) map[string]bool {
	result := make(map[string]bool)
	for _, option := range strings.Split(options, ",") {
		result[option] = true
	}
	return result
}

// dataDiskReadAheadKB is "blockdev --setra 16384" from the deployment guide:
// blockdev counts sectors of 512 bytes, /sys counts kB.
const dataDiskReadAheadKB = 16384 / 2

func osReadAheadCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		mounts := hostDataMounts(host)
		if len(mounts) == 0 {
			unknown++
			continue
		}
		hostOK, readable := true, true
		values := make([]string, 0, len(mounts))
		for _, mount := range mounts {
			text := host.Values["disk."+mount+".read_ahead_kb"]
			value, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				readable = false
				values = append(values, mount+" could not be read")
				continue
			}
			if value != dataDiskReadAheadKB {
				hostOK = false
			}
			values = append(values, fmt.Sprintf("%s=%s kB", mount, text))
		}
		if !hostOK {
			failed++
		} else if !readable {
			unknown++
		}
		details = append(details, ConfigAdvisorDetail{Label: host.Hostname, Value: strings.Join(values, "; ")})
	}
	check := ConfigAdvisorCheck{
		ID: "os.disk.read_ahead", Setting: "data disk read-ahead",
		Title: "Data disk read-ahead", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts read-ahead != %d kB", failed, len(hosts), dataDiskReadAheadKB),
		Recommended: "16384 sectors (8192 kB) per data disk",
		Reason:      "Cloudberry recommends a read-ahead of 16384 sectors for block devices containing data directories.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "Review the data-disk device shown in details, then run: blockdev --setra 16384 <devname>"
	}
	return check
}

func osSchedulerCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		mounts := hostDataMounts(host)
		if len(mounts) == 0 {
			unknown++
			continue
		}
		hostOK, readable := true, true
		values := make([]string, 0, len(mounts))
		for _, mount := range mounts {
			scheduler := host.Values["disk."+mount+".scheduler"]
			rotational := host.Values["disk."+mount+".rotational"]
			if scheduler == "" || rotational == "" {
				readable = false
				values = append(values, mount+" could not be read")
				continue
			}
			expected := "mq-deadline"
			if rotational == "0" {
				expected = "none"
			}
			if scheduler != expected {
				hostOK = false
			}
			values = append(values, fmt.Sprintf("%s scheduler=%s rotational=%s (want %s)", mount, scheduler, rotational, expected))
		}
		if !hostOK {
			failed++
		} else if !readable {
			unknown++
		}
		details = append(details, ConfigAdvisorDetail{Label: host.Hostname, Value: strings.Join(values, "; ")})
	}
	check := ConfigAdvisorCheck{
		ID: "os.disk.scheduler", Setting: "data disk I/O scheduler",
		Title: "Data disk I/O scheduler", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts use a non-recommended scheduler", failed, len(hosts)),
		Recommended: "none for NVMe/SSD (rotational=0); mq-deadline for other devices",
		Reason:      "Scheduler policy should match the storage device type.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "Set the scheduler from details, for example: echo mq-deadline > /sys/block/<dev>/queue/scheduler"
	}
	return check
}
