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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBracketValue(t *testing.T) {
	assert.Equal(t, "mq-deadline", parseBracketValue("none [mq-deadline] kyber bfq"))
	assert.Equal(t, "always", parseBracketValue("[always] madvise never"))
	assert.Equal(t, "never", parseBracketValue("never"))
}

func TestParseConfigValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte("# comment\nSELINUX=disabled\nRemoveIPC=no\nMaxStartups 10:30:200\n"), 0600))
	values := parseConfigValues(path)
	assert.Equal(t, "disabled", values["SELINUX"])
	assert.Equal(t, "no", values["RemoveIPC"])
	assert.Equal(t, "10:30:200", values["MaxStartups"])
}

func TestBlockDeviceNames(t *testing.T) {
	assert.Equal(t, []string{"vdb1", "vdb"}, blockDeviceNames("/dev/vdb1"))
	assert.Equal(t, []string{"nvme0n1p1", "nvme0n1"}, blockDeviceNames("/dev/nvme0n1p1"))
	assert.Nil(t, blockDeviceNames("overlay"))
}

func TestMinLimitValue(t *testing.T) {
	assert.Equal(t, "1024", minLimitValue("1024", "524288"))
	assert.Equal(t, "1024", minLimitValue("unlimited", "1024"))
	assert.Equal(t, "1024", minLimitValue("1024", "unlimited"))
	assert.Equal(t, "unlimited", minLimitValue("unlimited", "unlimited"))
}

func TestIsNetworkFilesystemType(t *testing.T) {
	assert.True(t, isNetworkFilesystemType("nfs4"))
	assert.True(t, isNetworkFilesystemType("fuse.sshfs"))
	assert.False(t, isNetworkFilesystemType("xfs"))
	assert.False(t, isNetworkFilesystemType("tmpfs"))
}
