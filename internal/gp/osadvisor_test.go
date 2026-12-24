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

package gp

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOSHostHelpers(t *testing.T) {
	assert.Equal(t, 200, maxStartupsValue("200"))
	assert.Equal(t, 200, maxStartupsValue("10:30:200"))
	assert.Equal(t, 50, maxSessionsValue("50"))
	assert.True(t, limitMeets("unlimited", -1, true))
	assert.True(t, limitMeets("524288", 524288, false))
	assert.False(t, limitMeets("1024", 524288, false))
	opts := splitOptions("rw,nodev,noatime,inode64")
	assert.True(t, opts["noatime"])
	assert.True(t, opts["inode64"])
}

func TestOSSimpleChecks(t *testing.T) {
	hosts := []*osAdvisorHost{
		{Hostname: "h1", Values: map[string]string{"transparent_hugepage.enabled": "always", "selinux": "disabled"}},
		{Hostname: "h2", Values: map[string]string{"transparent_hugepage.enabled": "never", "selinux": "disabled"}},
	}
	thp := osTHPCheck(hosts)
	assert.Equal(t, "warning", thp.Severity)
	assert.Contains(t, thp.Fix, "transparent_hugepage")
	selinux := osSELinuxCheck(hosts)
	assert.Equal(t, "ok", selinux.Severity)
}

func fullOSHost() *osAdvisorHost {
	return &osAdvisorHost{
		Hostname: "h1", MemoryTotalBytes: 32 << 30, DataDirs: []string{"/data1/primary"},
		Values: map[string]string{
			"page_size": "4096", "kernel.shmall": "4194304", "kernel.shmmax": "17179869184", "kernel.shmmni": "4096",
			"vm.overcommit_memory": "2", "vm.overcommit_ratio": "98", "vm.min_free_kbytes": "1006632",
			"vm.dirty_background_ratio": "3", "vm.dirty_ratio": "10", "vm.dirty_background_bytes": "0", "vm.dirty_bytes": "0",
			"disk./.fs_type": "ext4", "disk./.read_ahead_kb": "128",
			"disk./data1.fs_type": "xfs", "disk./data1.read_ahead_kb": "8192",
		},
	}
}

// A setting that cannot be read must not look like a wrong setting.
func TestOSChecksReportUnreadableAsUnknown(t *testing.T) {
	for key, check := range map[string]func([]*osAdvisorHost) ConfigAdvisorCheck{
		"kernel.shmmax":             osSharedMemoryCheck,
		"vm.overcommit_ratio":       osOvercommitCheck,
		"vm.min_free_kbytes":        osMinFreeCheck,
		"vm.dirty_bytes":            osDirtyPageCheck,
		"disk./data1.read_ahead_kb": osReadAheadCheck,
	} {
		host := fullOSHost()
		assert.Equal(t, "ok", check([]*osAdvisorHost{host}).Severity, key)
		host.Values[key] = "1"
		assert.Equal(t, "warning", check([]*osAdvisorHost{host}).Severity, key)
		delete(host.Values, key)
		assert.Equal(t, "unknown", check([]*osAdvisorHost{host}).Severity, key)
	}
}

func TestHostDataMountsFindsRootFilesystem(t *testing.T) {
	host := fullOSHost()
	host.DataDirs = []string{"/data2/primary"}
	assert.Equal(t, []string{"/"}, hostDataMounts(host))
	host.DataDirs = []string{"/data1/primary"}
	assert.Equal(t, []string{"/data1"}, hostDataMounts(host))
}

func TestUnreadableDiskDoesNotHideWrongOne(t *testing.T) {
	host := fullOSHost()
	host.DataDirs = []string{"/data1/primary", "/data2/primary"}
	host.Values["disk./data2.fs_type"] = "xfs"
	assert.Equal(t, "unknown", osReadAheadCheck([]*osAdvisorHost{host}).Severity)
	host.Values["disk./data1.read_ahead_kb"] = "128"
	assert.Equal(t, "warning", osReadAheadCheck([]*osAdvisorHost{host}).Severity)
}
