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

package metricshistory

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

type logErrorCountRow struct {
	Severity string `ch:"severity"`
	Groups   uint64 `ch:"group_count"`
	Records  int64  `ch:"record_count"`
}

type logErrorRow struct {
	ClusterID       string      `ch:"cluster_id"`
	Hostname        string      `ch:"hostname"`
	Epoch           string      `ch:"epoch"`
	GroupID         uint64      `ch:"group_id"`
	Seq             uint64      `ch:"seq"`
	DataDir         string      `ch:"data_dir"`
	DBID            int32       `ch:"dbid"`
	Segindex        int32       `ch:"segindex"`
	SSID            int32       `ch:"ssid"`
	CCNT            int32       `ch:"ccnt"`
	PostmasterStart int64       `ch:"postmaster_start"`
	Severity        string      `ch:"severity"`
	SQLState        string      `ch:"sqlstate"`
	Records         int64       `ch:"records"`
	FirstTime       time.Time   `ch:"first_time"`
	LastTime        time.Time   `ch:"collect_time"`
	Times           []time.Time `ch:"samples.time"`
	Messages        []string    `ch:"samples.message"`
	Hints           []string    `ch:"samples.hint"`
	Users           []string    `ch:"samples.user"`
	Databases       []string    `ch:"samples.database"`
	RemoteHosts     []string    `ch:"samples.remote_host"`
	PIDs            []int64     `ch:"samples.pid"`
	SliceIDs        []int32     `ch:"samples.slice_id"`
	Details         []string    `ch:"samples.detail"`
	Contexts        []string    `ch:"samples.context"`
	Statements      []string    `ch:"samples.statement"`
}

func (r logErrorRow) group() logerrors.HostGroup {
	g := &pb.LogErrorGroup{
		Id: r.GroupID, Seq: r.Seq, DataDir: r.DataDir, Dbid: r.DBID, Segindex: r.Segindex,
		Ssid: r.SSID, Ccnt: r.CCNT, PostmasterStart: r.PostmasterStart, Severity: r.Severity, Sqlstate: r.SQLState,
		Count: r.Records, FirstTime: timestamppb.New(r.FirstTime), LastTime: timestamppb.New(r.LastTime),
	}
	// ClickHouse keeps the arrays of one nested column at the same length.
	for i := range r.Times {
		g.Samples = append(g.Samples, &pb.LogErrorSample{
			Time: timestamppb.New(r.Times[i]), Message: r.Messages[i], Hint: r.Hints[i], User: r.Users[i],
			Database: r.Databases[i], RemoteHost: r.RemoteHosts[i], Pid: r.PIDs[i], SliceId: r.SliceIDs[i],
			Detail: r.Details[i], Context: r.Contexts[i], Statement: r.Statements[i],
		})
	}
	return logerrors.HostGroup{Host: r.Hostname, Epoch: r.Epoch, LogErrorGroup: g}
}

// GetLogErrors returns one page of the archived errors of the server logs.
func (s *Service) GetLogErrors(ctx context.Context, filter logerrors.Filter, page logerrors.Page) (*logerrors.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	c, suffix, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	return queryLogErrors(ctx, c, s.cfg.Database+".log_errors"+suffix, s.clusterID, filter, page)
}

func queryLogErrors(ctx context.Context, c conn, table, clusterID string, filter logerrors.Filter, page logerrors.Page) (*logerrors.Result, error) {
	where, args := logErrorConditions(clusterID, filter)
	// FINAL leaves the latest state of each group. LIMIT 1 BY leaves one epoch of
	// a group that an agent sent again after its restart.
	source := func(columns string) string {
		return fmt.Sprintf("(SELECT %s FROM %s FINAL WHERE %s ORDER BY records DESC, epoch DESC"+
			" LIMIT 1 BY hostname, data_dir, ssid, ccnt, severity, sqlstate, first_time)", columns, table, where)
	}

	var counts []logErrorCountRow
	if err := c.Select(ctx, &counts, "SELECT severity, count() AS group_count, sum(records) AS record_count FROM "+
		source("severity, records")+" GROUP BY severity", args...); err != nil {
		return nil, fmt.Errorf("count log errors: %w", err)
	}
	result := &logerrors.Result{Counts: make(map[string]int64, len(counts))}
	for _, row := range counts {
		result.Counts[row.Severity] = row.Records
		if page.Severity == "" || page.Severity == row.Severity {
			result.Total += int(row.Groups)
		}
	}
	if result.Total == 0 {
		return result, nil
	}

	severity, order := "", "collect_time DESC, hostname, epoch, group_id"
	if page.Severity != "" {
		severity = " WHERE severity = ?"
		args = append(args, page.Severity)
	}
	if page.ByCount {
		order = "records DESC, " + order
	}
	var rows []logErrorRow
	columns := strings.Join(clickhouse.LogErrorColumns, ", ")
	if err := c.Select(ctx, &rows, fmt.Sprintf("SELECT %s FROM %s%s ORDER BY %s LIMIT %d OFFSET %d",
		columns, source(columns), severity, order, page.Size, page.Offset(result.Total)), args...); err != nil {
		return nil, fmt.Errorf("read log errors: %w", err)
	}
	for _, row := range rows {
		result.Groups = append(result.Groups, row.group())
	}
	return result, nil
}

// logErrorConditions is logerrors.Filter.Match in SQL.
func logErrorConditions(clusterID string, f logerrors.Filter) (where string, args []any) {
	where, args = "cluster_id = ?", []any{clusterID}
	add := func(condition string, values ...any) {
		where += " AND " + condition
		args = append(args, values...)
	}
	if f.Host != "" {
		add("hostname = ?", f.Host)
	}
	if f.SQLState != "" {
		add("startsWith(sqlstate, ?)", f.SQLState)
	}
	switch f.Scope {
	case logerrors.ScopeQuery:
		add("ssid > 0")
	case logerrors.ScopeServer:
		add("ssid = 0")
	}
	if f.Segment != nil {
		add("segindex = ?", *f.Segment)
	}
	if f.SSID != nil {
		add("ssid = ?", *f.SSID)
	}
	if f.CCNT != nil {
		add("ccnt = ?", *f.CCNT)
	}
	if !f.From.IsZero() {
		add("collect_time >= ?", f.From)
	}
	if !f.To.IsZero() {
		add("first_time <= ?", f.To)
	}
	if f.Owner != "" {
		add("ssid > 0 AND notEmpty(samples.user) AND arrayAll(name -> name = ?, samples.user)", f.Owner)
	}
	return where, args
}
