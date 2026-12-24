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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func wellConfiguredHost() map[string]string {
	return map[string]string{
		"page_size": "4096", "kernel.shmall": "4194304", "kernel.shmmax": "17179869184", "kernel.shmmni": "4096",
		"vm.overcommit_memory": "2", "vm.overcommit_ratio": "99", "vm.min_free_kbytes": "1006632",
		"vm.dirty_background_ratio": "3", "vm.dirty_ratio": "10", "vm.dirty_background_bytes": "0", "vm.dirty_bytes": "0",
		"net.ipv4.ipfrag_high_thresh": "41943040", "net.ipv4.ipfrag_low_thresh": "31457280", "net.ipv4.ipfrag_time": "60",
		"net.core.rmem_max": "2097152", "net.core.wmem_max": "2097152",
		"limits.nofile.soft": "524288", "limits.nofile.hard": "524288",
		"limits.nproc.soft": "131072", "limits.nproc.hard": "131072",
		"limits.core.soft": "unlimited", "limits.core.hard": "unlimited",
		"transparent_hugepage.enabled": "never", "selinux": "disabled", "removeipc": "no",
		"sshd.maxstartups": "10:30:200", "sshd.maxsessions": "200", "ntp.synchronized": "true",
		"disk./data1.fs_type": "xfs", "disk./data1.options": "rw,noatime,inode64",
		"disk./data1.read_ahead_kb": "8192", "disk./data1.scheduler": "none", "disk./data1.rotational": "0",
	}
}

func runHostCheckWith(values map[string]string, flags hostCheckFlags) (code int, stdout, stderr string) {
	collect := func(context.Context) (*storage.HostOSInfo, *storage.HostMemoryInfo, error) {
		if values == nil {
			return nil, nil, errors.New("no /proc")
		}
		return &storage.HostOSInfo{Hostname: "sdw1", Values: values},
			&storage.HostMemoryInfo{Hostname: "sdw1", MemoryTotalBytes: 32 << 30}, nil
	}
	var out, errOut bytes.Buffer
	code = runHostCheck(context.Background(), flags, collect, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestHostCheckExitCodes(t *testing.T) {
	disk := hostCheckFlags{dataDirs: []string{"/data1/primary"}}

	code, out, _ := runHostCheckWith(wellConfiguredHost(), disk)
	assert.Equal(t, hostCheckOK, code, out)
	assert.Contains(t, out, "0 critical, 0 warning, 0 unknown, 0 info, 17 ok, 3 skipped")

	values := wellConfiguredHost()
	values["transparent_hugepage.enabled"] = "always"
	code, out, _ = runHostCheckWith(values, disk)
	assert.Equal(t, hostCheckWarnings, code)
	assert.Contains(t, out, "WARNING   Transparent Huge Pages: always\n")
	assert.Contains(t, out, "grubby")

	values = wellConfiguredHost()
	delete(values, "sshd.maxsessions")
	code, out, _ = runHostCheckWith(values, disk)
	assert.Equal(t, hostCheckWarnings, code)
	assert.Contains(t, out, "UNKNOWN   SSH connection thresholds: not set, or not readable by this user\n")

	code, out, errOut := runHostCheckWith(nil, disk)
	assert.Equal(t, hostCheckNotRun, code)
	assert.Empty(t, out)
	assert.Contains(t, errOut, "no /proc")

	code, _, errOut = runHostCheckWith(wellConfiguredHost(), hostCheckFlags{dataDirs: []string{"data1"}})
	assert.Equal(t, hostCheckNotRun, code)
	assert.Contains(t, errOut, "absolute path")
}

func TestHostCheckJSONListsSkippedChecks(t *testing.T) {
	code, out, _ := runHostCheckWith(wellConfiguredHost(), hostCheckFlags{json: true})
	assert.Equal(t, hostCheckOK, code)
	var report gp.HostCheckReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.Equal(t, "sdw1", report.Hostname)
	assert.Len(t, report.Checks, 14)
	skipped := make([]string, 0)
	for _, check := range report.Skipped {
		skipped = append(skipped, check.ID)
	}
	assert.Equal(t, []string{"os.port_range", "os.host_consistency", "database", "os.disk"}, skipped)
}

func TestResolvePlannedDirFollowsLinkOfParent(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(root, "disk"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(root, "disk"), filepath.Join(root, "data")))

	resolved, err := resolvePlannedDir(filepath.Join(root, "data", "primary", "gpseg0"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "disk", "primary", "gpseg0"), resolved)
}
