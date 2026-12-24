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
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const allTablespaces = "*"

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

// The server's parser takes only such names; others are given by their OID.
var plainTablespaceName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// formatIOLimit checks limits and returns the value for the DDL.
func formatIOLimit(limits []IOLimit, tablespaces []Tablespace) (string, error) {
	if len(limits) == 0 {
		return "-1", nil
	}
	seen := make(map[string]bool)
	parts := make([]string, 0, len(limits))
	for i := range limits {
		limit := &limits[i]
		name := limit.Tablespace
		if name == allTablespaces && len(limits) > 1 {
			return "", invalidChange("a limit for all tablespaces cannot be combined with others")
		}
		if seen[name] {
			return "", invalidChange("tablespace %q has two I/O limits", name)
		}
		seen[name] = true
		if name != allTablespaces {
			at := slices.IndexFunc(tablespaces, func(t Tablespace) bool { return t.Name == name })
			if at < 0 {
				return "", invalidChange("tablespace %q does not exist", name)
			}
			if !plainTablespaceName.MatchString(name) {
				name = strconv.FormatInt(tablespaces[at].OID, 10)
			}
		}
		settings := make([]string, 0, len(ioLimitFields))
		for _, field := range ioLimitFields {
			value := *field.value(limit)
			if value == nil {
				continue
			}
			if *value < 2 || *value > field.max {
				return "", invalidChange("%s of tablespace %q must be between 2 and %d", field.label, limit.Tablespace, field.max)
			}
			settings = append(settings, field.key+"="+strconv.FormatInt(*value, 10))
		}
		if len(settings) == 0 {
			return "", invalidChange("tablespace %q has no I/O limit; enter a value or remove it", limit.Tablespace)
		}
		parts = append(parts, name+":"+strings.Join(settings, ","))
	}
	return strings.Join(parts, ";"), nil
}

// addIOLimit adds the change of io_limit, if there is one, as the first change:
// it depends on the disks of every host, so it is the most likely to fail, and
// then nothing else has been changed yet.
func (p *GroupPlan) addIOLimit(state *GroupState, change GroupChange, group *ResourceGroup) error {
	if change.IOLimits == nil {
		return nil
	}
	to, err := formatIOLimit(*change.IOLimits, state.Tablespaces)
	if err != nil {
		return err
	}
	item := SettingChange{Name: "io_limit", To: "'" + to + "'"}
	from := "-1"
	if group != nil {
		if group.IOLimits == nil {
			return invalidChange("the current io_limit %q is not understood; change it with SQL", group.IOLimit)
		}
		if from, err = formatIOLimit(group.IOLimits, state.Tablespaces); err != nil {
			from = group.IOLimit
		}
		item.From = "'" + from + "'"
	}
	if from == to {
		return nil
	}
	if !state.IOLimitSupported {
		return invalidChange("io_limit needs gp_resource_manager = group-v2 and a database version that has io_limit")
	}
	p.Changes = append([]SettingChange{item}, p.Changes...)
	return nil
}
