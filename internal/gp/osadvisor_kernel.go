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

// Kernel parameter checks: shared memory, overcommit, memory reserves,
// dirty pages, port range, IP fragments and socket buffers.

package gp

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

func osSharedMemoryCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	var firstTargetable *osAdvisorHost
	var firstShmall, firstShmmax uint64
	for _, host := range hosts {
		pageSize, okPage := osUint(host, "page_size")
		shmall, okSmall := osUint(host, "kernel.shmall")
		shmmax, okMax := osUint(host, "kernel.shmmax")
		shmmni, okMni := osInt(host, "kernel.shmmni")
		if host.MemoryTotalBytes == 0 || !okPage || pageSize == 0 || !okSmall || !okMax || !okMni {
			unknown++
			details = append(details, ConfigAdvisorDetail{Label: host.Hostname, Value: "RAM, page size or shared memory limits unavailable"})
			continue
		}
		physPages := host.MemoryTotalBytes / pageSize
		targetShmall := physPages / 2
		targetShmmax := targetShmall * pageSize
		ok := shmall >= targetShmall && shmmax >= targetShmmax && shmmni >= 4096
		if !ok {
			failed++
		}
		if firstTargetable == nil {
			firstTargetable = host
			firstShmall, firstShmmax = targetShmall, targetShmmax
		}
		details = append(details, ConfigAdvisorDetail{
			Label: host.Hostname,
			Value: fmt.Sprintf("shmall=%s (target ≥ %d), shmmax=%s (target ≥ %d), shmmni=%s",
				osText(host, "kernel.shmall"), targetShmall, osText(host, "kernel.shmmax"), targetShmmax, osText(host, "kernel.shmmni")),
		})
	}
	check := ConfigAdvisorCheck{
		ID: "os.shared_memory", Setting: "kernel.shmall, kernel.shmmax, kernel.shmmni",
		Title: "Shared memory limits", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts below target", failed, len(hosts)),
		Recommended: "shmall = _PHYS_PAGES / 2; shmmax = shmall × PAGE_SIZE; shmmni = 4096",
		Reason:      "Shared memory limits are derived from each host's physical pages and page size.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if check.Severity == "ok" {
		check.Current = fmt.Sprintf("%d/%d hosts at or above target", len(hosts), len(hosts))
	} else if firstTargetable != nil {
		check.Fix = fmt.Sprintf("kernel.shmall = %d\nkernel.shmmax = %d\nkernel.shmmni = 4096\nsysctl -p", firstShmall, firstShmmax)
	}
	return check
}

func osOvercommitCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	var firstFix []string
	for _, host := range hosts {
		mode, okMode := osInt(host, "vm.overcommit_memory")
		ratio, okRatio := osInt(host, "vm.overcommit_ratio")
		if host.MemoryTotalBytes == 0 || !okMode || !okRatio {
			unknown++
			continue
		}
		ramGB := float64(host.MemoryTotalBytes) / (1024 * 1024 * 1024)
		swapGB := float64(host.SwapTotalBytes) / (1024 * 1024 * 1024)
		gpVmemGB := ((swapGB + ramGB) - (7.5 + 0.05*ramGB)) / 1.7
		if ramGB >= 256 {
			gpVmemGB = ((swapGB + ramGB) - (7.5 + 0.05*ramGB)) / 1.17
		}
		if gpVmemGB < 0 {
			gpVmemGB = 0
		}
		recommendedRatio := int64(math.Round((ramGB - 0.026*gpVmemGB) / ramGB * 100))
		ok := mode == 2 && absInt64(ratio-recommendedRatio) <= 2
		if !ok {
			failed++
		}
		if !ok && len(firstFix) == 0 {
			firstFix = []string{"vm.overcommit_memory = 2", fmt.Sprintf("vm.overcommit_ratio = %d", recommendedRatio)}
		}
		details = append(details, ConfigAdvisorDetail{
			Label: host.Hostname,
			Value: fmt.Sprintf("memory=%s (target 2), ratio=%s (target ≈ %d)", osText(host, "vm.overcommit_memory"), osText(host, "vm.overcommit_ratio"), recommendedRatio),
		})
	}
	check := ConfigAdvisorCheck{
		ID: "os.overcommit", Setting: "vm.overcommit_memory, vm.overcommit_ratio",
		Title: "Virtual memory overcommit", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts differ from the memory formula", failed, len(hosts)),
		Recommended: "vm.overcommit_memory = 2; vm.overcommit_ratio = round((RAM − 0.026 × gp_vmem) / RAM × 100)",
		Reason:      "Overcommit ratio is calculated from host RAM, swap and the Cloudberry memory formula.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if len(firstFix) > 0 {
		check.Fix = strings.Join(firstFix, "\n") + "\nsysctl -p"
	}
	return check
}

func osMinFreeCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	var firstFix string
	for _, host := range hosts {
		current, okCurrent := osInt(host, "vm.min_free_kbytes")
		if host.MemoryTotalBytes == 0 || !okCurrent {
			unknown++
			continue
		}
		totalKB := float64(host.MemoryTotalBytes) / 1024
		low := int64(totalKB * 0.03)
		high := int64(totalKB * 0.05)
		if current < low || current > high {
			failed++
			if firstFix == "" {
				firstFix = fmt.Sprintf("vm.min_free_kbytes = %d", low)
			}
		}
		details = append(details, ConfigAdvisorDetail{
			Label: host.Hostname,
			Value: fmt.Sprintf("%s kB (target %d–%d kB)", osText(host, "vm.min_free_kbytes"), low, high),
		})
	}
	check := ConfigAdvisorCheck{
		ID: "os.min_free_kbytes", Setting: "vm.min_free_kbytes",
		Title: "Minimum free memory", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts outside 3–5%% of RAM", failed, len(hosts)),
		Recommended: "3% of host RAM (never above 5%)",
		Reason:      "Reserve enough memory for network and storage drivers without exceeding the safe 5% ceiling.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if firstFix != "" {
		check.Fix = firstFix + "\nsysctl -p"
	}
	return check
}

func osDirtyPageCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		bgRatio, ok1 := osInt(host, "vm.dirty_background_ratio")
		ratio, ok2 := osInt(host, "vm.dirty_ratio")
		bgBytes, ok3 := osInt(host, "vm.dirty_background_bytes")
		bytes, ok4 := osInt(host, "vm.dirty_bytes")
		if host.MemoryTotalBytes == 0 || !ok1 || !ok2 || !ok3 || !ok4 {
			unknown++
			continue
		}
		ramGB := float64(host.MemoryTotalBytes) / (1024 * 1024 * 1024)
		ok := false
		if ramGB <= 64 {
			ok = bgRatio == 3 && ratio == 10 && bgBytes == 0 && bytes == 0
		} else {
			ok = bgRatio == 0 && ratio == 0 && bgBytes == 1610612736 && bytes == 4294967296
		}
		if !ok {
			failed++
		}
		details = append(details, ConfigAdvisorDetail{
			Label: host.Hostname,
			Value: fmt.Sprintf("ratio %s/%s, bytes %s/%s", osText(host, "vm.dirty_background_ratio"), osText(host, "vm.dirty_ratio"), osText(host, "vm.dirty_background_bytes"), osText(host, "vm.dirty_bytes")),
		})
	}
	check := ConfigAdvisorCheck{
		ID: "os.dirty_pages", Setting: "vm.dirty_*",
		Title: "Dirty page writeback", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts use the wrong profile", failed, len(hosts)),
		Recommended: "≤64GB RAM: dirty_background_ratio=3, dirty_ratio=10, byte limits=0; >64GB RAM: ratios=0, bytes 1.5GB/4GB",
		Reason:      "Cloudberry uses different dirty page profiles for hosts above and below 64GB of RAM.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "Hosts ≤64GB RAM: vm.dirty_background_ratio = 3; vm.dirty_ratio = 10; remove byte limits.\n" +
			"Hosts >64GB RAM: vm.dirty_background_ratio = 0; vm.dirty_ratio = 0; vm.dirty_background_bytes = 1610612736; vm.dirty_bytes = 4294967296.\n" +
			"Then run sysctl -p."
	}
	return check
}

func osPortRangeCheck(hosts []*osAdvisorHost, ports []int) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		fields := strings.Fields(host.Values["net.ipv4.ip_local_port_range"])
		if len(fields) != 2 {
			unknown++
			continue
		}
		low, errLow := strconv.Atoi(fields[0])
		high, errHigh := strconv.Atoi(fields[1])
		if errLow != nil || errHigh != nil {
			unknown++
			continue
		}
		conflicts := make([]string, 0)
		for _, port := range ports {
			if port >= low && port <= high {
				conflicts = append(conflicts, strconv.Itoa(port))
			}
		}
		ok := len(conflicts) == 0 && low < high
		if !ok {
			failed++
		}
		value := strings.Join(fields, " ")
		if len(conflicts) > 0 {
			value += fmt.Sprintf(" overlaps cluster ports: %s", strings.Join(conflicts, ", "))
		}
		details = append(details, ConfigAdvisorDetail{Label: host.Hostname, Value: value})
	}
	check := ConfigAdvisorCheck{
		ID: "os.port_range", Setting: "net.ipv4.ip_local_port_range",
		Title: "Ephemeral port range", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts overlap cluster ports", failed, len(hosts)),
		Recommended: "ephemeral range must not include Cloudberry segment/mirror ports",
		Reason:      "Client ephemeral ports must not collide with Cloudberry listener ports.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "Choose net.ipv4.ip_local_port_range values outside the cluster ports shown in the details, then run sysctl -p."
	}
	return check
}

func osIPFragCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		high, okHigh := osInt(host, "net.ipv4.ipfrag_high_thresh")
		low, okLow := osInt(host, "net.ipv4.ipfrag_low_thresh")
		timeout, okTime := osInt(host, "net.ipv4.ipfrag_time")
		if !okHigh || !okLow || !okTime {
			unknown++
			continue
		}
		ok := high >= 41943040 && low >= 31457280 && timeout >= 60 && low < high
		if !ok {
			failed++
		}
		details = append(details, ConfigAdvisorDetail{
			Label: host.Hostname,
			Value: fmt.Sprintf("high=%d low=%d time=%d", high, low, timeout),
		})
	}
	check := ConfigAdvisorCheck{
		ID: "os.ipfrag", Setting: "net.ipv4.ipfrag_*",
		Title: "IP fragment reassembly buffers", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts below baseline", failed, len(hosts)),
		Recommended: "ipfrag_high_thresh ≥ 41943040; ipfrag_low_thresh ≥ 31457280; ipfrag_time ≥ 60",
		Reason:      "Cloudberry UDP interconnect needs IP fragment buffers; consider 512MB high threshold if interconnect errors appear.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "net.ipv4.ipfrag_high_thresh = 41943040\nnet.ipv4.ipfrag_low_thresh = 31457280\nnet.ipv4.ipfrag_time = 60\nsysctl -p"
	}
	return check
}

func osSocketBufferCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	failed, unknown := 0, 0
	details := make([]ConfigAdvisorDetail, 0, len(hosts))
	for _, host := range hosts {
		rmem, okR := osInt(host, "net.core.rmem_max")
		wmem, okW := osInt(host, "net.core.wmem_max")
		if !okR || !okW {
			unknown++
			continue
		}
		ok := rmem >= 2097152 && wmem >= 2097152
		if !ok {
			failed++
		}
		details = append(details, ConfigAdvisorDetail{Label: host.Hostname, Value: fmt.Sprintf("rmem_max=%d wmem_max=%d", rmem, wmem)})
	}
	check := ConfigAdvisorCheck{
		ID: "os.socket_buffers", Setting: "net.core.rmem_max, net.core.wmem_max",
		Title: "Network socket buffer limits", Severity: osSeverityFromCounts(failed, unknown, len(hosts)),
		Current:     fmt.Sprintf("%d/%d hosts below 2 MB", failed, len(hosts)),
		Recommended: "net.core.rmem_max = 2097152; net.core.wmem_max = 2097152",
		Reason:      "Larger socket buffers support Cloudberry interconnect traffic.",
		DocURL:      osAdvisorDocsURL, Details: details,
	}
	if failed > 0 {
		check.Fix = "net.core.rmem_max = 2097152\nnet.core.wmem_max = 2097152\nsysctl -p"
	}
	return check
}
