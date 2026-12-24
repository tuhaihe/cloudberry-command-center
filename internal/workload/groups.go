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
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgx/v4"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
)

// Resource groups that every cluster has.
const (
	defaultGroup = "default_group"
	adminGroup   = "admin_group"
	systemGroup  = "system_group"
)

// GroupRole is a role that is assigned to a resource group.
type GroupRole struct {
	Name      string `json:"name"`
	Superuser bool   `json:"superuser"`
}

// ResourceGroup is one resource group with its settings, as stored in the catalog.
type ResourceGroup struct {
	OID           int64  `json:"oid"`
	Name          string `json:"name"`
	BuiltIn       bool   `json:"builtIn"`
	Concurrency   int64  `json:"concurrency"`
	CPUMaxPercent int64  `json:"cpuMaxPercent"`
	CPUWeight     int64  `json:"cpuWeight"`
	CPUSet        string `json:"cpuset"`
	MemoryQuotaMB int64  `json:"memoryQuotaMb"`
	MinCost       int64  `json:"minCost"`
	IOLimit       string `json:"ioLimit"`
	// IOLimits is IOLimit in parts, nil when it is not understood.
	IOLimits []IOLimit `json:"ioLimits"`
	// Fingerprint changes when a setting changes. A change request carries the
	// one that the user saw.
	Fingerprint string      `json:"fingerprint"`
	Roles       []GroupRole `json:"roles"`

	// activeQueries counts the sessions that hold or wait for a slot.
	activeQueries int64
}

// GroupState is what the catalog says about all resource groups.
type GroupState struct {
	Groups         []*ResourceGroup
	MaxConnections int64
	// CanManage says whether the service account may change resource groups.
	CanManage bool
	// IOLimitSupported says whether io_limit can be set: it needs cgroup v2.
	IOLimitSupported bool
	Tablespaces      []Tablespace
}

func (s *GroupState) group(name string) *ResourceGroup {
	for _, group := range s.Groups {
		if group.Name == name {
			return group
		}
	}
	return nil
}

// groupOfRole returns the role and its resource group.
func (s *GroupState) groupOfRole(name string) (*GroupRole, *ResourceGroup) {
	for _, group := range s.Groups {
		for i := range group.Roles {
			if group.Roles[i].Name == name {
				return &group.Roles[i], group
			}
		}
	}
	return nil, nil
}

// GroupIORow is the disk throughput of a group with an io_limit on one host.
type GroupIORow struct {
	Group         string `json:"group"`
	Hostname      string `json:"hostname"`
	Tablespace    string `json:"tablespace"`
	ReadBytesSec  int64  `json:"readBytesPerSec"`
	WriteBytesSec int64  `json:"writeBytesPerSec"`
	ReadOpsSec    int64  `json:"readOpsPerSec"`
	WriteOpsSec   int64  `json:"writeOpsPerSec"`
}

// groupDB is one connection to the coordinator.
type groupDB interface {
	state(ctx context.Context) (*GroupState, error)
	// exec runs one statement outside a transaction block and returns the
	// server's warnings.
	exec(ctx context.Context, sql string) (warnings []string, err error)
	close()
}

const (
	groupReadTimeout = 10 * time.Second
	// groupStatementTimeout makes the server give up a statement that waits for
	// a lock, so that its outcome is known.
	groupStatementTimeout = 20 * time.Second
	groupApplyTimeout     = 2 * time.Minute
)

// GroupService reads and changes resource groups.
type GroupService struct {
	open func(ctx context.Context) (groupDB, error)
	// io lets simultaneous requests share one measurement.
	io *gp.SnapshotCache[[]GroupIORow]
	// applying lets only one change run at a time, so that another change made
	// here cannot slip in between the check and the first statement.
	applying sync.Mutex
}

// NewGroupService returns a service that connects with the service account in pg.
func NewGroupService(pg config.PGConfig) *GroupService {
	return &GroupService{
		open: func(ctx context.Context) (groupDB, error) { return connectGroupDB(ctx, pg) },
		io: gp.NewSnapshotCache(time.Second, 3*groupReadTimeout, func(ctx context.Context) ([]GroupIORow, error) {
			return measureGroupIO(ctx, pg)
		}),
	}
}

// State reads the settings and roles of all groups.
func (s *GroupService) State(ctx context.Context) (*GroupState, error) {
	ctx, cancel := context.WithTimeout(ctx, groupReadTimeout)
	defer cancel()
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	defer db.close()
	return db.state(ctx)
}

// ErrNoIOStatistics means that the database has no resource group I/O statistics.
var ErrNoIOStatistics = errors.New("disk I/O statistics need gp_toolkit 1.1 or newer in the database that Command Center connects to")

// The view gp_toolkit.gp_resgroup_iostats_per_host also joins the mirrors, which
// reports the I/O of a primary for the host of its mirror too.
const groupIOQuery = `
SELECT s.rsgname::text, c.hostname::text, s.tablespace::text,
       avg(s.rbps)::bigint, avg(s.wbps)::bigint, avg(s.riops)::bigint, avg(s.wiops)::bigint
FROM (SELECT (gp_toolkit.__gp_resgroup_iostats()).* FROM gp_id
      UNION ALL
      SELECT (gp_toolkit.__gp_resgroup_iostats()).* FROM gp_dist_random('gp_id')) AS s
JOIN pg_catalog.gp_segment_configuration AS c ON c.content = s.segindex AND c.role = 'p'
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3`

// IOStats measures the disk throughput. It takes at least a second on every
// segment, so call it only when a user asks for it.
func (s *GroupService) IOStats(ctx context.Context) ([]GroupIORow, error) {
	result, err := s.io.Get(ctx, true)
	return result.Value, err
}

func measureGroupIO(ctx context.Context, pg config.PGConfig) ([]GroupIORow, error) {
	db, err := connectGroupDB(ctx, pg)
	if err != nil {
		return nil, err
	}
	defer db.close()
	rows, err := db.conn.Query(ctx, groupIOQuery)
	if err != nil {
		return nil, ioStatsError(err)
	}
	defer rows.Close()
	result := make([]GroupIORow, 0)
	for rows.Next() {
		var row GroupIORow
		if err := rows.Scan(&row.Group, &row.Hostname, &row.Tablespace,
			&row.ReadBytesSec, &row.WriteBytesSec, &row.ReadOpsSec, &row.WriteOpsSec); err != nil {
			return nil, fmt.Errorf("scan resource group I/O: %w", err)
		}
		result = append(result, row)
	}
	return result, ioStatsError(rows.Err())
}

func ioStatsError(err error) error {
	var pgErr *pgconn.PgError
	// invalid_schema_name, undefined_function
	if errors.As(err, &pgErr) && (pgErr.Code == "3F000" || pgErr.Code == "42883") {
		return ErrNoIOStatistics
	}
	return err
}

type pgGroupDB struct {
	conn     *pgx.Conn
	warnings []string
}

func connectGroupDB(ctx context.Context, pg config.PGConfig) (*pgGroupDB, error) {
	db := &pgGroupDB{}
	conn, err := authn.ConnectCoordinator(ctx, pg, func(c *pgx.ConnConfig) {
		c.PreferSimpleProtocol = true
		c.RuntimeParams["application_name"] = OwnApplicationNamePrefix + "-resource-groups"
		c.RuntimeParams["statement_timeout"] = strconv.FormatInt(groupStatementTimeout.Milliseconds(), 10)
		c.OnNotice = func(_ *pgconn.PgConn, notice *pgconn.Notice) {
			if notice.Severity == "WARNING" {
				db.warnings = append(db.warnings, notice.Message)
			}
		}
	})
	if err != nil {
		return nil, fmt.Errorf("connect to coordinator database: %w", err)
	}
	// Otherwise these statements wait for a slot when the group of the service
	// account is full, which is when an administrator needs them.
	if _, err := conn.Exec(ctx, "SET gp_resource_group_bypass = on"); err != nil {
		_ = conn.Close(context.Background())
		return nil, fmt.Errorf("bypass resource groups: %w", err)
	}
	db.conn = conn
	return db, nil
}

func (d *pgGroupDB) close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = d.conn.Close(ctx)
}

func (d *pgGroupDB) exec(ctx context.Context, sql string) ([]string, error) {
	d.warnings = nil
	_, err := d.conn.Exec(ctx, sql)
	return d.warnings, err
}

// The settings come from the catalog because the memory column of
// gp_toolkit.gp_resgroup_config has two names, depending on the version.
const (
	groupsQuery = `
SELECT g.oid::bigint, g.rsgname::text, g.oid < 16384,
       max(c.value) FILTER (WHERE c.reslimittype = 1)::bigint,
       max(c.value) FILTER (WHERE c.reslimittype = 2)::bigint,
       max(c.value) FILTER (WHERE c.reslimittype = 3)::bigint,
       COALESCE(max(c.value) FILTER (WHERE c.reslimittype = 4), '-1'),
       max(c.value) FILTER (WHERE c.reslimittype = 5)::bigint,
       max(c.value) FILTER (WHERE c.reslimittype = 6)::bigint,
       COALESCE(max(c.value) FILTER (WHERE c.reslimittype = 7), '-1'),
       (SELECT count(*) FROM pg_catalog.pg_stat_activity a
        WHERE a.rsgid::oid = g.oid AND a.state IS DISTINCT FROM 'idle')
FROM pg_catalog.pg_resgroup g
JOIN pg_catalog.pg_resgroupcapability c ON c.resgroupid = g.oid
GROUP BY g.oid, g.rsgname
ORDER BY g.rsgname`

	groupRolesQuery = `
SELECT rolname::text, rolsuper, rolresgroup::bigint
FROM pg_catalog.pg_roles
WHERE rolname !~ '^pg_'
ORDER BY rolname`

	// "*" means all tablespaces in io_limit, so one with that name is left out.
	tablespacesQuery = `
SELECT oid::bigint, spcname::text
FROM pg_catalog.pg_tablespace
WHERE spcname <> '*'
ORDER BY spcname`

	groupAccountQuery = `
SELECT current_setting('max_connections')::bigint,
       current_setting('gp_resource_manager') = 'group-v2'
       AND EXISTS (SELECT 1 FROM pg_catalog.pg_resgroupcapability WHERE reslimittype = 7),
       EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = current_user AND rolsuper)
       OR EXISTS (SELECT 1 FROM pg_catalog.pg_roles
                  WHERE rolname = 'pg_manage_resource_groups' AND pg_has_role(oid, 'USAGE'))`
)

func (d *pgGroupDB) state(ctx context.Context) (*GroupState, error) {
	state := &GroupState{Groups: make([]*ResourceGroup, 0)}
	if err := d.conn.QueryRow(ctx, groupAccountQuery).Scan(&state.MaxConnections, &state.IOLimitSupported, &state.CanManage); err != nil {
		return nil, fmt.Errorf("query the service account: %w", err)
	}
	if err := d.readTablespaces(ctx, state); err != nil {
		return nil, err
	}

	byOID := make(map[int64]*ResourceGroup)
	rows, err := d.conn.Query(ctx, groupsQuery)
	if err != nil {
		return nil, fmt.Errorf("query resource groups: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		g := &ResourceGroup{Roles: make([]GroupRole, 0)}
		if err := rows.Scan(&g.OID, &g.Name, &g.BuiltIn, &g.Concurrency, &g.CPUMaxPercent, &g.CPUWeight, &g.CPUSet,
			&g.MemoryQuotaMB, &g.MinCost, &g.IOLimit, &g.activeQueries); err != nil {
			return nil, fmt.Errorf("scan resource group: %w", err)
		}
		g.Fingerprint = g.fingerprint(state.Tablespaces)
		// An unknown format is shown as it is and cannot be edited.
		g.IOLimits, _ = parseIOLimit(g.IOLimit, state.Tablespaces)
		state.Groups = append(state.Groups, g)
		byOID[g.OID] = g
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read resource groups: %w", err)
	}

	if err := d.readRoles(ctx, byOID); err != nil {
		return nil, err
	}
	return state, nil
}

// readRoles adds the roles to their groups.
func (d *pgGroupDB) readRoles(ctx context.Context, byOID map[int64]*ResourceGroup) error {
	rows, err := d.conn.Query(ctx, groupRolesQuery)
	if err != nil {
		return fmt.Errorf("query resource group roles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var role GroupRole
		var oid int64
		if err := rows.Scan(&role.Name, &role.Superuser, &oid); err != nil {
			return fmt.Errorf("scan resource group role: %w", err)
		}
		if g := byOID[oid]; g != nil {
			g.Roles = append(g.Roles, role)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read resource group roles: %w", err)
	}
	return nil
}

func (d *pgGroupDB) readTablespaces(ctx context.Context, state *GroupState) error {
	rows, err := d.conn.Query(ctx, tablespacesQuery)
	if err != nil {
		return fmt.Errorf("query tablespaces: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tablespace Tablespace
		if err := rows.Scan(&tablespace.OID, &tablespace.Name); err != nil {
			return fmt.Errorf("scan tablespace: %w", err)
		}
		state.Tablespaces = append(state.Tablespaces, tablespace)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read tablespaces: %w", err)
	}
	return nil
}

// fingerprint includes the tablespaces: io_limit stores their OIDs, but the user
// sees and sends names, which can move to another tablespace.
func (g *ResourceGroup) fingerprint(tablespaces []Tablespace) string {
	hash := fnv.New64a()
	_, _ = fmt.Fprintf(hash, "%d %q %d %d %d %q %d %d %q %v", g.OID, g.Name, g.Concurrency, g.CPUMaxPercent,
		g.CPUWeight, g.CPUSet, g.MemoryQuotaMB, g.MinCost, g.IOLimit, tablespaces)
	return strconv.FormatUint(hash.Sum64(), 16)
}

// usesCPUSet reports whether the group has its own CPU cores.
func (g *ResourceGroup) usesCPUSet() bool {
	cpuset := strings.TrimSpace(g.CPUSet)
	return cpuset != "" && cpuset != "-1"
}
