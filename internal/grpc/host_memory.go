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
	"strconv"
	"strings"
)

// hostMemoryInfo holds the /proc/meminfo values reported to the coordinator.
type hostMemoryInfo struct {
	TotalBytes     uint64
	AvailableBytes uint64
	SwapTotalBytes uint64
	SwapFreeBytes  uint64
	// CommittedBytes and CommitLimitBytes are Committed_AS and CommitLimit.
	CommittedBytes   uint64
	CommitLimitBytes uint64
}

func parseMemInfo(data string) hostMemoryInfo {
	var info hostMemoryInfo
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			info.TotalBytes = value * 1024
		case "MemAvailable:":
			info.AvailableBytes = value * 1024
		case "SwapTotal:":
			info.SwapTotalBytes = value * 1024
		case "SwapFree:":
			info.SwapFreeBytes = value * 1024
		case "Committed_AS:":
			info.CommittedBytes = value * 1024
		case "CommitLimit:":
			info.CommitLimitBytes = value * 1024
		}
	}
	return info
}

func readHostMemoryInfo() hostMemoryInfo {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return hostMemoryInfo{}
	}
	return parseMemInfo(string(data))
}
