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
	"testing"
	"time"

	"github.com/prometheus/procfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func addTestInterface(t *testing.T, sys, name, marker, master, rx, tx string) {
	t.Helper()
	dir := filepath.Join(sys, "class/net", name)
	writeTestFile(t, filepath.Join(dir, "statistics/rx_bytes"), rx+"\n")
	writeTestFile(t, filepath.Join(dir, "statistics/tx_bytes"), tx+"\n")
	if marker != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, marker), 0o755))
	}
	if master != "" {
		require.NoError(t, os.Symlink("../"+master, filepath.Join(dir, "master")))
	}
}

func addTestDisk(t *testing.T, sys, name, stat string, slaves ...string) {
	t.Helper()
	dir := filepath.Join(sys, "block", name)
	writeTestFile(t, filepath.Join(dir, "stat"), stat)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "slaves"), 0o755))
	for _, slave := range slaves {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "slaves", slave), 0o755))
	}
}

func TestReadNetworkBytesCountsPhysicalTrafficOnce(t *testing.T) {
	sys := t.TempDir()
	addTestInterface(t, sys, "lo", "", "", "1000000", "1000000")
	addTestInterface(t, sys, "eth0", "device", "bond0", "10", "1")
	addTestInterface(t, sys, "eth1", "device", "bond0", "20", "2")
	addTestInterface(t, sys, "bond0", "bonding", "", "30", "3")
	addTestInterface(t, sys, "bond0.100", "", "", "30", "3")
	addTestInterface(t, sys, "eth2", "device", "br0", "400", "40")
	addTestInterface(t, sys, "br0", "", "", "400", "40")
	addTestInterface(t, sys, "docker0", "", "", "5000", "5000")
	addTestInterface(t, sys, "veth1a2b", "", "docker0", "5000", "5000")
	// Hyper-V accelerated networking: the VF is a member of the synthetic NIC.
	addTestInterface(t, sys, "eth3", "device", "", "7000", "700")
	addTestInterface(t, sys, "enP1s1", "device", "eth3", "7000", "700")

	rx, tx := readNetworkBytes(sys)
	assert.Equal(t, uint64(30+400+7000), rx)
	assert.Equal(t, uint64(3+40+700), tx)
}

func TestReadDiskBytesCountsWholeDisksOnce(t *testing.T) {
	sys := t.TempDir()
	// Fields 3 and 7 are the read and written sectors.
	addTestDisk(t, sys, "sda", "1 0 10 0 1 0 100 0 0 0 0")
	addTestDisk(t, sys, "nvme0n1", "1 0 20 0 1 0 200 0 0 0 0 0 0 0 0 0 0")
	addTestDisk(t, sys, "dm-0", "1 0 30 0 1 0 300 0 0 0 0", "sda", "nvme0n1")
	addTestDisk(t, sys, "md0", "1 0 30 0 1 0 300 0 0 0 0", "sda")
	addTestDisk(t, sys, "loop0", "1 0 999 0 1 0 999 0 0 0 0")
	addTestDisk(t, sys, "ram0", "1 0 999 0 1 0 999 0 0 0 0")
	addTestDisk(t, sys, "nvme0c0n1", "1 0 20 0 1 0 200 0 0 0 0")
	writeTestFile(t, filepath.Join(sys, "block/nvme0c0n1/hidden"), "1\n")

	read, written := readDiskBytes(sys)
	assert.Equal(t, uint64(30*512), read)
	assert.Equal(t, uint64(300*512), written)
}

func TestCollectHostCounters(t *testing.T) {
	proc, sys := t.TempDir(), t.TempDir()
	writeTestFile(t, filepath.Join(proc, "sys/kernel/random/boot_id"), "boot-a\n")
	now := time.UnixMilli(1700000000123)
	memory := parseMemInfo("SwapFree: 5 kB\nCommitted_AS: 6 kB\nCommitLimit: 7 kB\n")

	counters := collectHostCounters(proc, sys, procfs.CPUStat{
		User: 1, Nice: 2, System: 4, IRQ: 8, SoftIRQ: 16, Iowait: 32, Idle: 64, Steal: 128,
	}, memory, now)

	assert.Equal(t, "boot-a", counters.BootId)
	assert.Equal(t, now.UnixMilli(), counters.SampleUnixMs)
	assert.Equal(t, 3.0, counters.CpuUserSeconds)
	assert.Equal(t, 28.0, counters.CpuSystemSeconds)
	assert.Equal(t, 32.0, counters.CpuIowaitSeconds)
	assert.Equal(t, 64.0, counters.CpuIdleSeconds)
	assert.Equal(t, 128.0, counters.CpuStealSeconds)
	assert.Equal(t, uint64(5*1024), counters.SwapFreeBytes)
	assert.Equal(t, uint64(6*1024), counters.CommittedAsBytes)
	assert.Equal(t, uint64(7*1024), counters.CommitLimitBytes)
	// Nothing readable in the empty sys root.
	assert.Zero(t, counters.NetRxBytes)
	assert.Zero(t, counters.DiskReadBytes)
}
