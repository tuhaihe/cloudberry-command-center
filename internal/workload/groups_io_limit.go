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

package workload

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Tablespace is a tablespace that an I/O limit can name.
type Tablespace struct {
	OID  int64
	Name string
}

// IOLimit limits the disk I/O of a group on every host, for one tablespace or
// for "*", all tablespaces. A nil value is no limit.
type IOLimit struct {
	Tablespace string `json:"tablespace"`
	ReadMBps   *int64 `json:"readMBps"`
	WriteMBps  *int64 `json:"writeMBps"`
	ReadIOPS   *int64 `json:"readIOPS"`
	WriteIOPS  *int64 `json:"writeIOPS"`
}

// The bounds are those of the server.
var ioLimitFields = []struct {
	key, label string
	max        int64
	value      func(*IOLimit) **int64
}{
	{"rbps", "read MB/s", math.MaxUint64 / 1024 / 1024, func(l *IOLimit) **int64 { return &l.ReadMBps }},
	{"wbps", "write MB/s", math.MaxUint64 / 1024 / 1024, func(l *IOLimit) **int64 { return &l.WriteMBps }},
	{"riops", "read IOPS", math.MaxUint32, func(l *IOLimit) **int64 { return &l.ReadIOPS }},
	{"wiops", "write IOPS", math.MaxUint32, func(l *IOLimit) **int64 { return &l.WriteIOPS }},
}

// parseIOLimit reads the value stored in the catalog, such as
// "1663:rbps=max,wbps=50,riops=max,wiops=max;17066:...".
func parseIOLimit(stored string, tablespaces []Tablespace) ([]IOLimit, error) {
	limits := []IOLimit{}
	if stored == "" || stored == "-1" {
		return limits, nil
	}
	for _, part := range strings.Split(stored, ";") {
		tablespace, settings, _ := strings.Cut(part, ":")
		limit := IOLimit{Tablespace: tablespace}
		for _, known := range tablespaces {
			if strconv.FormatInt(known.OID, 10) == tablespace {
				limit.Tablespace = known.Name
			}
		}
		for _, setting := range strings.Split(settings, ",") {
			key, text, _ := strings.Cut(setting, "=")
			found := false
			for _, field := range ioLimitFields {
				if field.key != key {
					continue
				}
				found = true
				if text == "max" {
					break
				}
				value, err := strconv.ParseInt(text, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("io_limit %q: %w", stored, err)
				}
				*field.value(&limit) = &value
			}
			if !found {
				return nil, fmt.Errorf("io_limit %q: unknown setting %q", stored, key)
			}
		}
		limits = append(limits, limit)
	}
	return limits, nil
}
