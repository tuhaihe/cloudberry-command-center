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

package hostprobe

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	text := "Welcome! motd=1\ncc.time=1700000000.5\ncc.os_id=rocky\ncc.os_version=9.6\ncc.arch=x86_64\ncc.cpus=4\n" +
		"cc.ports=22 5432 \ncc.dir=/data/gpseg4|used\ncc.x_other=1\n"
	_, err := Parse(text)
	assert.Error(t, err, "the connection broke before the end")
	f, err := Parse(text + "cc.end=1\n")
	require.NoError(t, err)
	assert.Equal(t, "el9", f.Release())
	assert.Equal(t, 4, f.CPUs)
	assert.Equal(t, []int{22, 5432}, f.Ports)
	assert.Equal(t, []Dir{{"/data/gpseg4", "used"}}, f.Dirs)
	assert.InDelta(t, 1700000000.5, f.ClockOffset, 0.01)
	assert.Equal(t, "ubuntu22.04", (&Facts{OSID: "ubuntu", OSVersion: "22.04"}).Release())
}

func TestScriptQuotesDirectories(t *testing.T) {
	assert.Contains(t, Script([]string{"/a", "/b'; reboot '"}), `DIRS='/a /b'\''; reboot '\'''`+"\n")
}
