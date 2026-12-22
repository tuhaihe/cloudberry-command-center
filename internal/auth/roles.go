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

package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

type DatabaseRole struct {
	Name          string     `json:"name"`
	CanLogin      bool       `json:"canLogin"`
	Superuser     bool       `json:"superuser"`
	CreateDB      bool       `json:"createDb"`
	CreateRole    bool       `json:"createRole"`
	Inherit       bool       `json:"inherit"`
	ValidUntil    *time.Time `json:"validUntil,omitempty"`
	EffectiveRole Role       `json:"effectiveRole"`
	RoleSource    string     `json:"roleSource"`
	MemberOf      []string   `json:"memberOf"`
}

// ListDatabaseRoles returns non-system PostgreSQL roles and the UI permission
// that each role would receive with the configured role lists.
func ListDatabaseRoles(ctx context.Context, pg config.PGConfig, authConfig config.AuthConfig) ([]DatabaseRole, error) {
	conn, err := ConnectCoordinator(ctx, pg, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to coordinator database: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	rows, err := conn.Query(ctx, `
SELECT r.rolname, r.rolcanlogin, r.rolsuper, r.rolcreatedb, r.rolcreaterole, r.rolinherit, r.rolvaliduntil,
       (r.rolsuper OR EXISTS (
          SELECT 1 FROM pg_roles a
          WHERE a.rolname = ANY($1::text[])
            AND (a.rolname = r.rolname OR pg_has_role(r.oid, a.oid, 'member'))
       )) AS admin_member,
       EXISTS (
          SELECT 1 FROM pg_roles o
          WHERE o.rolname = ANY($2::text[])
            AND (o.rolname = r.rolname OR pg_has_role(r.oid, o.oid, 'member'))
       ) AS operator_member,
       EXISTS (
          SELECT 1 FROM pg_roles b
          WHERE b.rolname = ANY($3::text[])
            AND (b.rolname = r.rolname OR pg_has_role(r.oid, b.oid, 'member'))
       ) AS basic_member,
       COALESCE((
          SELECT array_agg(m.rolname::text ORDER BY m.rolname::text)
          FROM pg_auth_members am
          JOIN pg_roles m ON m.oid = am.roleid
          WHERE am.member = r.oid
       ), '{}'::text[]) AS member_of
FROM pg_roles r
WHERE r.rolname !~ '^pg_'
ORDER BY r.rolcanlogin DESC, r.rolname`, authConfig.AdminRoles, authConfig.OperatorRoles, authConfig.BasicRoles)
	if err != nil {
		return nil, fmt.Errorf("query database roles: %w", err)
	}
	defer rows.Close()

	roles := make([]DatabaseRole, 0)
	for rows.Next() {
		var role DatabaseRole
		var member roleMembership
		if err := rows.Scan(
			&role.Name, &role.CanLogin, &role.Superuser, &role.CreateDB, &role.CreateRole,
			&role.Inherit, &role.ValidUntil, &member.admin, &member.operator, &member.basic, &role.MemberOf,
		); err != nil {
			return nil, fmt.Errorf("scan database role: %w", err)
		}
		member.superuser = role.Superuser
		role.EffectiveRole, role.RoleSource = effectiveRole(member, authConfig.DefaultRole)
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read database roles: %w", err)
	}
	return roles, nil
}

// roleMembership says in which of the configured lists a database role is,
// directly or as a member.
type roleMembership struct {
	superuser, admin, operator, basic bool
}

// effectiveRole returns the UI role and the setting it comes from.
func effectiveRole(member roleMembership, defaultRole string) (Role, string) {
	switch {
	case member.superuser:
		return RoleAdmin, "superuser"
	case member.admin:
		return RoleAdmin, "admin_roles"
	case member.operator:
		return RoleOperator, "operator_roles"
	case defaultRole != config.DefaultRoleSelf:
		return RoleBasic, "basic"
	case member.basic:
		return RoleBasic, "basic_roles"
	default:
		return RoleSelf, "default_role"
	}
}
