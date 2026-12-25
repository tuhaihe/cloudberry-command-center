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

package logerrors

import (
	"strings"
	"time"
)

// Scopes of a Filter.
const (
	ScopeQuery  = "query"
	ScopeServer = "server"
)

// Filter selects groups, in memory and in the archive. Zero values select
// everything.
type Filter struct {
	Host     string
	SQLState string // a code or its first characters
	Scope    string
	Segment  *int32
	SSID     *int32
	CCNT     *int32
	From, To time.Time // a group matches when it overlaps the range
	// Owner limits the result to the queries of one user, see OwnedBy.
	Owner string
}

func (f Filter) Match(g HostGroup) bool {
	differs := func(want *int32, value int32) bool { return want != nil && *want != value }
	return (f.Host == "" || g.Host == f.Host) &&
		strings.HasPrefix(g.Sqlstate, f.SQLState) &&
		(f.Scope == "" || (f.Scope == ScopeQuery) == (g.Ssid > 0)) &&
		!differs(f.Segment, g.Segindex) && !differs(f.SSID, g.Ssid) && !differs(f.CCNT, g.Ccnt) &&
		(f.From.IsZero() || !g.LastTime.AsTime().Before(f.From)) &&
		(f.To.IsZero() || !g.FirstTime.AsTime().After(f.To)) &&
		(f.Owner == "" || g.OwnedBy(f.Owner))
}

// Page selects a part of the groups, which are sorted by time or by count.
type Page struct {
	Number, Size int // the first page is 1
	ByCount      bool
	Severity     string
}

// Offset returns where the page starts in a list of total groups. After the
// last page comes the last page: the list can shrink while somebody looks at it.
func (p Page) Offset(total int) int {
	last := max(total-1, 0) / p.Size
	return min(p.Number-1, last) * p.Size
}

// Result is one page of the groups that match a filter.
type Result struct {
	// Counts holds the log records per severity. It ignores the severity of the
	// page, so that the choice shows what else there is.
	Counts map[string]int64
	Total  int // groups on all pages
	Groups []HostGroup
}
