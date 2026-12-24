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

package hba

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// maxFileBytes is far above a real file. It keeps a request within its limit.
const maxFileBytes = 512 << 10

// LineError is a line the server cannot use.
type LineError struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// serverState is what the coordinator says about the file and the connection.
type serverState struct {
	Path     string
	DataDir  string
	Content  string
	Modified time.Time
	// Loaded is when the server last read its configuration.
	Loaded time.Time
	// Self is the connection of Command Center.
	Self Client
	// Owner is the role that initialized the cluster, usually gpadmin.
	Owner string
	// Replicas are the connections of the standby coordinator.
	Replicas []Client
}

// server is one connection to the coordinator.
type server interface {
	State(ctx context.Context) (serverState, error)
	// Errors checks the file on disk, which need not be loaded.
	Errors(ctx context.Context) ([]LineError, error)
	// Roles returns the roles user is a member of; nil when user does not exist.
	Roles(ctx context.Context, user string) (map[string]bool, error)
	Reload(ctx context.Context) error
	Standby(ctx context.Context) (standbyLocation, error)
	Close()
}

type coordinator struct{ conn *pgx.Conn }

func connectCoordinator(ctx context.Context, pg config.PGConfig) (server, error) {
	conn, err := auth.ConnectCoordinator(ctx, pg, func(connConfig *pgx.ConnConfig) {
		if connConfig.RuntimeParams == nil {
			connConfig.RuntimeParams = make(map[string]string)
		}
		connConfig.RuntimeParams["application_name"] = "cloudberry-command-center-hba"
	})
	if err != nil {
		return nil, fmt.Errorf("connect to the coordinator: %w", err)
	}
	// Do not wait for a slot of a resource group. An error only means that this
	// server has no such setting.
	_, _ = conn.Exec(ctx, "SET gp_resource_group_bypass = on")
	return coordinator{conn}, nil
}

func (c coordinator) Close() { _ = c.conn.Close(context.Background()) }

func (c coordinator) State(ctx context.Context) (state serverState, err error) {
	var size int64
	var ip *string
	err = c.conn.QueryRow(ctx, `
		SELECT current_setting('hba_file'), current_setting('data_directory'), f.size, f.modification, pg_conf_load_time(),
			session_user::text, current_database()::text, host(inet_client_addr()),
			coalesce((SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid()), false),
			(SELECT rolname::text FROM pg_roles WHERE oid = 10)
		FROM pg_stat_file(current_setting('hba_file')) f`).
		Scan(&state.Path, &state.DataDir, &size, &state.Modified, &state.Loaded, &state.Self.User, &state.Self.Database, &ip, &state.Self.SSL, &state.Owner)
	if err != nil {
		return state, fmt.Errorf("find the file: %w", err)
	}
	if size > maxFileBytes {
		return state, fmt.Errorf("%s is larger than %d KiB", state.Path, maxFileBytes>>10)
	}
	if ip != nil {
		state.Self.IP, _ = netip.ParseAddr(*ip)
	}
	var content []byte
	if err = c.conn.QueryRow(ctx, `SELECT pg_read_binary_file(current_setting('hba_file'))`).Scan(&content); err != nil {
		return state, fmt.Errorf("read the file: %w", err)
	}
	state.Content = string(content)
	rows, err := c.conn.Query(ctx, `
		SELECT DISTINCT r.usename::text, host(r.client_addr), coalesce(s.ssl, false)
		FROM pg_stat_replication r LEFT JOIN pg_stat_ssl s USING (pid)`)
	if err != nil {
		return state, fmt.Errorf("read the replication connections: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		replica := Client{Replication: true}
		var ip *string
		if err := rows.Scan(&replica.User, &ip, &replica.SSL); err != nil {
			return state, err
		}
		if ip != nil {
			replica.IP, _ = netip.ParseAddr(*ip)
		}
		state.Replicas = append(state.Replicas, replica)
	}
	return state, rows.Err()
}

func (c coordinator) Errors(ctx context.Context) ([]LineError, error) {
	rows, err := c.conn.Query(ctx, `SELECT coalesce(line_number, 0), error FROM pg_hba_file_rules WHERE error IS NOT NULL ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("read pg_hba_file_rules: %w", err)
	}
	defer rows.Close()
	found := []LineError{}
	for rows.Next() {
		var item LineError
		if err := rows.Scan(&item.Line, &item.Text); err != nil {
			return nil, err
		}
		found = append(found, item)
	}
	return found, rows.Err()
}

func (c coordinator) Roles(ctx context.Context, user string) (map[string]bool, error) {
	// Like the server, do not count a superuser as a member of every role.
	rows, err := c.conn.Query(ctx, `
		WITH RECURSIVE member(oid) AS (
			SELECT oid FROM pg_roles WHERE rolname = $1
			UNION
			SELECT m.roleid FROM pg_auth_members m JOIN member ON m.member = member.oid
		)
		SELECT rolname::text FROM pg_roles JOIN member USING (oid)`, user)
	if err != nil {
		return nil, fmt.Errorf("read the roles of %q: %w", user, err)
	}
	defer rows.Close()
	var roles map[string]bool
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if roles == nil {
			roles = make(map[string]bool)
		}
		roles[name] = true
	}
	return roles, rows.Err()
}

func (c coordinator) Reload(ctx context.Context) error {
	var sent bool
	if err := c.conn.QueryRow(ctx, `SELECT pg_reload_conf()`).Scan(&sent); err != nil {
		return fmt.Errorf("reload the configuration: %w", err)
	}
	if !sent {
		return errors.New("the server did not accept the reload")
	}
	return nil
}

func (c coordinator) Standby(ctx context.Context) (location standbyLocation, err error) {
	err = c.conn.QueryRow(ctx, `
		SELECT s.hostname::text, s.datadir::text, p.hostname::text, p.datadir::text, current_setting('hba_file')
		FROM gp_segment_configuration s JOIN gp_segment_configuration p ON p.content = -1 AND p.role = 'p'
		WHERE s.content = -1 AND s.role = 'm'`).
		Scan(&location.Host, &location.DataDir, &location.CoordinatorHost, &location.CoordinatorDataDir, &location.CoordinatorFile)
	if errors.Is(err, pgx.ErrNoRows) {
		return standbyLocation{}, nil
	}
	return location, err
}

// reloadTime opens a new connection, which is checked against the rules in
// use, and returns when the server loaded them.
func reloadTime(ctx context.Context, pg config.PGConfig) (loaded time.Time, err error) {
	srv, err := connectCoordinator(ctx, pg)
	if err != nil {
		return loaded, err
	}
	defer srv.Close()
	err = srv.(coordinator).conn.QueryRow(ctx, `SELECT pg_conf_load_time()`).Scan(&loaded)
	return loaded, err
}

// signalReload does what pg_ctl reload does. A server that does not run reads
// the file when it starts.
func signalReload(dataDir string) error {
	data, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		return errors.New("postmaster.pid has no process id")
	}
	// After a crash of the host the file can name another process. The server
	// works in its data directory.
	workDir, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if want, err := os.Stat(dataDir); err != nil || !os.SameFile(workDir, want) {
		return err
	}
	return syscall.Kill(pid, syscall.SIGHUP)
}
