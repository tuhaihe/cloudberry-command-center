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

// Package recovery brings failed segments and the standby coordinator back. It
// says what gprecoverseg and gpinitstandby would do, and lets package
// operations run them.
package recovery

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// Segment is a row of gp_segment_configuration. Content -1 is the coordinator
// and its standby.
type Segment struct {
	DBID      int    `json:"dbid"`
	Content   int    `json:"content"`
	Role      string `json:"role"`
	Preferred string `json:"preferredRole"`
	Status    string `json:"status"`
	Mode      string `json:"mode"`
	Host      string `json:"host"`
	Address   string `json:"address"`
	Port      int    `json:"port"`
	DataDir   string `json:"dataDir"`
}

func (s Segment) down() bool { return s.Status != "u" }

func (s Segment) name() string { return fmt.Sprintf("%s:%d", s.Host, s.Port) }

func roleName(role string) string {
	if role == "p" {
		return "primary"
	}
	return "mirror"
}

// Stream is the WAL stream from a primary or the coordinator.
type Stream struct {
	State string `json:"state"`
	Sync  string `json:"syncState"`
	// LagBytes is what the mirror has not written yet.
	LagBytes *int64 `json:"lagBytes"`
}

func (s Stream) running() bool { return s.State == "streaming" }

// Session is one that a rebalance interrupts.
type Session struct {
	ID       int    `json:"id"`
	User     string `json:"user"`
	Database string `json:"database"`
	State    string `json:"state"`
	Seconds  int64  `json:"seconds"`
	Query    string `json:"query"`
}

// database is one connection to the coordinator.
type database interface {
	Segments(ctx context.Context) ([]Segment, error)
	// Streams are by content.
	Streams(ctx context.Context) (map[int]Stream, error)
	// Sizes are the bytes of the databases on each primary, by content.
	Sizes(ctx context.Context) (map[int]int64, error)
	// Sessions are the ones with a running query or an open transaction.
	Sessions(ctx context.Context) ([]Session, error)
	// Probe makes the server look at the segments now.
	Probe(ctx context.Context)
	Close()
}

type coordinator struct{ conn *pgx.Conn }

func connect(ctx context.Context, pg config.PGConfig) (database, error) {
	conn, err := auth.ConnectCoordinator(ctx, pg, func(cfg *pgx.ConnConfig) {
		if cfg.RuntimeParams == nil {
			cfg.RuntimeParams = map[string]string{}
		}
		cfg.RuntimeParams["application_name"] = applicationName
	})
	if err != nil {
		return nil, fmt.Errorf("connect to the coordinator: %w", err)
	}
	// Do not wait for a slot of a resource group. An error only means that this
	// server has no such setting.
	_, _ = conn.Exec(ctx, "SET gp_resource_group_bypass = on")
	return coordinator{conn}, nil
}

const applicationName = "cloudberry-command-center-recovery"

func (c coordinator) Close() { _ = c.conn.Close(context.Background()) }

func (c coordinator) Segments(ctx context.Context) ([]Segment, error) {
	// The same order as in the utilities, which assign ports one by one.
	rows, err := c.conn.Query(ctx, `
		SELECT dbid::int, content::int, role::text, preferred_role::text, status::text, mode::text, hostname::text, address::text, port, datadir::text
		FROM gp_segment_configuration ORDER BY content, preferred_role DESC`)
	if err != nil {
		return nil, fmt.Errorf("read gp_segment_configuration: %w", err)
	}
	defer rows.Close()
	var segments []Segment
	for rows.Next() {
		var s Segment
		if err := rows.Scan(&s.DBID, &s.Content, &s.Role, &s.Preferred, &s.Status, &s.Mode, &s.Host, &s.Address, &s.Port, &s.DataDir); err != nil {
			return nil, err
		}
		segments = append(segments, s)
	}
	return segments, rows.Err()
}

func (c coordinator) Streams(ctx context.Context) (map[int]Stream, error) {
	// A base backup has a stream of its own, with the state "backup".
	rows, err := c.conn.Query(ctx, `
		SELECT gp_segment_id, coalesce(state, ''), coalesce(sync_state, ''), pg_wal_lsn_diff(sent_lsn, flush_lsn)::bigint
		FROM gp_stat_replication WHERE state IS DISTINCT FROM 'backup'`)
	if err != nil {
		return nil, fmt.Errorf("read gp_stat_replication: %w", err)
	}
	defer rows.Close()
	streams := map[int]Stream{}
	for rows.Next() {
		var content int
		var s Stream
		if err := rows.Scan(&content, &s.State, &s.Sync, &s.LagBytes); err != nil {
			return nil, err
		}
		streams[content] = s
	}
	return streams, rows.Err()
}

func (c coordinator) Sizes(ctx context.Context) (map[int]int64, error) {
	// It looks at every file, which can take long with many tables.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := c.conn.Query(ctx, `
		SELECT gp_segment_id, sum(pg_database_size(oid))::bigint FROM gp_dist_random('pg_database') GROUP BY 1`)
	if err != nil {
		return nil, fmt.Errorf("read the size of the segments: %w", err)
	}
	defer rows.Close()
	sizes := map[int]int64{}
	for rows.Next() {
		var content int
		var size int64
		if err := rows.Scan(&content, &size); err != nil {
			return nil, err
		}
		sizes[content] = size
	}
	return sizes, rows.Err()
}

func (c coordinator) Sessions(ctx context.Context) ([]Session, error) {
	rows, err := c.conn.Query(ctx, `
		SELECT sess_id, coalesce(usename::text, ''), coalesce(datname::text, ''), state,
			coalesce(extract(epoch FROM now() - xact_start), 0)::bigint, left(query, 500)
		FROM pg_stat_activity
		WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() AND state <> 'idle' AND application_name NOT LIKE 'cloudberry-command-center%'
		ORDER BY xact_start NULLS LAST`)
	if err != nil {
		return nil, fmt.Errorf("read pg_stat_activity: %w", err)
	}
	defer rows.Close()
	sessions := []Session{}
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.User, &s.Database, &s.State, &s.Seconds, &s.Query); err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

func (c coordinator) Probe(ctx context.Context) {
	// Without the right to do it, the server still probes once a minute.
	_, _ = c.conn.Exec(ctx, "SELECT gp_request_fts_probe_scan()")
}

// layout is the cluster at one moment.
type layout []Segment

func (l layout) find(content int, role string) *Segment {
	i := slices.IndexFunc(l, func(s Segment) bool { return s.Content == content && s.Role == role })
	if i < 0 {
		return nil
	}
	return &l[i]
}

func (l layout) hosts(match func(Segment) bool) []string {
	var hosts []string
	for _, s := range l {
		if match(s) && !slices.Contains(hosts, s.Host) {
			hosts = append(hosts, s.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

func isSegment(s Segment) bool { return s.Content >= 0 }

func (l layout) mirrored() bool {
	return slices.ContainsFunc(l, func(s Segment) bool { return isSegment(s) && s.Preferred == "m" })
}

// State is what needs work now.
type State struct {
	Mirrored bool `json:"mirrored"`
	// Segments counts the primaries and mirrors.
	Segments  int       `json:"segments"`
	Down      []Segment `json:"down"`
	NotInSync []Segment `json:"notInSync"`
	// Switched are the acting primaries that prefer to be a mirror.
	Switched    []Segment `json:"switched"`
	Coordinator *Segment  `json:"coordinator"`
	Standby     *Segment  `json:"standby"`
	// StandbyStream is nil when the standby does not receive changes.
	StandbyStream *Stream `json:"standbyStream"`
}

// State reads what needs work.
func (s *Service) State(ctx context.Context) (State, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return State{}, err
	}
	defer db.Close()
	segments, err := db.Segments(ctx)
	if err != nil {
		return State{}, err
	}
	l := layout(segments)
	state := State{
		Mirrored: l.mirrored(), Down: []Segment{}, NotInSync: []Segment{}, Switched: []Segment{},
		Coordinator: l.find(-1, "p"), Standby: l.find(-1, "m"),
	}
	for _, seg := range l {
		if !isSegment(seg) {
			continue
		}
		state.Segments++
		switch {
		case seg.down():
			state.Down = append(state.Down, seg)
		case seg.Role == "m" && seg.Mode != "s":
			state.NotInSync = append(state.NotInSync, seg)
		}
		if seg.Role == "p" && seg.Preferred == "m" {
			state.Switched = append(state.Switched, seg)
		}
	}
	if state.Standby != nil {
		streams, err := db.Streams(ctx)
		if err != nil {
			return State{}, err
		}
		if stream, ok := streams[-1]; ok {
			state.StandbyStream = &stream
		}
	}
	return state, nil
}
