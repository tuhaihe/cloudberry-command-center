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

package usage

import (
	"bytes"
	"encoding/csv"
	"iter"
	"time"

	"github.com/apache/cloudberry-command-center/internal/csvcell"
)

// ExportRow is one row of an exported report.
type ExportRow struct {
	PeriodStart time.Time `json:"periodStart"`
	PeriodEnd   time.Time `json:"periodEnd"`
	GroupBy     GroupBy   `json:"groupBy"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Metrics
	CPUSharePercent *float64 `json:"cpuSharePercent"`
	// Previous is nil when the archive does not cover the previous period.
	Previous *Metrics `json:"previous"`
}

type ExportColumn struct {
	Name  string
	Value func(row ExportRow) any
}

// ExportColumns returns the CSV columns.
func ExportColumns() []ExportColumn {
	columns := []ExportColumn{
		{"periodStart", func(r ExportRow) any { return r.PeriodStart }},
		{"periodEnd", func(r ExportRow) any { return r.PeriodEnd }},
		{"groupBy", func(r ExportRow) any { return string(r.GroupBy) }},
		{"name", func(r ExportRow) any { return r.Name }},
		{"kind", func(r ExportRow) any { return r.Kind }},
	}
	for _, metric := range MetricNames {
		columns = append(columns, ExportColumn{metric, func(r ExportRow) any { return r.Value(metric) }})
	}
	columns = append(columns, ExportColumn{"cpuSharePercent", func(r ExportRow) any { return r.CPUSharePercent }})
	for _, metric := range MetricNames {
		columns = append(columns, ExportColumn{"previous." + metric, func(r ExportRow) any {
			if r.Previous == nil {
				return nil
			}
			return r.Previous.Value(metric)
		}})
	}
	return columns
}

// ExportRows returns the rows in the order of the report.
func (r *Report) ExportRows() iter.Seq[ExportRow] {
	return func(yield func(ExportRow) bool) {
		for i := range r.Rows {
			row := &r.Rows[i]
			out := ExportRow{
				PeriodStart: r.From, PeriodEnd: r.To, GroupBy: r.GroupBy,
				Name: row.Name, Kind: row.Kind, Metrics: row.Current,
			}
			if r.PreviousComplete {
				out.Previous = &row.Previous
			}
			if r.Total.CPUSeconds > 0 {
				share := 100 * row.Current.CPUSeconds / r.Total.CPUSeconds
				out.CPUSharePercent = &share
			}
			if !yield(out) {
				return
			}
		}
	}
}

func (r *Report) csv() ([]byte, error) {
	var out bytes.Buffer
	writer := csv.NewWriter(&out)
	columns := ExportColumns()
	record := make([]string, len(columns))
	for i, column := range columns {
		record[i] = column.Name
	}
	if err := writer.Write(record); err != nil {
		return nil, err
	}
	for row := range r.ExportRows() {
		for i, column := range columns {
			record[i] = csvcell.Format(column.Value(row))
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	return out.Bytes(), writer.Error()
}
