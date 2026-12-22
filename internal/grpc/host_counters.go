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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/procfs"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

const (
	defaultProcRoot = "/proc"
	defaultSysRoot  = "/sys"

	// The kernel counts block I/O in 512-byte sectors on every device.
	sectorBytes = 512
)

// collectHostCounters fills the cumulative counters of the host. A value that
// cannot be read stays 0, which the coordinator treats as not reported.
func collectHostCounters(procRoot, sysRoot string, cpu procfs.CPUStat, memory hostMemoryInfo, now time.Time) *pb.HostCounters {
	bootID, _ := os.ReadFile(filepath.Join(procRoot, "sys/kernel/random/boot_id"))
	rx, tx := readNetworkBytes(sysRoot)
	read, written := readDiskBytes(sysRoot)
	return &pb.HostCounters{
		BootId:           strings.TrimSpace(string(bootID)),
		SampleUnixMs:     now.UnixMilli(),
		CpuUserSeconds:   cpu.User + cpu.Nice,
		CpuSystemSeconds: cpu.System + cpu.IRQ + cpu.SoftIRQ,
		CpuIowaitSeconds: cpu.Iowait,
		CpuIdleSeconds:   cpu.Idle,
		CpuStealSeconds:  cpu.Steal,
		NetRxBytes:       rx,
		NetTxBytes:       tx,
		DiskReadBytes:    read,
		DiskWriteBytes:   written,
		SwapFreeBytes:    memory.SwapFreeBytes,
		CommittedAsBytes: memory.CommittedBytes,
		CommitLimitBytes: memory.CommitLimitBytes,
	}
}

// readNetworkBytes sums the traffic of the host's interfaces. Interfaces
// without a device behind them (lo, veth, bridges, VLANs) are left out, and an
// interface whose master is counted (a bond member, or the VF paired with a
// Hyper-V interface) is left out because the master already includes it.
func readNetworkBytes(sysRoot string) (rx, tx uint64) {
	root := filepath.Join(sysRoot, "class/net")
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, 0
	}
	counted := func(name string) bool {
		dir := filepath.Join(root, name)
		return pathExists(filepath.Join(dir, "bonding")) || pathExists(filepath.Join(dir, "device"))
	}
	for _, entry := range entries {
		name := entry.Name()
		if !counted(name) {
			continue
		}
		master, linkErr := os.Readlink(filepath.Join(root, name, "master"))
		if linkErr == nil && counted(filepath.Base(master)) {
			continue
		}
		rx += readUintFile(filepath.Join(root, name, "statistics/rx_bytes"))
		tx += readUintFile(filepath.Join(root, name, "statistics/tx_bytes"))
	}
	return rx, tx
}

// readDiskBytes sums the I/O of whole disks. /sys/block has no partitions.
// A device built on others (LVM, md, multipath) has entries in slaves/ and is
// left out because the devices below it already include its I/O.
func readDiskBytes(sysRoot string) (read, written uint64) {
	root := filepath.Join(sysRoot, "block")
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, 0
	}
	for _, entry := range entries {
		name := entry.Name()
		if hasAnyPrefix(name, "loop", "ram", "zram", "sr", "fd") {
			continue
		}
		dir := filepath.Join(root, name)
		if slaves, _ := os.ReadDir(filepath.Join(dir, "slaves")); len(slaves) > 0 {
			continue
		}
		// NVMe multipath hides the per-path devices behind the visible one.
		if readUintFile(filepath.Join(dir, "hidden")) != 0 {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, "stat"))
		if readErr != nil {
			continue
		}
		fields := strings.Fields(string(data))
		if len(fields) < 7 {
			continue
		}
		readSectors, _ := strconv.ParseUint(fields[2], 10, 64)
		writtenSectors, _ := strconv.ParseUint(fields[6], 10, 64)
		read += readSectors * sectorBytes
		written += writtenSectors * sectorBytes
	}
	return read, written
}

func hasAnyPrefix(value string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readUintFile(path string) uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	value, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return value
}
