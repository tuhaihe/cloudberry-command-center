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

package recommendations

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

// Use of a table within the last N days.
const (
	// UseCold is a table without a read in the last N days, observed for at
	// least as long.
	UseCold = "cold"
	// UseUnclear is a table without a known read, but observed for less than N
	// days. It is a candidate only.
	UseUnclear = "unclear"
	// UseRead is a table that was read in the last N days.
	UseRead = "read"
)

// ActivityQuery selects and sorts tables.
type ActivityQuery struct {
	Database string // all databases when empty
	Search   string // part of schema.table
	Use      string // one of the Use values, all when empty
	Days     int
	MinBytes int64
	Sort     string // size, lastRead, lastWrite or name
	Desc     bool
	Page     int
	PageSize int
}

// TableUse is one table with its use.
type TableUse struct {
	Database string `json:"database"`
	*gp.TableInfo
	SizeBytes int64 `json:"sizeBytes"`
	// Source says how exact the times are, see gp.ActivityStatus.
	Source string `json:"source"`
	Use    string `json:"use"`
	// UnreadDays is the number of days without a known read, up to the scan.
	UnreadDays float64   `json:"unreadDays"`
	ScannedAt  time.Time `json:"scannedAt"`
}

// TableSum counts tables and their size.
type TableSum struct {
	Tables int   `json:"tables"`
	Bytes  int64 `json:"bytes"`
}

func (s *TableSum) add(tables int, bytes int64) {
	s.Tables += tables
	s.Bytes += bytes
}

// DatabaseActivity is the state of the observation of one database.
type DatabaseActivity struct {
	Database  string    `json:"database"`
	ScannedAt time.Time `json:"scannedAt"`
	Tables    int       `json:"tables"` // listed one by one
	gp.ActivityStatus
}

// ActivityPage is one page of tables with the sums of the whole selection.
type ActivityPage struct {
	Days      int                `json:"days"`
	Databases []DatabaseActivity `json:"databases"`
	Cold      TableSum           `json:"cold"`
	Unclear   TableSum           `json:"unclear"`
	Read      TableSum           `json:"read"`
	// Other are the small tables that the scan does not list one by one.
	Other    TableSum   `json:"other"`
	Items    []TableUse `json:"items"`
	Total    int        `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"pageSize"`
}

func tableUse(scan *gp.DatabaseScan, table *gp.TableInfo, days int) TableUse {
	unread := scan.ScannedAt.Sub(table.UnreadSince())
	use := UseUnclear
	switch {
	case unread >= time.Duration(days)*24*time.Hour:
		use = UseCold
	case table.LastRead != nil && scan.ScannedAt.Sub(*table.LastRead) < time.Duration(days)*24*time.Hour:
		use = UseRead
	}
	return TableUse{
		Database: scan.Database, TableInfo: table, SizeBytes: table.SizeBytes(), Source: scan.Activity.Source,
		Use: use, UnreadDays: max(0, unread.Hours()/24), ScannedAt: scan.ScannedAt,
	}
}

// TableActivity lists tables by their use.
func (s *Service) TableActivity(q ActivityQuery) ActivityPage {
	page := ActivityPage{
		Days: q.Days, Page: q.Page, PageSize: q.PageSize,
		Databases: make([]DatabaseActivity, 0), Items: make([]TableUse, 0),
	}
	search := strings.ToLower(q.Search)
	databases, _ := s.Databases()
	for _, scan := range databases {
		if q.Database != "" && scan.Database != q.Database {
			continue
		}
		page.Databases = append(page.Databases, DatabaseActivity{
			Database: scan.Database, ScannedAt: scan.ScannedAt, Tables: len(scan.Tables), ActivityStatus: scan.Activity,
		})
		for _, rest := range scan.Rest {
			page.Other.add(rest.Tables, rest.TableBytes+rest.IndexBytes)
		}
		for i := range scan.Tables {
			item := tableUse(scan, &scan.Tables[i], q.Days)
			if item.SizeBytes < q.MinBytes ||
				!strings.Contains(strings.ToLower(item.Schema+"."+item.Table), search) {
				continue
			}
			switch item.Use {
			case UseCold:
				page.Cold.add(1, item.SizeBytes)
			case UseRead:
				page.Read.add(1, item.SizeBytes)
			default:
				page.Unclear.add(1, item.SizeBytes)
			}
			if q.Use == "" || q.Use == item.Use {
				page.Items = append(page.Items, item)
			}
		}
	}
	slices.SortStableFunc(page.Items, func(a, b TableUse) int {
		order := 0
		switch q.Sort {
		case "name":
			order = cmp.Or(cmp.Compare(a.Database, b.Database), cmp.Compare(a.Schema, b.Schema), cmp.Compare(a.Table, b.Table))
		case "lastRead":
			order = compareTimes(a.LastRead, b.LastRead)
		case "lastWrite":
			order = compareTimes(a.LastWrite, b.LastWrite)
		default:
			order = cmp.Compare(a.SizeBytes, b.SizeBytes)
		}
		if q.Desc {
			order = -order
		}
		return order
	})
	page.Total = len(page.Items)
	from := min((q.Page-1)*q.PageSize, page.Total)
	page.Items = page.Items[from:min(from+q.PageSize, page.Total)]
	return page
}

// compareTimes puts an unknown time before every known one.
func compareTimes(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Compare(*b)
}

// Table returns the last known use of one table, or nil.
func (s *Service) Table(database, schema, table string, days int) *TableUse {
	scan := s.database(database)
	if scan == nil {
		return nil
	}
	for i := range scan.Tables {
		if scan.Tables[i].Schema == schema && scan.Tables[i].Table == table {
			use := tableUse(scan, &scan.Tables[i], days)
			return &use
		}
	}
	return nil
}
